package serve

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// During the drain the server pings its clients and the tool asks its client a
// question. Both answers are new requests. A second session only has its event
// stream open.
func TestHTTPDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := mcp.NewServer(&mcp.Implementation{Name: "server", Version: "v0"}, &mcp.ServerOptions{KeepAlive: 2 * time.Second})
		addTool(s, "ask", func(ctx context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			time.Sleep(4 * time.Second)
			if _, err := r.Session.Elicit(ctx, &mcp.ElicitParams{Message: "sure?"}); err != nil {
				return nil, err
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "done"}}}, nil
		})
		logger, log := newLog()
		r, ln, transport := startPipe(t, &HTTPOptions{Server: always(s), Logger: logger})
		cs, stream := connect(t, "http://server/mcp", transport)
		_, idleStream := connect(t, "http://server/mcp", transport)
		answer := callTool(t.Context(), cs, "ask")
		synctest.Wait()

		r.stop()
		synctest.Sleep(time.Second)
		if isClosed(stream.ended) || isClosed(idleStream.ended) || isClosed(r.ended) {
			t.Errorf("while the call runs: its stream ended %t, the idle stream ended %t, the runner ended %t; want none",
				isClosed(stream.ended), isClosed(idleStream.ended), isClosed(r.ended))
		}
		if got := receive(t, answer); got != "done" {
			t.Errorf("the call that ran at the stop returned %q, want its answer", got)
		}
		waitRest(t, r, log)
		if !isClosed(ln.closed) {
			t.Error("the listener is still open after the stop")
		}
		// A stream that the server does not end is cut with the connection.
		for name, s := range map[string]*eventStream{"its": stream, "the idle": idleStream} {
			<-s.ended
			if !errors.Is(s.err, io.EOF) {
				t.Errorf("%s stream was cut: %v", name, s.err)
			}
		}
		closeSessions(s)
	})
}

// waitRest checks that r returns nil and logs no warning, inside the second it has
// when no call runs.
func waitRest(tb testing.TB, r *runner, log *logBuffer) {
	tb.Helper()
	begin := time.Now()
	if err := r.wait(tb); err != nil {
		tb.Errorf("the runner returned %v, want nil", err)
	}
	if got := time.Since(begin); got > time.Second {
		tb.Errorf("the runner returned after %v, want 1s at most", got)
	}
	if log.warnings() != 0 {
		tb.Errorf("unexpected warnings:\n%s", log)
	}
}

func TestHTTPDuringDrain(t *testing.T) {
	const limit = 1000
	tests := []struct {
		name, method, path, body string
		want                     int
	}{
		{"call", http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"wait"}}`, http.StatusServiceUnavailable},
		{"batch with a call", http.MethodPost, "/mcp", `[{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"wait"}}]`, http.StatusServiceUnavailable},
		{"new session", http.MethodPost, "/mcp", initialize, http.StatusServiceUnavailable},
		{"no message", http.MethodPost, "/mcp", `{`, http.StatusServiceUnavailable},
		{"no body", http.MethodPost, "/mcp", ``, http.StatusServiceUnavailable},
		{"answer over the limit", http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":9,"result":{"x":"` + strings.Repeat("x", limit) + `"}}`, http.StatusServiceUnavailable},
		{"answer", http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":9,"result":{}}`, http.StatusAccepted},
		{"notification", http.MethodPost, "/mcp", `{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":1,"progress":1}}`, http.StatusAccepted},
		{"ping", http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":9,"method":"ping"}`, http.StatusOK},
		{"event stream", http.MethodGet, "/mcp", "", http.StatusOK},
		{"readiness", http.MethodGet, "/ready", "", http.StatusServiceUnavailable},
		{"health", http.MethodGet, "/health", "", http.StatusOK},
	}
	synctest.Test(t, func(t *testing.T) {
		w := newWaiter()
		defer w.release()
		r, _, transport := startPipe(t, &HTTPOptions{Server: always(w.server), MaxBodyBytes: limit})
		cs, _ := connect(t, "http://server/mcp", transport)
		send := func(method, path, session, body string) (status int, opened string) {
			req, err := http.NewRequestWithContext(t.Context(), method, "http://server"+path, strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			req.Header.Set("Mcp-Session-Id", session)
			resp, err := transport.RoundTrip(req)
			if err != nil {
				t.Fatalf("%s %s: %v", method, path, err)
			}
			_ = resp.Body.Close()
			return resp.StatusCode, resp.Header.Get("Mcp-Session-Id")
		}
		// The SDK allows one event stream in a session, and that of cs is open.
		_, other := send(http.MethodPost, "/mcp", "", initialize)
		answer := call(t.Context(), w, cs)
		r.stop()
		synctest.Wait()
		for _, tt := range tests {
			if got, _ := send(tt.method, tt.path, other, tt.body); got != tt.want {
				t.Errorf("%s: status %d, want %d", tt.name, got, tt.want)
			}
		}
		if len(w.started) != 0 {
			t.Error("a tool started during the drain")
		}
		w.release()
		if got := receive(t, answer); got != "done" {
			t.Errorf("the call that ran at the stop returned %q, want its answer", got)
		}
		if err := r.wait(t); err != nil {
			t.Error(err)
		}
		closeSessions(w.server)
	})
}

// closeSessions ends the goroutines of the sessions, so that a bubble can end,
// and reports whether there was one. A stop leaves them to the exit of the process.
func closeSessions(s *mcp.Server) (open bool) {
	for ss := range s.Sessions() {
		open = true
		_ = ss.Close()
	}
	return open
}

// The limits are written out here as docs/design/serve.md states them. net/http
// allows 4 KiB more for a header (net/http/server.go:957, Go 1.27.5).
func TestHTTPLimits(t *testing.T) {
	const request = "POST /mcp HTTP/1.1\r\nHost: server\r\nContent-Type: application/json\r\nAccept: application/json, text/event-stream\r\n"
	tests := []struct {
		name, send string
		after      time.Duration // when the server closes the connection
		answer     string        // the start of what it sends before that
	}{
		{"unfinished header", request, 10 * time.Second, ""},
		{"unfinished body", request + "Content-Length: 100\r\n\r\n{", 30 * time.Second, "HTTP/1.1 400 "},
		{"idle connection", "GET /health HTTP/1.1\r\nHost: server\r\n\r\n", 2 * time.Minute, "HTTP/1.1 200 "},
		{"header of 63 KiB", "GET /health HTTP/1.1\r\nHost: server\r\nX: " + strings.Repeat("x", 63<<10) + "\r\n\r\n", 2 * time.Minute, "HTTP/1.1 200 "},
		{"header of 69 KiB", "GET /health HTTP/1.1\r\nHost: server\r\nX: " + strings.Repeat("x", 69<<10) + "\r\n\r\n", 0, "HTTP/1.1 431 "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				logger, _ := newLog()
				_, ln, _ := startPipe(t, &HTTPOptions{Server: always(newWaiter().server), Logger: logger})
				conn, err := ln.dial(t.Context(), "", "")
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = conn.Close() }()
				go func() { _, _ = io.WriteString(conn, tt.send) }() // fails when the server stops reading
				begin := time.Now()
				answer, err := io.ReadAll(conn)
				if err != nil {
					t.Fatal(err)
				}
				// After an error net/http may wait 500ms before it closes
				// (rstAvoidanceDelay, net/http/server.go:1830, Go 1.27.5).
				if got := time.Since(begin); got < tt.after || got > tt.after+time.Second {
					t.Errorf("the server closed the connection after %v, want %v", got, tt.after)
				}
				if !strings.HasPrefix(string(answer), tt.answer) || (tt.answer == "" && len(answer) > 0) {
					t.Errorf("the server sent %q, want %q first", answer, tt.answer)
				}
			})
		})
	}
}

// The SDK detaches a tool from its request, so a tool can outlive its client. The
// DELETE of a client that closes its session waits for the tool as well.
func TestHTTPClientGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWaiter()
		defer w.release()
		logger, log := newLog()
		r, _, transport := startPipe(t, &HTTPOptions{Server: always(w.server), Logger: logger})
		cs, _ := connect(t, "http://server/mcp", transport)
		ctx, leave := context.WithCancel(t.Context())
		answer := call(ctx, w, cs)
		leave()
		receive(t, answer)
		// Not cs.Close: it holds a mutex until the DELETE is answered, and a bubble
		// does not get past a goroutine that waits for a mutex.
		req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, "http://server/mcp", http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Mcp-Session-Id", cs.ID())
		cut := make(chan struct{})
		go func() {
			defer close(cut)
			if resp, err := transport.RoundTrip(req); err == nil {
				_ = resp.Body.Close()
				t.Errorf("the DELETE got %d while the tool ran", resp.StatusCode)
			}
		}()
		synctest.Wait()

		r.stop()
		waitRest(t, r, log)
		<-cut
		w.release()
		closeSessions(w.server)
	})
}

// net/http takes a new connection for busy until it is 5 seconds old
// (net/http/server.go:3336, Go 1.27.5).
func TestHTTPSilentConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logger, log := newLog()
		r, ln, _ := startPipe(t, &HTTPOptions{Server: always(nil), Logger: logger})
		conn, err := ln.dial(t.Context(), "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		synctest.Wait()
		r.stop()
		waitRest(t, r, log)
	})
}

func TestHTTPDrainTimeout(t *testing.T) {
	w := newWaiter()
	t.Cleanup(w.release)
	logger, log := newLog()
	r, addr := startHTTP(t, &HTTPOptions{Server: always(w.server), DrainTimeout: 50 * time.Millisecond, Logger: logger})
	cs, _ := connect(t, "http://"+addr+"/mcp", http.DefaultTransport)
	answer := call(t.Context(), w, cs)

	r.stop()
	if err := r.wait(t); err != nil {
		t.Errorf("the runner returned %v, want nil", err)
	}
	if !strings.Contains(log.String(), "still running") {
		t.Errorf("no warning about the drain:\n%s", log)
	}
	if got := receive(t, answer); !strings.HasPrefix(got, "error: ") {
		t.Errorf("the call returned %q, want an error from the closed connection", got)
	}
}

// pipeListener hands out in-memory connections, so that a server on it can run
// in a synctest bubble.
type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	close  func()
}

func newPipeListener() *pipeListener {
	closed := make(chan struct{})
	return &pipeListener{conns: make(chan net.Conn), closed: closed, close: sync.OnceFunc(func() { close(closed) })}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.close()
	return nil
}

func (*pipeListener) Addr() net.Addr { return tcpAddr("127.0.0.1") }

func (l *pipeListener) dial(context.Context, string, string) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.conns <- server:
		return client, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

// startPipe runs Listener on in-memory connections, and returns a transport for
// clients.
func startPipe(tb testing.TB, opts *HTTPOptions) (r *runner, ln *pipeListener, transport *http.Transport) {
	tb.Helper()
	ln = newPipeListener()
	r = start(tb, func(ctx context.Context) error { return Listener(ctx, ln, opts) })
	return r, ln, &http.Transport{DialContext: ln.dial}
}

func TestHTTPLongCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := mcp.NewServer(&mcp.Implementation{Name: "server", Version: "v0"}, nil)
		addTool(s, "long", func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			time.Sleep(10 * time.Minute)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "done"}}}, nil
		})
		r, _, transport := startPipe(t, &HTTPOptions{Server: always(s)})
		cs, _ := connect(t, "http://server/mcp", transport)
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "long"})
		if err != nil || textOf(res) != "done" {
			t.Errorf("a call of ten minutes returned %v, %v", res, err)
		}
		// The bubble cannot end while a session is open.
		if err := cs.Close(); err != nil {
			t.Error(err)
		}
		transport.CloseIdleConnections()
		r.stop()
		if err := r.wait(t); err != nil {
			t.Error(err)
		}
	})
}

var errAccept = errors.New("accept failed")

// fakeListener has a chosen address. Accept fails at once, or after Close when
// err is nil.
type fakeListener struct {
	*pipeListener

	addr net.Addr
	err  error
}

func (l *fakeListener) Addr() net.Addr { return l.addr }

func (l *fakeListener) Accept() (net.Conn, error) {
	if l.err != nil {
		return nil, l.err
	}
	return l.pipeListener.Accept()
}

func tcpAddr(ip string) net.Addr { return &net.TCPAddr{IP: net.ParseIP(ip), Port: 80} }

func TestListenerFails(t *testing.T) {
	ln := &fakeListener{newPipeListener(), tcpAddr("127.0.0.1"), errAccept}
	r := start(t, func(ctx context.Context) error { return Listener(ctx, ln, &HTTPOptions{Server: always(nil)}) })
	if err := r.wait(t); !errors.Is(err, errAccept) {
		t.Errorf("the runner returned %v, want the error of the listener", err)
	}
}

type otherAddr struct{ net.Addr }

func TestListenerAddress(t *testing.T) {
	open := HTTPOptions{Server: always(nil)}
	token := HTTPOptions{Server: always(nil), Token: "secret"}
	allowed := HTTPOptions{Server: always(nil), AllowNoToken: true}
	tests := []struct {
		name string
		addr net.Addr
		opts *HTTPOptions
		ok   bool
	}{
		{"loopback v4", tcpAddr("127.0.0.1"), &open, true},
		{"another loopback v4", tcpAddr("127.8.8.8"), &open, true},
		{"loopback v6", tcpAddr("::1"), &open, true},
		{"unix", &net.UnixAddr{Name: socket, Net: "unix"}, &open, false},
		{"unix, allowed", &net.UnixAddr{Name: socket, Net: "unix"}, &allowed, true},
		{"wildcard v4", tcpAddr("0.0.0.0"), &open, false},
		{"wildcard v6", tcpAddr("::"), &open, false},
		{"no IP", &net.TCPAddr{Port: 80}, &open, false},
		{"routable", tcpAddr("192.0.2.1"), &open, false},
		{"unknown type", otherAddr{tcpAddr("127.0.0.1")}, &open, false},
		{"wildcard with a token", tcpAddr("0.0.0.0"), &token, true},
		{"wildcard, allowed", tcpAddr("0.0.0.0"), &allowed, true},
		{"bad options", tcpAddr("127.0.0.1"), nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ln := &fakeListener{newPipeListener(), tt.addr, nil}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if err := Listener(ctx, ln, tt.opts); (err == nil) != tt.ok {
				t.Errorf("Listener returned %v, want ok %t", err, tt.ok)
			}
			if !isClosed(ln.closed) {
				t.Error("the listener is still open")
			}
		})
	}
}

func TestHTTP(t *testing.T) {
	// HTTP does not tell which port it got, so each try takes one that was free a
	// moment ago. Another process can be faster.
	for range 5 {
		addr := freeAddr(t)
		r := start(t, func(ctx context.Context) error { return HTTP(ctx, addr, &HTTPOptions{Server: always(nil)}) })
		if !healthy(t, r, addr) {
			t.Logf("%s: %v", addr, r.err)
			continue
		}
		r.stop()
		if err := r.wait(t); err != nil {
			t.Errorf("the runner returned %v, want nil", err)
		}
		return
	}
	t.Error("HTTP answered on no address")
}

func freeAddr(tb testing.TB) string {
	tb.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(tb.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		tb.Fatal(err)
	}
	if err := ln.Close(); err != nil {
		tb.Fatal(err)
	}
	return ln.Addr().String()
}

// healthy waits until /health answers on addr, or reports false when r has ended.
func healthy(tb testing.TB, r *runner, addr string) bool {
	tb.Helper()
	for deadline := time.Now().Add(patience); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if isClosed(r.ended) {
			return false
		}
		req, err := http.NewRequestWithContext(tb.Context(), http.MethodGet, "http://"+addr+"/health", http.NoBody)
		if err != nil {
			tb.Fatal(err)
		}
		if resp, err := http.DefaultTransport.RoundTrip(req); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				tb.Fatalf("/health got %d, want 200", resp.StatusCode)
			}
			return true
		}
	}
	tb.Fatalf("nothing answers on %s", addr)
	return false
}

// net/http logs a panic of a handler, here of the server source.
func TestHTTPLogger(t *testing.T) {
	logger, log := newLog()
	_, addr := startHTTP(t, &HTTPOptions{Logger: logger, Server: func(*http.Request) *mcp.Server { panic("no server") }})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+"/mcp", strings.NewReader(initialize))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if resp, err := http.DefaultTransport.RoundTrip(req); err == nil {
		_ = resp.Body.Close()
		t.Errorf("the request got %d, want a cut connection", resp.StatusCode)
	}
	if !strings.Contains(log.String(), "panic serving") {
		t.Errorf("the log does not hold what net/http logs:\n%s", log)
	}
}

// The SDK's handler logs a protocol version it refuses.
func TestSDKLogger(t *testing.T) {
	logger, log := newLog()
	h := newHandler(t, &HTTPOptions{Server: always(newWaiter().server), Logger: logger})
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	r.Header.Set("Mcp-Method", "tools/list")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusBadRequest || !strings.Contains(log.String(), "2026-07-28") {
		t.Errorf("status %d, want 400 and a log line with the version:\n%s", rec.Code, log)
	}
}

func TestStoppedBeforeStart(t *testing.T) {
	t.Chdir(t.TempDir())
	leaveStale(t, "stale.sock") // makes Unix dial, which the stop breaks off
	opts := &HTTPOptions{Server: always(nil)}
	server, _ := mcp.NewInMemoryTransports()
	tests := map[string]func(context.Context) error{
		"name":    func(ctx context.Context) error { return HTTP(ctx, "localhost:0", opts) },
		"address": func(ctx context.Context) error { return HTTP(ctx, "127.0.0.1:0", opts) },
		"unix":    func(ctx context.Context) error { return Unix(ctx, socket, opts) },
		"stale":   func(ctx context.Context) error { return Unix(ctx, "stale.sock", opts) },
		"stdio":   func(ctx context.Context) error { return Stdio(ctx, newWaiter().server, on(server, nil)) },
	}
	for name, run := range tests {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if err := run(ctx); err != nil {
				t.Errorf("a stop before the start returned %v, want nil", err)
			}
		})
	}
}

func TestOptions(t *testing.T) {
	const noAddr = "no port" // so an error about an option proves the check comes first
	tests := []struct {
		name string
		opts *HTTPOptions
		want string
	}{
		{"nil", nil, "Server"},
		{"no server", &HTTPOptions{}, "Server"},
		{"blank token", &HTTPOptions{Server: always(nil), Token: "  "}, "Token"},
		{"token with a space at the end", &HTTPOptions{Server: always(nil), Token: "secret "}, "Token"},
		{"token with a line feed", &HTTPOptions{Server: always(nil), Token: "sec\nret"}, "Token"},
		{"negative body limit", &HTTPOptions{Server: always(nil), MaxBodyBytes: -1}, "MaxBodyBytes"},
		{"negative drain", &HTTPOptions{Server: always(nil), DrainTimeout: -1}, "DrainTimeout"},
		{"good options", &HTTPOptions{Server: always(nil), Token: "sec ret", SessionTimeout: -1}, "address"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := HTTP(t.Context(), noAddr, tt.opts)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("HTTP returned %v, want an error about %s", err, tt.want)
			}
			if strings.Contains(err.Error(), "sec") {
				t.Errorf("the error holds the token: %v", err)
			}
		})
	}
	// The token lets every address pass the loopback rule, and a stop is no error.
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if err := HTTP(stopped, "", &HTTPOptions{Server: always(nil), Token: "secret"}); err == nil {
		t.Error("an empty address is not an error")
	}
	if err := Unix(t.Context(), "", nil); err == nil || !strings.Contains(err.Error(), "Server") {
		t.Errorf("Unix without options returned %v, want an error about Server", err)
	}
	if err := Stdio(t.Context(), newWaiter().server, &StdioOptions{DrainTimeout: -1}); err == nil {
		t.Error("a negative drain timeout for Stdio is not an error")
	}
}

// newHandler returns the routes a runner with opts serves.
func newHandler(tb testing.TB, opts *HTTPOptions) http.Handler {
	tb.Helper()
	o, err := opts.resolve()
	if err != nil {
		tb.Fatal(err)
	}
	return o.handler(tb.Context(), &inflight{})
}

// request sends h a request, with the initialize message when it is a POST.
func request(tb testing.TB, h http.Handler, method, path string, header map[string]string) *httptest.ResponseRecorder {
	tb.Helper()
	body := ""
	if method == http.MethodPost {
		body = initialize
	}
	r := httptest.NewRequestWithContext(tb.Context(), method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range header {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestToken(t *testing.T) {
	const token = "s3cret-token"
	logger, log := newLog()
	h := newHandler(t, &HTTPOptions{Server: always(newWaiter().server), Token: token, Logger: logger})
	tests := []struct {
		name, authorization string
		want                int
	}{
		{"none", "", http.StatusUnauthorized},
		{"wrong", "Bearer wrong-token", http.StatusUnauthorized},
		{"prefix", "Bearer s3cret-toke", http.StatusUnauthorized},
		{"longer", "Bearer s3cret-tokens", http.StatusUnauthorized},
		{"other case", "Bearer S3CRET-TOKEN", http.StatusUnauthorized},
		{"empty", "Bearer ", http.StatusUnauthorized},
		{"scheme only", "Bearer", http.StatusUnauthorized},
		{"no scheme", token, http.StatusUnauthorized},
		{"other scheme", "Basic " + token, http.StatusUnauthorized},
		{"right", "Bearer " + token, http.StatusOK},
		{"lower case scheme", "bearer " + token, http.StatusOK},
		{"two spaces", "Bearer  " + token, http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := request(t, h, http.MethodPost, "/mcp", map[string]string{"Authorization": tt.authorization})
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
			challenge := rec.Header().Get("WWW-Authenticate")
			if refused := tt.want == http.StatusUnauthorized; refused != (challenge == "Bearer") {
				t.Errorf("WWW-Authenticate = %q with status %d", challenge, rec.Code)
			}
		})
	}
	if rec := request(t, h, http.MethodGet, "/mcp", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("a GET without the token got %d, want 401", rec.Code)
	}
	if log.warnings() == 0 || strings.Contains(strings.ToLower(log.String()), "s3cret") || strings.Contains(log.String(), "wrong-token") {
		t.Errorf("want warnings without a credential, got:\n%s", log)
	}
	for _, path := range []string{"/health", "/ready"} {
		if rec := request(t, h, http.MethodGet, path, nil); rec.Code != http.StatusOK || rec.Body.String() != `{"status":"ok"}` {
			t.Errorf("%s without a token = %d %s", path, rec.Code, rec.Body)
		}
	}
}

func TestCrossOrigin(t *testing.T) {
	tests := []struct {
		name, key, value string
		want             int
	}{
		{"not a browser", "", "", http.StatusOK},
		{"same origin", "Sec-Fetch-Site", "same-origin", http.StatusOK},
		{"other site", "Sec-Fetch-Site", "cross-site", http.StatusForbidden},
		{"other origin", "Origin", "https://evil.example", http.StatusForbidden},
		{"opaque origin", "Origin", "null", http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header := map[string]string{}
			if tt.key != "" {
				header[tt.key] = tt.value
			}
			logger, log := newLog()
			h := newHandler(t, &HTTPOptions{Server: always(newWaiter().server), Logger: logger})
			if rec := request(t, h, http.MethodPost, "/mcp", header); rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}
			if refused := tt.want == http.StatusForbidden; refused != strings.Contains(log.String(), "another origin") {
				t.Errorf("status %d with this log:\n%s", tt.want, log)
			}
		})
	}
}

// After DNS rebinding a web page has the origin of the server, so only the Host
// header gives it away. The SDK checks that one.
func TestForeignHost(t *testing.T) {
	_, addr := startHTTP(t, &HTTPOptions{Server: always(newWaiter().server)})
	for host, want := range map[string]int{addr: http.StatusOK, "evil.example": http.StatusForbidden} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+"/mcp", strings.NewReader(initialize))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("a request with Host %s got %d, want %d", host, resp.StatusCode, want)
		}
	}
}

func TestMaxBodyBytes(t *testing.T) {
	h := newHandler(t, &HTTPOptions{Server: always(newWaiter().server), MaxBodyBytes: 10})
	if rec := request(t, h, http.MethodPost, "/mcp", nil); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a body over the limit got %d, want 413", rec.Code)
	}
}

func TestSessionTimeout(t *testing.T) {
	tests := []struct {
		name          string
		timeout, idle time.Duration
		want          bool // the session is open after idle
	}{
		{"default, before", 0, 8*time.Hour - time.Minute, true},
		{"default, after", 0, 8*time.Hour + time.Minute, false},
		{"set", time.Hour, time.Hour + time.Minute, false},
		{"never", -1, 30 * 24 * time.Hour, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newWaiter().server
				h := newHandler(t, &HTTPOptions{Server: always(s), SessionTimeout: tt.timeout})
				if rec := request(t, h, http.MethodPost, "/mcp", nil); rec.Code != http.StatusOK {
					t.Fatalf("initialize got %d", rec.Code)
				}
				synctest.Sleep(tt.idle)
				if open := closeSessions(s); open != tt.want {
					t.Errorf("session open after %v: %t, want %t", tt.idle, open, tt.want)
				}
			})
		})
	}
}
