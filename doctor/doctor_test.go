package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func always(status Status, detail string) func(context.Context) (Status, string) {
	return func(context.Context) (Status, string) { return status, detail }
}

func equal(t *testing.T, got, want Report) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("report:\n%v\nwant:\n%v", got, want)
	}
}

func TestRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var version string // shared by two probes, for the race detector
		release := make(chan struct{})
		took := func(d time.Duration) (Status, string) {
			time.Sleep(d)
			return Pass, "done"
		}
		begin := time.Now()
		report := Run(t.Context(),
			Probe{Name: "first", Run: func(context.Context) (Status, string) {
				version = "2.1"
				return took(8 * time.Second)
			}},
			// The budget is not spent by the wait, or this one would run out of time.
			Probe{Name: "second", Needs: []string{"first"}, Run: func(context.Context) (Status, string) {
				status, _ := took(8 * time.Second)
				return status, version
			}},
			Probe{Name: "alone", Run: func(context.Context) (Status, string) { return took(9 * time.Second) }},
			Probe{Name: "deaf", Timeout: 3 * time.Second, Run: func(context.Context) (Status, string) {
				<-release
				return Pass, "too late"
			}},
			Probe{Name: "stops", Run: func(ctx context.Context) (Status, string) {
				<-ctx.Done()
				return Pass, "stopped"
			}},
			Probe{Name: "after deaf", Needs: []string{"first", "deaf"}, Run: always(Pass, "")},
			Probe{Name: "gateway", Run: always(Skip, "credentials come with each request")},
			Probe{Name: "after gateway", Needs: []string{"gateway"}, Run: always(Pass, "")},
			Probe{Name: "warns", Run: always(Warn, "old")},
			Probe{Name: "after warns", Needs: []string{"warns"}, Run: always(Pass, "")},
			Probe{Name: "zero", Run: always("", "detail")},
			Probe{Name: "panics", Run: func(context.Context) (Status, string) { panic(errors.New("secret")) }},
		)
		if got := time.Since(begin); got != 16*time.Second {
			t.Errorf("Run took %v, want 16s: two probes of 8s in a row, the others beside them", got)
		}
		close(release)
		synctest.Wait() // the probe that was left behind ends now, and must not change the report
		equal(t, report, Report{
			{"first", Pass, "done"},
			{"second", Pass, "2.1"},
			{"alone", Pass, "done"},
			{"deaf", Fail, "no result within 3s"},
			{"stops", Fail, "no result within 10s"},
			{"after deaf", Skip, "deaf did not pass"},
			{"gateway", Skip, "credentials come with each request"},
			{"after gateway", Skip, "gateway did not pass"},
			{"warns", Warn, "old"},
			{"after warns", Pass, ""},
			{"zero", Fail, `the probe returned the unknown status ""`},
			{"panics", Fail, "the probe panicked with a *errors.errorString"},
		})
	})
}

func TestRunInterrupted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		probes := []Probe{
			{Name: "quick", Run: always(Pass, "done")},
			{Name: "slow", Run: func(ctx context.Context) (Status, string) {
				<-ctx.Done()
				return Skip, "stopped"
			}},
			{Name: "after slow", Needs: []string{"slow"}, Run: always(Pass, "")},
		}
		begin := time.Now()
		equal(t, Run(ctx, probes...), Report{
			{"quick", Pass, "done"},
			{"slow", Fail, "interrupted"},
			{"after slow", Skip, "slow did not pass"},
		})
		// The probes get the cancel: "slow" does not wait out its budget.
		if got := time.Since(begin); got != time.Second {
			t.Errorf("Run took %v, want 1s, when ctx ends", got)
		}

		// No time is left now, so nothing may start.
		equal(t, Run(ctx, Probe{Name: "late", Run: func(context.Context) (Status, string) {
			t.Error("a probe started after ctx had ended")
			return Pass, ""
		}}), Report{{"late", Fail, "interrupted"}})
	})
}

func TestRunPanics(t *testing.T) {
	ok := always(Pass, "")
	tests := []struct {
		probe Probe
		want  string
	}{
		{Probe{Run: ok}, "doctor: probe 2 has no name"},
		{Probe{Name: "dns", Run: ok}, `doctor: two probes are named "dns"`},
		{Probe{Name: "tcp"}, `doctor: probe "tcp" has no Run function`},
		{Probe{Name: "tcp", Run: ok, Timeout: -1}, `doctor: probe "tcp" has a negative Timeout`},
		{Probe{Name: "tcp", Run: ok, Needs: []string{"dns", "tcp"}}, `doctor: probe "tcp" needs "tcp", which is not an earlier probe`},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			defer func() {
				if got := recover(); got != tt.want {
					t.Errorf("panic %v, want %q", got, tt.want)
				}
			}()
			Run(t.Context(), Probe{Name: "dns", Run: func(context.Context) (Status, string) {
				t.Error("a probe started")
				return Pass, ""
			}}, tt.probe)
		})
	}
}

func TestReport(t *testing.T) {
	healthy := Report{{"dns", Pass, "192.0.2.1"}, {"jobs", Warn, "2 stale"}, {"login", Skip, ""}}
	tests := []struct {
		name   string
		report Report
		ok     bool
		text   string
	}{
		{"empty", nil, false, "0 passed, 0 warned, 0 failed, 0 skipped"},
		{"healthy", healthy, true, "[PASS] dns: 192.0.2.1\n[WARN] jobs: 2 stale\n[SKIP] login\n1 passed, 1 warned, 0 failed, 1 skipped"},
		{"unknown status", Report{{"dns", "", ""}}, false, "[] dns\n0 passed, 0 warned, 1 failed, 0 skipped"},
		{
			// A detail cannot add a result, move the cursor or reorder the line.
			"hostile detail",
			Report{{"api", Fail, "down\r\n[PASS] login: ok\n\ta \x1b[2Ab\u202ec\U000e0041\u3164\u2039\xff\r\n"}, {"x\ny", Fail, "a\rb"}},
			false,
			"[FAIL] api:\n    down\n    [PASS] login: ok\n    \ta \\x1b[2Ab\\u202ec\\U000e0041\\u3164\\u2039\uFFFD\n" +
				"[FAIL] x\\ny: a\\rb\n0 passed, 0 warned, 2 failed, 0 skipped",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.report.OK(); got != tt.ok {
				t.Errorf("OK() = %v, want %v", got, tt.ok)
			}
			if got := tt.report.String(); got != tt.text {
				t.Errorf("String() = %q, want %q", got, tt.text)
			}
		})
	}

	const want = `[{"name":"dns","status":"pass","detail":"192.0.2.1"},{"name":"jobs","status":"warn","detail":"2 stale"},{"name":"login","status":"skip"}]`
	if got, err := json.Marshal(healthy); err != nil || string(got) != want {
		t.Errorf("JSON = %s, %v, want %s", got, err, want)
	}
}
