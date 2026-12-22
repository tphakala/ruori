package serve

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

const (
	readyTimeout = 5 * time.Second
	readyReuse   = time.Second
)

// readiness serves /ready. Anyone can call it, so one check runs at a time and
// its result is reused.
type readiness struct {
	check  func(context.Context) error
	logger *slog.Logger

	mu   sync.Mutex
	last *checkRun
}

// checkRun is one run of the check. ok and at are valid once done is closed.
type checkRun struct {
	done chan struct{}
	late <-chan struct{} // closed at the timeout, and after done
	ok   bool
	at   time.Time
}

func (h *readiness) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.check == nil || h.ready(r.Context()) {
		writeStatus(w, http.StatusOK, "ok")
		return
	}
	writeStatus(w, http.StatusServiceUnavailable, "unavailable")
}

// ready waits for a check that may never return, so it also stops at the timeout
// of the check. It does not stop when ctx ends: net/http ends it for a client that
// only closes its side for writing and still reads the answer, too.
func (h *readiness) ready(ctx context.Context) bool {
	run := h.current(ctx)
	select {
	case <-run.done:
	case <-run.late:
	}
	if run.ended() {
		return run.ok
	}
	h.logger.WarnContext(ctx, "not ready", "err", "the check is still running")
	return false
}

// current returns the check that is running, or the last one while its result can
// be used, or else a new one.
func (h *readiness) current(ctx context.Context) *checkRun {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.last == nil || h.last.ended() && time.Since(h.last.at) >= readyReuse {
		h.last = h.start(ctx)
	}
	return h.last
}

func (h *readiness) start(ctx context.Context) *checkRun {
	// The result is for every caller, so it must not depend on this one staying.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), readyTimeout)
	run := &checkRun{done: make(chan struct{}), late: ctx.Done()}
	go func() {
		defer cancel()
		err := h.run(ctx)
		if err != nil {
			h.logger.WarnContext(ctx, "not ready", "err", err)
		}
		run.ok, run.at = err == nil, time.Now()
		close(run.done)
	}()
	return run
}

func (r *checkRun) ended() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

func (h *readiness) run(ctx context.Context) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("the check panicked: %v", v)
		}
	}()
	return h.check(ctx)
}
