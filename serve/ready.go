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

	mu sync.Mutex // held while the check runs
	at time.Time  // when the last check ended
	ok bool
}

func (h *readiness) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.check == nil || h.ready(r.Context()) {
		writeStatus(w, http.StatusOK, "ok")
		return
	}
	writeStatus(w, http.StatusServiceUnavailable, "unavailable")
}

func (h *readiness) ready(ctx context.Context) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if time.Since(h.at) < readyReuse {
		return h.ok
	}
	// The result is for every caller, so it must not depend on this one staying.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), readyTimeout)
	defer cancel()
	err := h.run(ctx)
	if err != nil {
		h.logger.WarnContext(ctx, "not ready", "err", err)
	}
	h.ok, h.at = err == nil, time.Now()
	return h.ok
}

func (h *readiness) run(ctx context.Context) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("the check panicked: %v", v)
		}
	}()
	return h.check(ctx)
}
