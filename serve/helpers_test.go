package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// patience is how long a test on real connections waits for something that
// happens at once when the code is right. It is under the default drain timeout.
const patience = 5 * time.Second

// logBuffer collects what several goroutines log.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *logBuffer) warnings() int { return strings.Count(l.String(), "level=WARN") }

func newLog() (*slog.Logger, *logBuffer) {
	buf := &logBuffer{}
	return slog.New(slog.NewTextHandler(buf, nil)), buf
}

// waiter is a server whose tool "wait" reports its start and answers after
// release. It ignores its context, as a tool that does not know of a stop does.
type waiter struct {
	server  *mcp.Server
	started chan struct{}
	release func()
}

func newWaiter() *waiter {
	started, released := make(chan struct{}, 1), make(chan struct{})
	s := mcp.NewServer(&mcp.Implementation{Name: "server", Version: "v0"}, nil)
	addTool(s, "wait", func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		started <- struct{}{}
		<-released
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "done"}}}, nil
	})
	return &waiter{server: s, started: started, release: sync.OnceFunc(func() { close(released) })}
}

func addTool(s *mcp.Server, name string, h mcp.ToolHandler) {
	s.AddTool(&mcp.Tool{Name: name, InputSchema: json.RawMessage(`{"type":"object"}`)}, h)
}

// always is a server source that returns s for every session.
func always(s *mcp.Server) func(*http.Request) *mcp.Server {
	return func(*http.Request) *mcp.Server { return s }
}

// runner is a runner that was started in the background.
type runner struct {
	stop  context.CancelFunc
	ended chan struct{}
	err   error // valid once ended is closed
}

// start calls run with a context that stop and the end of the test cancel.
func start(tb testing.TB, run func(context.Context) error) *runner {
	tb.Helper()
	ctx, stop := context.WithCancel(tb.Context())
	r := &runner{stop: stop, ended: make(chan struct{})}
	go func() {
		defer close(r.ended)
		r.err = run(ctx)
	}()
	tb.Cleanup(func() {
		stop()
		<-r.ended
	})
	return r
}

// wait returns the error of the runner and fails the test if it does not end
// well inside the default drain timeout.
func (r *runner) wait(tb testing.TB) error {
	tb.Helper()
	select {
	case <-r.ended:
	case <-time.After(patience):
		tb.Fatal("the runner did not return")
	}
	return r.err
}

// startHTTP runs Listener on a loopback port and returns its address.
func startHTTP(tb testing.TB, opts *HTTPOptions) (r *runner, addr string) {
	tb.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(tb.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		tb.Fatal(err)
	}
	return start(tb, func(ctx context.Context) error { return Listener(ctx, ln, opts) }), ln.Addr().String()
}

// watcher follows the event stream of a client.
type watcher struct {
	base            http.RoundTripper
	attached, ended chan struct{}
}

func (w *watcher) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := w.base.RoundTrip(r)
	if err == nil && r.Method == http.MethodGet && resp.StatusCode == http.StatusOK {
		resp.Body = &watchedBody{resp.Body, sync.OnceFunc(func() { close(w.ended) })}
		close(w.attached)
	}
	return resp, err
}

// watchedBody calls end when a read fails.
type watchedBody struct {
	io.ReadCloser

	end func()
}

func (b *watchedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		b.end()
	}
	return n, err
}

// connect opens a session with the server at url and waits for its event stream.
func connect(tb testing.TB, url string, base http.RoundTripper) (session *mcp.ClientSession, streamEnded <-chan struct{}) {
	tb.Helper()
	w := &watcher{base: base, attached: make(chan struct{}), ended: make(chan struct{})}
	c := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "v0"}, nil)
	cs, err := c.Connect(tb.Context(), &mcp.StreamableClientTransport{Endpoint: url, HTTPClient: &http.Client{Transport: w}}, nil)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = cs.Close() })
	<-w.attached
	return cs, w.ended
}

// receive returns what a call answered and fails the test if nothing comes.
func receive(tb testing.TB, answer <-chan string) string {
	tb.Helper()
	select {
	case s := <-answer:
		return s
	case <-time.After(patience):
		tb.Fatal("the call did not return")
		return ""
	}
}

// call calls the tool wait in the background, returns once it runs, and sends the
// text of the answer, or the error.
func call(ctx context.Context, w *waiter, cs *mcp.ClientSession) <-chan string {
	answer := make(chan string, 1)
	go func() {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "wait"})
		if err != nil {
			answer <- "error: " + err.Error()
			return
		}
		answer <- textOf(res)
	}()
	<-w.started
	return answer
}

func textOf(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}
