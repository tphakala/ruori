// Package doctor runs a server's preflight checks and reports what works.
//
// [Run] runs the probes, each within its own budget, and returns a [Report] in
// the order they were given. Probes run at the same time, except that one waits
// for those it needs:
//
//	report := doctor.Run(ctx,
//		doctor.Probe{Name: "dns", Run: doctor.DNS(host)},
//		doctor.Probe{Name: "tcp", Needs: []string{"dns"}, Run: doctor.TCP(addr)},
//		doctor.Probe{Name: "tls", Needs: []string{"tcp"}, Run: doctor.TLS(addr, tlsConfig)},
//		doctor.Probe{Name: "credentials", Needs: []string{"tls"}, Run: func(ctx context.Context) (doctor.Status, string) {
//			if err := client.Ping(ctx); err != nil {
//				return doctor.Fail, redact.Reason(err)
//			}
//			return doctor.Pass, "token accepted"
//		}},
//	)
//	fmt.Println(report)
//	if !report.OK() {
//		os.Exit(1)
//	}
//
// [DNS], [TCP] and [TLS] make the Run function of a network probe. A check of
// the credentials is the server's own, made with the client the server uses.
//
// The package does not redact a detail. For an error use fixed text, such as
// [redact.Reason] gives, and not the text of the error.
//
// The rules and the reasons for them are in docs/design/doctor.md.
package doctor

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tphakala/ruori/internal/escape"
)

const defaultTimeout = 10 * time.Second

// Status is the outcome of a probe. A probe that returns a value other than
// these, such as "", has failed.
type Status string

const (
	Pass Status = "pass"
	Warn Status = "warn" // worth a look, but not broken
	Fail Status = "fail"
	Skip Status = "skip" // not checked, on purpose or because a need did not pass
)

func (s Status) healthy() bool { return s == Pass || s == Warn || s == Skip }

// Probe is one check.
type Probe struct {
	// Name identifies the probe in the report and in Needs.
	Name string

	// Needs names probes given before this one. This one starts when they have
	// ended, and is skipped unless each passed or warned. It can then read the
	// variables they wrote. Without Needs that is a data race.
	Needs []string

	// Timeout is the budget of the Run field, counted from when it is called. 0
	// means 10 seconds.
	Timeout time.Duration

	// Run does the check. It returns the status and a detail for the reader, which
	// can be empty and can have several lines. It has a goroutine of its own and
	// should return when ctx ends. The package's Run does not wait for that: once
	// ctx has ended, this function can still be running when Run returns.
	Run func(ctx context.Context) (Status, string)
}

// Result is the outcome of one probe.
type Result struct {
	Name   string `json:"name"`
	Status Status `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// Report holds one result per probe, in the order the probes were given.
type Report []Result

// Run runs the probes and returns when each has a result. It does not wait for a
// probe whose budget is spent, or for any probe once ctx has ended. Those have
// failed.
//
// Run panics, before any probe starts, on an empty or repeated name, a nil Run
// function, a negative timeout, and a need that is not an earlier probe.
func Run(ctx context.Context, probes ...Probe) Report {
	index := check(probes)
	report := make(Report, len(probes))
	ended := make([]chan struct{}, len(probes))
	for i := range ended {
		ended[i] = make(chan struct{})
	}
	var wg sync.WaitGroup
	for i, p := range probes {
		wg.Go(func() {
			defer close(ended[i])
			for _, need := range p.Needs {
				j := index[need]
				<-ended[j]
				if s := report[j].Status; s != Pass && s != Warn {
					report[i] = Result{p.Name, Skip, need + " did not pass"}
					return
				}
			}
			status, detail := p.outcome(ctx)
			report[i] = Result{p.Name, status, detail}
		})
	}
	wg.Wait()
	return report
}

// check panics on probes that can never work, and returns the position of each.
func check(probes []Probe) map[string]int {
	index := make(map[string]int, len(probes))
	for i, p := range probes {
		if p.Name == "" {
			panic(fmt.Sprintf("doctor: probe %d has no name", i+1))
		}
		if _, ok := index[p.Name]; ok {
			panic(fmt.Sprintf("doctor: two probes are named %q", p.Name))
		}
		if p.Run == nil {
			panic(fmt.Sprintf("doctor: probe %q has no Run function", p.Name))
		}
		if p.Timeout < 0 {
			panic(fmt.Sprintf("doctor: probe %q has a negative Timeout", p.Name))
		}
		for _, need := range p.Needs {
			if _, ok := index[need]; !ok {
				panic(fmt.Sprintf("doctor: probe %q needs %q, which is not an earlier probe", p.Name, need))
			}
		}
		index[p.Name] = i
	}
	return index
}

// outcome runs the probe within its budget. A probe that is left behind can write
// only to done, so it does not touch the report.
func (p *Probe) outcome(parent context.Context) (status Status, detail string) {
	const interrupted = "interrupted"
	if parent.Err() != nil {
		return Fail, interrupted
	}
	timeout := cmp.Or(p.Timeout, defaultTimeout)
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	done := make(chan Result, 1)
	go func() {
		// Nobody else can recover this goroutine. The value of a panic can hold
		// anything, so only its type is shown.
		defer func() {
			if v := recover(); v != nil {
				done <- Result{Status: Fail, Detail: fmt.Sprintf("the probe panicked with a %T", v)}
			}
		}()
		status, detail := p.Run(ctx)
		done <- Result{Status: status, Detail: detail}
	}()
	var res Result
	select {
	case res = <-done:
	case <-ctx.Done():
	}
	// Also when there is a result: a probe can see the end of ctx first, and what it
	// returns then says nothing about what it checks. ctx is read before parent,
	// because a parent has its error before it ends its children (Go 1.27.5,
	// context/context.go:562). A cancel seen in ctx is therefore seen in parent too.
	ended := ctx.Err()
	switch {
	case parent.Err() != nil:
		return Fail, interrupted
	case ended != nil:
		return Fail, fmt.Sprintf("no result within %v", timeout)
	case res.Status != Fail && !res.Status.healthy():
		return Fail, fmt.Sprintf("the probe returned the unknown status %q", string(res.Status))
	}
	return res.Status, res.Detail
}

// OK reports whether no probe failed. A warning and a skipped probe are not
// failures. An empty report is not OK, because no probe ran.
func (r Report) OK() bool {
	return len(r) > 0 && !slices.ContainsFunc(r, func(res Result) bool { return !res.Status.healthy() })
}

// String returns the report for a terminal: one line "[PASS] name: detail" per
// probe, then the counts, without a newline at the end. A detail of several lines
// follows its name on lines of its own, indented, so that it cannot pass for the
// result of another probe. Hidden characters other than tab, and the angle
// bracket lookalikes that the fence escapes, are shown as Go escapes, such as
// \x1b.
func (r Report) String() string {
	var b strings.Builder
	counts := make(map[Status]int)
	for _, res := range r {
		if res.Status.healthy() {
			counts[res.Status]++
		} else {
			counts[Fail]++
		}
		b.WriteString("[" + visible(strings.ToUpper(string(res.Status))) + "] " + visible(res.Name))
		detail := strings.TrimRight(strings.ReplaceAll(res.Detail, "\r\n", "\n"), "\n")
		switch {
		case strings.Contains(detail, "\n"):
			b.WriteString(":")
			for line := range strings.SplitSeq(detail, "\n") {
				b.WriteString("\n    " + visible(line))
			}
		case detail != "":
			b.WriteString(": " + visible(detail))
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "%d passed, %d warned, %d failed, %d skipped", counts[Pass], counts[Warn], counts[Fail], counts[Skip])
	return b.String()
}

// visible returns s with its hidden characters as Go escapes. An invalid byte
// becomes U+FFFD.
func visible(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\t' || !escape.Needed(r) {
			b.WriteRune(r)
		} else {
			b.WriteString(strings.Trim(strconv.QuoteRuneToASCII(r), "'"))
		}
	}
	return b.String()
}
