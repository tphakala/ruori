package serve

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestReady(t *testing.T) {
	tests := []struct {
		name  string
		check func(context.Context) error
		code  int
		body  string
	}{
		{"no check", nil, http.StatusOK, `{"status":"ok"}`},
		{"ready", func(context.Context) error { return nil }, http.StatusOK, `{"status":"ok"}`},
		{"error", func(context.Context) error { return errors.New("upstream detail") }, http.StatusServiceUnavailable, `{"status":"unavailable"}`},
		{"panic", func(context.Context) error { panic("upstream detail") }, http.StatusServiceUnavailable, `{"status":"unavailable"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger, log := newLog()
			h := newHandler(t, &HTTPOptions{Server: always(nil), Ready: tt.check, Logger: logger})
			// The second request shows that the first one left the endpoint free.
			for range 2 {
				rec := request(t, h, http.MethodGet, "/ready", nil)
				if rec.Code != tt.code || rec.Body.String() != tt.body {
					t.Errorf("/ready = %d %s, want %d %s", rec.Code, rec.Body, tt.code, tt.body)
				}
			}
			if failed := tt.code != http.StatusOK; failed != strings.Contains(log.String(), "upstream detail") {
				t.Errorf("status %d with this log:\n%s", tt.code, log)
			}
		})
	}
}

func TestReadyReuse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		checks := 0
		h := newHandler(t, &HTTPOptions{Server: always(nil), Ready: func(ctx context.Context) error {
			checks++
			if checks > 1 {
				return nil
			}
			<-ctx.Done()
			return ctx.Err()
		}})
		ready := func(ctx context.Context) int {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/ready", http.NoBody))
			return rec.Code
		}

		gone, leave := context.WithCancel(t.Context())
		leave()
		begin := time.Now()
		if code := ready(gone); code != http.StatusServiceUnavailable {
			t.Errorf("a check that ran out of time gave %d, want 503", code)
		}
		if got := time.Since(begin); got != readyTimeout {
			t.Errorf("the check of a client that has gone ran %v, want %v", got, readyTimeout)
		}
		time.Sleep(readyReuse - time.Millisecond)
		if code := ready(t.Context()); code != http.StatusServiceUnavailable || checks != 1 {
			t.Errorf("inside the reuse time: status %d after %d checks, want the first result", code, checks)
		}
		time.Sleep(time.Millisecond)
		if code := ready(t.Context()); code != http.StatusOK || checks != 2 {
			t.Errorf("after the reuse time: status %d after %d checks, want a new result", code, checks)
		}
	})
}

func TestReadyOneAtATime(t *testing.T) {
	var running, overlaps atomic.Int32
	h := newHandler(t, &HTTPOptions{Server: always(nil), Ready: func(context.Context) error {
		if running.Add(1) > 1 {
			overlaps.Add(1)
		}
		time.Sleep(10 * time.Millisecond)
		running.Add(-1)
		return nil
	}})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { request(t, h, http.MethodGet, "/ready", nil) })
	}
	wg.Wait()
	if n := overlaps.Load(); n != 0 {
		t.Errorf("%d checks started while another one ran", n)
	}
}
