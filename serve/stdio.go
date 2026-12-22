package serve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// StdioOptions configures [Stdio]. The zero value and nil use the defaults.
type StdioOptions struct {
	// DrainTimeout is how long running calls may take to be answered after ctx
	// is cancelled, or to return after the client has left. 0 means 8 seconds, just
	// under Docker's kill delay. Closing the session can take 1 more second.
	DrainTimeout time.Duration

	// Logger gets a warning when the drain runs out. nil means [slog.Default],
	// which writes to stderr unless the program changed it. It must not write to
	// stdout, which carries the protocol.
	Logger *slog.Logger

	// Transport replaces stdin and stdout, so that a test does not have to. nil
	// means those two. On a transport other than [mcp.IOTransport], a handler that
	// is still running can hide that the client has left.
	Transport mcp.Transport
}

// Stdio serves one session on stdin and stdout until ctx is cancelled or the
// client closes stdin. Both return nil. When the client closes stdin the SDK
// cancels the running calls and drops their answers. Stdio waits until they have
// returned, at most for the drain timeout.
func Stdio(ctx context.Context, server *mcp.Server, opts *StdioOptions) error {
	if server == nil {
		return errors.New("serve: the server is nil")
	}
	if opts == nil {
		opts = &StdioOptions{}
	}
	timeout, logger, err := common(opts.DrainTimeout, opts.Logger)
	if err != nil {
		return err
	}
	transport := opts.Transport
	if transport == nil { // what mcp.StdioTransport does (go-sdk v1.9.1 mcp/transport.go:137)
		transport = &mcp.IOTransport{Reader: os.Stdin, Writer: keepOpen{os.Stdout}}
	}

	var calls inflight
	broken := make(chan error, 1)
	server.AddReceivingMiddleware(countCalls(&calls, broken))
	// Not Server.Run: it closes the session as soon as ctx ends, and a closing
	// session drops the answers of the running calls.
	ss, err := server.Connect(context.WithValue(ctx, callsKey{}, &calls), watch(transport, broken), nil)
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	var failed error
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		failed = ss.Wait()
	}()

	select {
	case <-ended:
		return sessionError(failed)
	case cause := <-broken:
		// The session ends when the handlers have returned. A stop does not shorten
		// the wait, because a tool can be about to finish a write.
		limit := time.NewTimer(timeout)
		defer limit.Stop()
		select {
		case <-ended:
			return sessionError(failed)
		case <-limit.C:
			logger.WarnContext(ctx, "the session broke with handlers still running", "drain_timeout", timeout)
			return sessionError(cause)
		}
	case <-ctx.Done():
	}

	rest, cancel := calls.drain(ctx, timeout, logger)
	defer cancel()
	// Close waits for the handlers, so it must not hold up the return.
	go func() { _ = ss.Close() }()
	select {
	case <-ended:
	case <-rest.Done():
	}
	return nil
}

// sessionError wraps the error that broke a session. A client that closes stdin
// is not one.
func sessionError(err error) error {
	if err == nil || errors.Is(err, io.EOF) {
		return nil
	}
	return fmt.Errorf("serve: stdio session: %w", err)
}

// report sends the first error to broken, which has room for one.
func report(broken chan<- error, err error) {
	select {
	case broken <- err:
	default:
	}
}

// watch makes an [mcp.IOTransport] report the first read that fails. The client
// has left then, and the session ends only when every handler has returned.
func watch(transport mcp.Transport, broken chan<- error) mcp.Transport {
	t, ok := transport.(*mcp.IOTransport)
	if !ok {
		return transport
	}
	return &mcp.IOTransport{Reader: &watchedReader{t.Reader, broken}, Writer: t.Writer, MaxLineLength: t.MaxLineLength}
}

type watchedReader struct {
	io.ReadCloser

	broken chan<- error
}

func (r *watchedReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if err != nil {
		report(r.broken, err)
	}
	return n, err
}

// keepOpen leaves stdout open when the session closes.
type keepOpen struct{ io.Writer }

func (keepOpen) Close() error { return nil }

// callsKey marks the contexts of one session. A middleware belongs to the server,
// which can have other sessions, before, after and next to this one.
type callsKey struct{}

// countCalls counts a call until its answer is on the wire. The SDK cancels the
// context of a request after it has written the response, not when the handler
// returns (go-sdk v1.9.1 internal/jsonrpc2/conn.go:750 and :770).
//
// It also reports a session that breaks for another reason than a failed read,
// such as a line that is no message. The SDK then cancels the contexts of the
// running calls with the error as their cause (conn.go:588 and :813), while an
// answered or a cancelled call has a cause that is [context.Canceled].
func countCalls(calls *inflight, broken chan<- error) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			// subscriptions/listen answers only when the session closes, and a client
			// with keepalive closes a session that does not answer a ping.
			if ctx.Value(callsKey{}) != calls || method == "subscriptions/listen" || method == "ping" {
				return next(ctx, method, req)
			}
			if !calls.begin() {
				// A running call can wait for a notification, such as the progress of
				// what it asked the client.
				if strings.HasPrefix(method, "notifications/") {
					return next(ctx, method, req)
				}
				return nil, errors.New("the server is shutting down")
			}
			context.AfterFunc(ctx, func() {
				if cause := context.Cause(ctx); !errors.Is(cause, context.Canceled) {
					report(broken, cause)
				}
			})
			defer func() { context.AfterFunc(ctx, calls.end) }()
			return next(ctx, method, req)
		}
	}
}
