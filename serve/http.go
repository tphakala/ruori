package serve

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	defaultSessionTimeout = 8 * time.Hour

	readHeaderTimeout = 10 * time.Second
	readTimeout       = 30 * time.Second
	idleTimeout       = 120 * time.Second
	maxHeaderBytes    = 64 << 10
)

// HTTPOptions configures [HTTP], [Unix] and [Listener]. Only Server is required.
type HTTPOptions struct {
	// Server returns the server for a new session. It may return the same one
	// every time. For nil the client gets 400 Bad Request.
	Server func(*http.Request) *mcp.Server

	// Token is the bearer token every request to /mcp must carry. "" means no
	// token: every user of the machine can then call the tools on a loopback
	// address, and another address is refused.
	Token string

	// AllowNoToken lets a listener that is not on a loopback address run without
	// a Token, because something else decides who can connect: a proxy that
	// authenticates, or the mode of a unix socket given to [Listener]. The Host
	// header is only checked on a loopback address. Elsewhere a web page can get
	// through by DNS rebinding, unless the proxy checks it.
	AllowNoToken bool

	// Ready reports whether the server can do its work, for /ready. nil means
	// always. Its context ends after 5 seconds, and /ready is then unavailable
	// until it returns. One check runs at a time and its result is used for 1
	// second. The error is logged and never sent to the client.
	Ready func(context.Context) error

	// SessionTimeout ends a session that has received no POST for this long, even
	// with an event stream open. 0 means 8 hours, and a negative value means never.
	SessionTimeout time.Duration

	// MaxBodyBytes limits a request body. 0 means the SDK's default, 4 MiB.
	MaxBodyBytes int64

	// DrainTimeout is how long running calls may take to be answered after ctx
	// is cancelled. 0 means 8 seconds, just under Docker's kill delay. Closing the
	// connections after that can take 1 more second.
	DrainTimeout time.Duration

	// Logger gets requests refused for their token or origin, failed readiness
	// checks, a drain that ran out, and what net/http and the SDK's handler log.
	// nil means [slog.Default].
	Logger *slog.Logger
}

// resolve checks the options and returns a copy with the defaults filled in.
func (o *HTTPOptions) resolve() (*HTTPOptions, error) {
	if o == nil || o.Server == nil {
		return nil, errors.New("serve: HTTPOptions.Server is required")
	}
	r := *o
	if strings.Trim(r.Token, " \t") != r.Token || strings.ContainsFunc(r.Token, isControl) {
		return nil, errors.New("serve: no request can match Token: it has space around it or holds a control character")
	}
	if r.MaxBodyBytes < 0 {
		return nil, errors.New("serve: MaxBodyBytes is negative")
	}
	if r.MaxBodyBytes == 0 {
		r.MaxBodyBytes = mcp.DefaultMaxRequestBodyBytes
	}
	if r.SessionTimeout == 0 {
		r.SessionTimeout = defaultSessionTimeout
	}
	var err error
	r.DrainTimeout, r.Logger, err = common(r.DrainTimeout, r.Logger)
	return &r, err
}

// isControl reports what net/http accepts in no header value
// (net/http/server.go:1078, Go 1.27.5).
func isControl(r rune) bool { return (r < ' ' && r != '\t') || r == '\x7f' }

// HTTP serves streamable HTTP on a TCP address such as "127.0.0.1:8080" until ctx
// is cancelled, and then returns nil. The address stays in use until it returns,
// so the next process can start after that.
//
// The endpoint is /mcp. /health answers while the process runs and /ready asks
// [HTTPOptions.Ready]; neither needs the token. A POST that a browser sends from
// another origin is refused.
func HTTP(ctx context.Context, addr string, opts *HTTPOptions) error {
	o, err := opts.resolve()
	if err != nil {
		return err
	}
	if addr == "" { // net would pick a random port on every interface
		return errors.New("serve: the address is empty")
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return unlessStopped(ctx, fmt.Errorf("serve: %w", err))
	}
	return o.run(ctx, ln)
}

// Listener is [HTTP] on a listener the caller made, for example one passed in by
// systemd. It closes ln before it returns, whatever it returns. During the drain
// it still accepts, so on a socket that outlives the process a new client gets a
// 503 instead of waiting for the next process.
//
// A unix socket needs a Token or AllowNoToken here, because its mode is not known
// to be safe: systemd makes a socket every user can open, unless SocketMode says
// otherwise.
func Listener(ctx context.Context, ln net.Listener, opts *HTTPOptions) error {
	o, err := opts.resolve()
	if err != nil {
		_ = ln.Close()
		return err
	}
	return o.run(ctx, ln)
}

func (o *HTTPOptions) run(ctx context.Context, ln net.Listener) error {
	defer func() { _ = ln.Close() }()
	if o.Token == "" && !o.AllowNoToken && !isLoopback(ln.Addr()) {
		return fmt.Errorf("serve: %s is not a loopback address: set Token, or AllowNoToken when something else decides who can connect", ln.Addr())
	}

	streams, endStreams := context.WithCancel(context.WithoutCancel(ctx))
	defer endStreams()
	var calls inflight
	srv := &http.Server{
		Handler:           o.handler(streams, &calls),
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(o.Logger.Handler(), slog.LevelWarn),
		// No WriteTimeout: it cuts event streams and long calls.
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	var failed error
	select {
	case failed = <-served:
	case <-ctx.Done():
	}

	// The listener and the event streams stay open during the drain, because a
	// running call can depend on them: the server sends its questions and pings on
	// a stream, and the client answers with a new request.
	rest, cancel := calls.drain(ctx, o.DrainTimeout, o.Logger)
	defer cancel()
	endStreams()
	if srv.Shutdown(rest) != nil {
		_ = srv.Close()
	}
	if failed != nil {
		return fmt.Errorf("serve: %w", failed)
	}
	return nil
}

func isLoopback(addr net.Addr) bool {
	tcp, ok := addr.(*net.TCPAddr)
	return ok && tcp.IP.IsLoopback()
}

func (o *HTTPOptions) handler(streams context.Context, calls *inflight) http.Handler {
	sdk := mcp.NewStreamableHTTPHandler(o.Server, &mcp.StreamableHTTPOptions{
		Logger:              o.Logger,
		SessionTimeout:      o.SessionTimeout,
		MaxRequestBodyBytes: o.MaxBodyBytes,
	})
	mux := http.NewServeMux()
	mux.Handle("/mcp", o.requireToken(o.track(streams, calls, sdk)))
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		writeStatus(w, http.StatusOK, "ok")
	})
	ready := &readiness{check: o.Ready, logger: o.Logger}
	mux.HandleFunc("GET /ready", func(w http.ResponseWriter, r *http.Request) {
		if calls.draining() {
			writeStatus(w, http.StatusServiceUnavailable, "unavailable")
			return
		}
		ready.ServeHTTP(w, r)
	})
	origin := http.NewCrossOriginProtection()
	origin.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.Logger.WarnContext(r.Context(), "refused a request from another origin", "remote", r.RemoteAddr)
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
	}))
	return origin.Handler(mux)
}

func writeStatus(w http.ResponseWriter, code int, status string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, `{"status":"`+status+`"}`)
}

func (o *HTTPOptions) requireToken(next http.Handler) http.Handler {
	if o.Token == "" {
		return next
	}
	want := sha256.Sum256([]byte(o.Token)) // equal lengths for the comparison
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, credential, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		got := sha256.Sum256([]byte(strings.TrimLeft(credential, " ")))
		if !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			o.Logger.WarnContext(r.Context(), "refused a request without the bearer token", "remote", r.RemoteAddr)
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// track counts a POST in calls, refuses a new call during the drain, and ends a
// GET, which is an event stream, when streams ends. A DELETE is not counted: it
// ends a session, and the SDK holds it until the tools of that session return.
func (o *HTTPOptions) track(streams context.Context, calls *inflight, next http.Handler) http.Handler {
	onEnd := func(f func()) (undo func() bool) { return context.AfterFunc(streams, f) }
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet:
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			defer onEnd(cancel)()
			r = r.WithContext(ctx)
		case r.Method != http.MethodPost:
		case calls.begin():
			defer calls.end()
		case !o.startsNoCall(r):
			http.Error(w, "the server is shutting down", http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// startsNoCall reports whether the body of r is something a running call can
// depend on: an answer or a notification of the client, or a ping, without which
// a client with keepalive gives up on the session. A batch is not decoded, so it
// counts as a call.
func (o *HTTPOptions) startsNoCall(r *http.Request) bool {
	body, err := io.ReadAll(io.LimitReader(r.Body, o.MaxBodyBytes))
	if err != nil {
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	msg, err := jsonrpc.DecodeMessage(body)
	if err != nil {
		return false
	}
	call, ok := msg.(*jsonrpc.Request)
	return !ok || !call.IsCall() || call.Method == "ping"
}
