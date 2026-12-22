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

// inflight counts the calls that are running. After stop it admits no more and
// reports when the last one has ended.
type inflight struct {
	mu   sync.Mutex
	n    int
	idle func() // set by stop
}

// begin admits a call, which must then call end, or reports false after a stop.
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
		f.idle()
	}
}

// stop admits no more calls and runs idle once when none is left. It is called
// once. idle runs with the lock held, so it must not block or call back.
func (f *inflight) stop(idle func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.idle = idle
	if f.n == 0 {
		idle()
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
