// Package serve runs an MCP server over stdio, streamable HTTP or a unix socket
// and stops it without losing a call that is running.
//
// [Stdio], [HTTP], [Unix] and [Listener] block until ctx is cancelled or the
// transport ends. A cancelled ctx is a requested stop: the runner takes no new
// calls, gives the running ones the drain timeout to be answered, and returns
// nil. The package installs no signal handler, so a program passes a context from
// [signal.NotifyContext].
//
// The SDK does not end the context of a running handler at a stop. Give the
// tools the same ctx when they should end early.
//
// The rules and the reasons for them are in docs/design/serve.md.
package serve

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// defaultDrain is just under the 10 seconds Docker waits between SIGTERM and
// SIGKILL.
const defaultDrain = 8 * time.Second

// common checks and completes the settings every runner has.
func common(drain time.Duration, logger *slog.Logger) (time.Duration, *slog.Logger, error) {
	if drain < 0 {
		return 0, nil, errors.New("serve: DrainTimeout is negative")
	}
	if drain == 0 {
		drain = defaultDrain
	}
	if logger == nil {
		logger = slog.Default()
	}
	return drain, logger, nil
}

// restTimeout is for what is left to do after the last call was answered. No call
// waits for it.
const restTimeout = time.Second

// inflight counts the calls that are running, until drain waits for the last one.
type inflight struct {
	mu   sync.Mutex
	n    int
	idle chan struct{} // made by drain, closed when no call runs
}

// begin admits a call, which must then call end, or reports false during a drain.
func (f *inflight) begin() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.idle != nil {
		return false
	}
	f.n++
	return true
}

func (f *inflight) end() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n--
	if f.n == 0 && f.idle != nil {
		close(f.idle)
	}
}

func (f *inflight) draining() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.idle != nil
}

// drain admits no more calls and waits for the running ones, at most for timeout.
// The context it returns is for the rest of the stop: it ends after restTimeout,
// or has ended already when calls are still running. It is called once.
func (f *inflight) drain(ctx context.Context, timeout time.Duration, logger *slog.Logger) (rest context.Context, cancel context.CancelFunc) {
	idle := make(chan struct{})
	f.mu.Lock()
	f.idle = idle
	if f.n == 0 {
		close(idle)
	}
	f.mu.Unlock()

	ctx = context.WithoutCancel(ctx) // it was the cancel that asked for the stop
	limit := time.NewTimer(timeout)
	defer limit.Stop()
	select {
	case <-idle:
		return context.WithTimeout(ctx, restTimeout)
	case <-limit.C:
		logger.WarnContext(ctx, "stopped with calls still running", "drain_timeout", timeout)
		return context.WithTimeout(ctx, 0)
	}
}

// unlessStopped returns err, or nil when ctx was cancelled: the caller asked for
// the stop that made err.
func unlessStopped(ctx context.Context, err error) error {
	select {
	case <-ctx.Done():
		return nil
	default:
		return err
	}
}
