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

func TestTrack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		streams, endStreams := context.WithCancel(t.Context())
		defer endStreams()
		var posts inflight
		release := make(chan struct{})
		h := track(streams, &posts, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				<-r.Context().Done()
				return
			}
			<-release
		}))
		send := func(method string) (code func() int, ended <-chan struct{}) {
			rec, done := httptest.NewRecorder(), make(chan struct{})
			go func() {
				defer close(done)
				h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, "/mcp", http.NoBody))
			}()
			synctest.Wait()
			return func() int { return rec.Code }, done
		}
		_, post := send(http.MethodPost)
		_, stream := send(http.MethodGet)

		posts.stop(endStreams)
		synctest.Wait()
		if isClosed(stream) {
			t.Error("the stream ended before the running POST")
		}
		code, late := send(http.MethodPost)
		if !isClosed(late) || code() != http.StatusServiceUnavailable {
			t.Errorf("a POST after the stop got %d, want 503", code())
		}
		close(release)
		synctest.Wait()
		if !isClosed(post) || !isClosed(stream) {
			t.Errorf("after the release: POST ended %t, stream ended %t; want both", isClosed(post), isClosed(stream))
		}
		if _, lateStream := send(http.MethodGet); !isClosed(lateStream) {
			t.Error("a stream opened after the stop stays open")
		}
	})
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// Two sessions share one server and have their event streams open.
func TestHTTPDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWaiter()
		defer w.release()
		logger, log := newLog()
		ln := newPipeListener()
		r := start(t, func(ctx context.Context) error {
			return Listener(ctx, ln, &HTTPOptions{Server: always(w.server), Logger: logger})
		})
		transport := &http.Transport{DialContext: ln.dial}
		cs, stream := connect(t, "http://server/mcp", transport)
		_, idleStream := connect(t, "http://server/mcp", transport)
		answer := call(t.Context(), w, cs)

		r.stop()
		synctest.Sleep(time.Second)
		if !isClosed(ln.closed) {
			t.Error("the listener is still open after the stop")
		}
		if isClosed(stream) || isClosed(idleStream) || isClosed(r.ended) {
			t.Errorf("while the call runs: its stream ended %t, the idle stream ended %t, the runner ended %t; want none",
				isClosed(stream), isClosed(idleStream), isClosed(r.ended))
		}
		w.release()
		if got := receive(t, answer); got != "done" {
			t.Errorf("the call that ran at the stop returned %q, want its answer", got)
		}
		begin := time.Now()
		if err := r.wait(t); err != nil {
			t.Errorf("the runner returned %v, want nil", err)
		}
		// Shutdown polls at least every 500ms (net/http/server.go:3254, Go 1.27.5).
		if got := time.Since(begin); got > time.Second {
			t.Errorf("the runner returned %v after the last answer", got)
		}
		if log.warnings() != 0 {
			t.Errorf("unexpected warnings:\n%s", log)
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

func TestHTTPLimits(t *testing.T) {
	const request = "POST /mcp HTTP/1.1\r\nHost: server\r\nContent-Type: application/json\r\nAccept: application/json, text/event-stream\r\n"
	tests := []struct {
		name, send string
		after      time.Duration // when the server closes the connection
		answer     string        // the start of what it sends before that
	}{
		{"unfinished header", request, readHeaderTimeout, ""},
		{"unfinished body", request + "Content-Length: 100\r\n\r\n{", readTimeout, "HTTP/1.1 400 "},
		{"idle connection", "GET /health HTTP/1.1\r\nHost: server\r\n\r\n", idleTimeout, "HTTP/1.1 200 "},
		{"long header", request + "X: " + strings.Repeat("x", 2*maxHeaderBytes) + "\r\n\r\n", 0, "HTTP/1.1 431 "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ln := newPipeListener()
				logger, _ := newLog()
				start(t, func(ctx context.Context) error {
					return Listener(ctx, ln, &HTTPOptions{Server: always(newWaiter().server), Logger: logger})
				})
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

// The SDK detaches a tool from its request, so a tool can outlive its client.
func TestHTTPClientGone(t *testing.T) {
	w := newWaiter()
	t.Cleanup(w.release)
	r, addr := startHTTP(t, &HTTPOptions{Server: always(w.server)})
	cs, _ := connect(t, "http://"+addr+"/mcp", http.DefaultTransport)
	ctx, leave := context.WithCancel(t.Context())
	answer := call(ctx, w, cs)
	leave()
	receive(t, answer)

	r.stop()
	if err := r.wait(t); err != nil {
		t.Errorf("the runner returned %v, want nil", err)
	}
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
	if !strings.Contains(log.String(), "stopped with requests still running") {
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

func TestHTTPLongCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := mcp.NewServer(&mcp.Implementation{Name: "server", Version: "v0"}, nil)
		addTool(s, "long", func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			time.Sleep(10 * time.Minute)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "done"}}}, nil
		})
		ln := newPipeListener()
		r := start(t, func(ctx context.Context) error { return Listener(ctx, ln, &HTTPOptions{Server: always(s)}) })
		transport := &http.Transport{DialContext: ln.dial}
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
		"stdio":   func(ctx context.Context) error { return session(ctx, newWaiter().server, server, nil) },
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
	h := newHandler(t, &HTTPOptions{Server: always(newWaiter().server)})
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
			if rec := request(t, h, http.MethodPost, "/mcp", header); rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}
		})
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
		{"default, before", 0, defaultSessionTimeout - time.Minute, true},
		{"default, after", 0, defaultSessionTimeout + time.Minute, false},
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
