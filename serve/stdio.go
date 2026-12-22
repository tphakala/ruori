package serve

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// StdioOptions configures [Stdio]. The zero value and nil use the defaults.
type StdioOptions struct {
	// DrainTimeout is how long running calls may take to be answered after ctx
	// is cancelled. 0 means 8 seconds, just under Docker's kill delay.
	DrainTimeout time.Duration

	// Logger gets a warning when the drain runs out. nil means [slog.Default],
	// which writes to stderr unless the program changed it. It must not write to
	// stdout, which carries the protocol.
	Logger *slog.Logger
}

// Stdio serves one session on stdin and stdout until ctx is cancelled or the
// client closes stdin. Both return nil. When the client closes stdin the SDK
// cancels the running calls and drops their answers.
func Stdio(ctx context.Context, server *mcp.Server, opts *StdioOptions) error {
	return session(ctx, server, &mcp.StdioTransport{}, opts)
}

func session(ctx context.Context, server *mcp.Server, transport mcp.Transport, opts *StdioOptions) error {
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

	var calls inflight
	server.AddReceivingMiddleware(countCalls(&calls))
	// Not Server.Run: it closes the session as soon as ctx ends, and a closing
	// session drops the answers of the running calls.
	ss, err := server.Connect(context.WithValue(ctx, callsKey{}, &calls), transport, nil)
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
		if failed != nil {
			return fmt.Errorf("serve: stdio session: %w", failed)
		}
		return nil
	case <-ctx.Done():
	}

	drain, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	idle := make(chan struct{})
	calls.stop(func() { close(idle) })
	select {
	case <-idle: // also when the client leaves, which cancels the running calls
	case <-drain.Done():
		logger.WarnContext(ctx, "stopped with calls still running", "drain_timeout", timeout)
	}
	// Close waits for the handlers, so it must not hold up the return.
	go func() { _ = ss.Close() }()
	select {
	case <-ended:
	case <-drain.Done():
	}
	return nil
}

// callsKey marks the contexts of one session. A middleware belongs to the server,
// which can have other sessions, before, after and next to this one.
type callsKey struct{}

// countCalls counts a call until its answer is on the wire. The SDK cancels the
// context of a request after it has written the response, not when the handler
// returns (go-sdk v1.9.1 internal/jsonrpc2/conn.go:750 and :770).
func countCalls(calls *inflight) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			// subscriptions/listen answers only when the session closes.
			if ctx.Value(callsKey{}) != calls || method == "subscriptions/listen" {
				return next(ctx, method, req)
			}
			if !calls.begin() {
				return nil, errors.New("the server is shutting down")
			}
			defer func() { context.AfterFunc(ctx, calls.end) }()
			return next(ctx, method, req)
		}
	}
}
