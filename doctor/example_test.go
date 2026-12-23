package doctor_test

import (
	"context"
	"errors"
	"fmt"

	"github.com/tphakala/ruori/doctor"
	"github.com/tphakala/ruori/redact"
)

// exampleCtx is context.Background() in a program.
var exampleCtx = context.Background()

// The checks here are fixed. A server uses doctor.DNS, doctor.TCP and doctor.TLS
// for the network and its own client for the credentials.
func ExampleRun() {
	errRejected := errors.New("401 for https://api.example.com/?key=secret")
	ping := func(context.Context) error { return errRejected }

	var version string // written by one probe, read by one that needs it
	report := doctor.Run(exampleCtx,
		doctor.Probe{Name: "settings", Run: func(context.Context) (doctor.Status, string) {
			return doctor.Pass, "host: api.example.com\ntoken: set"
		}},
		doctor.Probe{Name: "version", Run: func(context.Context) (doctor.Status, string) {
			version = "2.1"
			return doctor.Warn, version + ", 2.2 is out"
		}},
		doctor.Probe{Name: "features", Needs: []string{"version"}, Run: func(context.Context) (doctor.Status, string) {
			return doctor.Pass, "all of " + version
		}},
		doctor.Probe{Name: "credentials", Run: func(ctx context.Context) (doctor.Status, string) {
			err := ping(ctx)
			switch {
			case errors.Is(err, errRejected):
				return doctor.Fail, "the server rejected the token" // never the text of err
			case err != nil:
				return doctor.Fail, redact.Reason(err)
			}
			return doctor.Pass, "token accepted"
		}},
		doctor.Probe{Name: "list hosts", Needs: []string{"credentials"}, Run: func(context.Context) (doctor.Status, string) {
			return doctor.Pass, "3 hosts"
		}},
	)
	fmt.Println(report)
	fmt.Println("healthy:", report.OK())
	// Output:
	// [PASS] settings:
	//     host: api.example.com
	//     token: set
	// [WARN] version: 2.1, 2.2 is out
	// [PASS] features: all of 2.1
	// [FAIL] credentials: the server rejected the token
	// [SKIP] list hosts: credentials did not pass
	// 2 passed, 1 warned, 1 failed, 1 skipped
	// healthy: false
}
