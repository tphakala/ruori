package redact_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tphakala/ruori/redact"
)

type panics struct{ error }

func (panics) Unwrap() error { panic("no") }

// endlessError has a chain of network errors without an end: the As method of what
// it wraps makes up the next one.
type (
	endlessError struct{}
	madeUpError  struct{}
)

func (endlessError) Error() string   { return "endless" }
func (endlessError) Timeout() bool   { return false }
func (endlessError) Temporary() bool { return false }
func (endlessError) Unwrap() error   { return madeUpError{} }
func (madeUpError) Error() string    { return "made up" }
func (madeUpError) As(target any) bool {
	e, ok := target.(*net.Error)
	if ok {
		*e = endlessError{}
	}
	return ok
}

// listen serves every connection with serve and closes it.
func listen(t *testing.T, serve func(net.Conn)) string {
	t.Helper()
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				serve(conn)
			}()
		}
	}()
	return ln.Addr().String()
}

func readSome(conn net.Conn) { _, _ = conn.Read(make([]byte, 1024)) }

func TestReason(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	secure := httptest.NewUnstartedServer(http.NotFoundHandler())
	strict := httptest.NewUnstartedServer(http.NotFoundHandler())
	strict.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert, MinVersion: tls.VersionTLS12}
	for _, s := range []*httptest.Server{secure, strict} {
		s.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelInfo)
		s.StartTLS()
		t.Cleanup(s.Close)
	}
	trusted := x509.NewCertPool()
	trusted.AddCert(secure.Certificate())
	plainHTTP := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(plainHTTP.Close)

	silent := listen(t, func(net.Conn) { <-ctx.Done() })
	greeting := listen(t, func(c net.Conn) {
		readSome(c)
		_, _ = io.WriteString(c, "SSH-2.0-example\r\n")
		<-ctx.Done()
	})
	closing := listen(t, func(c net.Conn) {
		readSome(c)
		if tcp, ok := c.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
		<-ctx.Done()
	})
	resetting := listen(t, func(c net.Conn) {
		if tcp, ok := c.(*net.TCPConn); ok {
			_ = tcp.SetLinger(0)
		}
		_, _ = c.Read(make([]byte, 1))
	})
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refused := ln.Addr().String()
	_ = ln.Close()

	expired, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	t.Cleanup(cancel)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()

	good := &tls.Config{RootCAs: trusted, ServerName: "example.com"}
	unknown := &tls.Config{RootCAs: x509.NewCertPool(), ServerName: "example.com"}
	other := &tls.Config{RootCAs: trusted, ServerName: "other.example"}
	late := &tls.Config{RootCAs: trusted, ServerName: "example.com", Time: func() time.Time { return time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC) }}

	dial := func(ctx context.Context, addr string, cfg *tls.Config) error {
		conn, err := (&tls.Dialer{Config: cfg}).DialContext(ctx, "tcp", addr)
		if err == nil {
			_ = conn.Close()
		}
		return err
	}
	get := func(ctx context.Context, addr string, tr *http.Transport) error {
		defer tr.CloseIdleConnections()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://user:"+secret+"@"+addr+"/", http.NoBody)
		if err != nil {
			return err
		}
		res, err := (&http.Client{Transport: tr}).Do(req)
		if err == nil {
			_ = res.Body.Close()
		}
		return err
	}
	read := func(addr string, wait time.Duration) error {
		conn, err := new(net.Dialer).DialContext(ctx, "tcp", addr)
		if err != nil {
			return err
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(wait))
		_, _ = conn.Write([]byte("xx"))
		_, err = conn.Read(make([]byte, 1))
		return err
	}
	parse := func(raw string) error { _, err := url.Parse(raw); return err }
	socket := func(errno error) error {
		return &url.Error{Op: "Get", Err: &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", errno)}}
	}

	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, ""},
		{"unknown", errors.New(secret), "request failed"},
		{"cancelled", get(cancelled, silent, &http.Transport{TLSClientConfig: good}), "request cancelled"},
		{"no such host", &url.Error{Op: "Get", Err: &net.OpError{Op: "dial", Err: &net.DNSError{Name: secret, IsNotFound: true}}}, "host name not found"},
		{"resolver timeout", &net.DNSError{Name: secret, IsTimeout: true}, "DNS lookup failed"},
		{"unknown authority, dial", dial(ctx, secure.Listener.Addr().String(), unknown), "TLS certificate signed by an unknown authority"},
		{"unknown authority, client", get(ctx, secure.Listener.Addr().String(), &http.Transport{TLSClientConfig: unknown}), "TLS certificate signed by an unknown authority"},
		{"another host", get(ctx, secure.Listener.Addr().String(), &http.Transport{TLSClientConfig: other}), "TLS certificate is for another host name"},
		{"expired", get(ctx, secure.Listener.Addr().String(), &http.Transport{TLSClientConfig: late}), "TLS certificate expired or not valid yet"},
		{"other certificate error", &tls.CertificateVerificationError{Err: x509.CertificateInvalidError{Reason: x509.NotAuthorizedToSign}}, "TLS certificate verification failed"},
		{"HTTP peer, dial", dial(ctx, plainHTTP.Listener.Addr().String(), good), "the peer does not speak TLS"},
		{"HTTP peer, client", get(ctx, plainHTTP.Listener.Addr().String(), &http.Transport{TLSClientConfig: good}), "the peer does not speak TLS"},
		{"other plain peer", get(ctx, greeting, &http.Transport{TLSClientConfig: good}), "the peer does not speak TLS"},
		{"client certificate wanted", get(ctx, strict.Listener.Addr().String(), &http.Transport{TLSClientConfig: good}), "the peer refused the TLS connection"},
		{"deadline", dial(expired, silent, good), "request timed out"},
		{"handshake timeout", get(ctx, silent, &http.Transport{TLSClientConfig: good, TLSHandshakeTimeout: 50 * time.Millisecond}), "request timed out"},
		{"read deadline", read(silent, 50*time.Millisecond), "request timed out"},
		{"wrapped deadline", &url.Error{Op: "Get", Err: fmt.Errorf("retry: %w", context.DeadlineExceeded)}, "request timed out"},
		{"timed out in the system", socket(errSystemTimedOut), "request timed out"},
		{"wrapped read deadline", &url.Error{Op: "Get", Err: fmt.Errorf("broken: %w", &net.OpError{Op: "read", Err: os.ErrDeadlineExceeded})}, "request timed out"},
		{"endless", endlessError{}, "request failed"},
		{"below a nil pointer", &url.Error{Op: "Get", Err: errors.Join((*net.OpError)(nil), io.EOF)}, "connection closed early"},
		{"refused", get(ctx, refused, &http.Transport{}), "connection refused"},
		{"reset", read(resetting, 5*time.Second), "connection reset"},
		{"unreachable host", socket(errSystemHostUnreachable), "host or network unreachable"},
		{"unreachable network", socket(errSystemNetUnreachable), "host or network unreachable"},
		{"closed", dial(ctx, closing, good), "connection closed early"},
		{"cut short", fmt.Errorf("read body: %w", io.ErrUnexpectedEOF), "connection closed early"},
		{"unknown network error", &net.OpError{Op: "write", Err: errors.New(secret)}, "network error"},
		{"URL", parse("https://admin:" + secret + "@exa mple.com"), "invalid URL"},
		{"other URL error", &url.Error{Op: "Get", URL: secret, Err: errors.New(secret)}, "network error"},
		{"nil pointer in a join", errors.Join((*net.OpError)(nil), context.DeadlineExceeded), "request timed out"},
		{"nil pointer", (*net.OpError)(nil), "request failed"},
		{"join", fmt.Errorf("a: %w", errors.Join(errors.New(secret), &net.DNSError{Name: secret})), "DNS lookup failed"},
		{"a method that panics", panics{errors.New(secret)}, "request failed"},
	}
	for _, tc := range cases {
		if got := redact.Reason(tc.err); got != tc.want || strings.Contains(got, secret) {
			t.Errorf("%s: Reason(%T %q) = %q, want %q", tc.name, tc.err, fmt.Sprint(tc.err), got, tc.want)
		}
	}
}
