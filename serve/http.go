package serve

import (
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
	// token, which a listener that is not on a loopback address refuses.
	Token string

	// AllowNoToken lets a listener that is not on a loopback address run without
	// a Token, because something else decides who can connect: a proxy that
	// authenticates, or the mode of a unix socket given to [Listener].
	AllowNoToken bool

	// Ready reports whether the server can do its work, for /ready. nil means
	// always. It must return when its context ends, which is after 5 seconds.
	// One check runs at a time and its result is used for 1 second. The error is
	// logged and never sent to the client.
	Ready func(context.Context) error

	// SessionTimeout ends a session that has received no POST for this long, even
	// with an event stream open. 0 means 8 hours, and a negative value means never.
	SessionTimeout time.Duration

	// MaxBodyBytes limits a request body. 0 means the SDK's default, 4 MiB.
	MaxBodyBytes int64

	// DrainTimeout is how long running calls may take to be answered after ctx
	// is cancelled. 0 means 8 seconds, just under Docker's kill delay.
	DrainTimeout time.Duration

	// Logger gets refused requests, failed readiness checks, a drain that ran
	// out, and what net/http and the SDK's handler log. nil means [slog.Default].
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
// is cancelled, and then returns nil.
//
// The endpoint is /mcp. /health answers while the process runs and /ready asks
// [HTTPOptions.Ready]; neither needs the token. Requests a browser sends from
// another origin are refused.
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
// systemd. It closes ln before it returns, whatever it returns.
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
	var posts inflight
	srv := &http.Server{
		Handler:           o.handler(streams, &posts),
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(o.Logger.Handler(), slog.LevelWarn),
		// No WriteTimeout: it cuts event streams and long calls.
	}
	// The streams end after the running calls: a client whose stream ends gives up
	// on the whole session, pending calls included, when it cannot reconnect.
	srv.RegisterOnShutdown(func() { posts.stop(endStreams) })

	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	var failed error
	select {
	case failed = <-served:
	case <-ctx.Done():
	}

	drain, cancel := context.WithTimeout(context.WithoutCancel(ctx), o.DrainTimeout)
	defer cancel()
	if err := srv.Shutdown(drain); err != nil {
		o.Logger.WarnContext(ctx, "stopped with requests still running", "drain_timeout", o.DrainTimeout, "err", err)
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

func (o *HTTPOptions) handler(streams context.Context, posts *inflight) http.Handler {
	sdk := mcp.NewStreamableHTTPHandler(o.Server, &mcp.StreamableHTTPOptions{
		Logger:              o.Logger,
		SessionTimeout:      o.SessionTimeout,
		MaxRequestBodyBytes: o.MaxBodyBytes,
	})
	mux := http.NewServeMux()
	mux.Handle("/mcp", o.requireToken(track(streams, posts, sdk)))
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		writeStatus(w, http.StatusOK, "ok")
	})
	mux.Handle("GET /ready", &readiness{check: o.Ready, logger: o.Logger})
	return http.NewCrossOriginProtection().Handler(mux)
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

// track counts every request but GET in posts, and ends a GET, which is an event
// stream, when streams ends.
func track(streams context.Context, posts *inflight, next http.Handler) http.Handler {
	onEnd := func(f func()) (undo func() bool) { return context.AfterFunc(streams, f) }
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			defer onEnd(cancel)()
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		if !posts.begin() {
			http.Error(w, "the server is shutting down", http.StatusServiceUnavailable)
			return
		}
		defer posts.end()
		next.ServeHTTP(w, r)
	})
}
