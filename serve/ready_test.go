package serve

import (
	"context"
	"errors"
	"net"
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
		var checks atomic.Int32
		h := newHandler(t, &HTTPOptions{Server: always(nil), Ready: func(ctx context.Context) error {
			if checks.Add(1) > 1 {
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
		synctest.Wait()
		time.Sleep(readyReuse - time.Millisecond)
		if code := ready(t.Context()); code != http.StatusServiceUnavailable || checks.Load() != 1 {
			t.Errorf("inside the reuse time: status %d after %d checks, want the first result", code, checks.Load())
		}
		time.Sleep(time.Millisecond)
		if code := ready(t.Context()); code != http.StatusOK || checks.Load() != 2 {
			t.Errorf("after the reuse time: status %d after %d checks, want a new result", code, checks.Load())
		}
	})
}

// A client such as `printf ... | nc -N` closes its side for writing and then reads
// the answer. net/http ends the context of its request before the check is done.
func TestReadyHalfClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, ln, _ := startPipe(t, &HTTPOptions{Server: always(nil), Ready: func(context.Context) error {
			time.Sleep(time.Second)
			return nil
		}})
		_, server := net.Pipe()
		half := &halfClosed{Conn: server, request: strings.NewReader("GET /ready HTTP/1.1\r\nHost: server\r\nConnection: close\r\n\r\n")}
		ln.conns <- half
		synctest.Sleep(2 * time.Second)
		if got := half.answer.String(); !strings.HasPrefix(got, "HTTP/1.1 200 ") {
			t.Errorf("the answer is %q, want 200", got)
		}
	})
}

// halfClosed is the server's side of a connection whose client has sent a request
// and closed its side for writing.
type halfClosed struct {
	net.Conn

	request *strings.Reader
	answer  logBuffer
}

func (c *halfClosed) Read(p []byte) (int, error) { return c.request.Read(p) }

func (c *halfClosed) Write(p []byte) (int, error) { return c.answer.Write(p) }

func (*halfClosed) SetReadDeadline(time.Time) error { return nil }

func (*halfClosed) SetWriteDeadline(time.Time) error { return nil }

func (*halfClosed) SetDeadline(time.Time) error { return nil }

// The check ignores its context, so only the handler can end the wait.
func TestReadyHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var checks atomic.Int32
		release := make(chan struct{})
		logger, log := newLog()
		h := newHandler(t, &HTTPOptions{Server: always(nil), Logger: logger, Ready: func(context.Context) error {
			checks.Add(1)
			<-release
			return nil
		}})
		for i, want := range []time.Duration{readyTimeout, 0} {
			begin := time.Now()
			rec := request(t, h, http.MethodGet, "/ready", nil)
			if got := time.Since(begin); rec.Code != http.StatusServiceUnavailable || got != want {
				t.Errorf("request %d got %d after %v, want 503 after %v", i, rec.Code, got, want)
			}
		}
		if checks.Load() != 1 || log.warnings() != 2 {
			t.Errorf("%d checks ran, want 1; want a warning for each request:\n%s", checks.Load(), log)
		}
		close(release)
		synctest.Sleep(readyReuse)
		if rec := request(t, h, http.MethodGet, "/ready", nil); rec.Code != http.StatusOK || checks.Load() != 2 {
			t.Errorf("after the check returned: status %d after %d checks, want a new check", rec.Code, checks.Load())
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
