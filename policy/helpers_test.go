package policy_test

import (
	"fmt"
	"strings"
	"testing"
)

// invalidBase, invalidAccess and invalidHint are values outside the defined
// constants.
const (
	invalidBase   = 9
	invalidAccess = 9
	invalidHint   = 7
)

// mustPanic runs fn and fails the test unless it panics with a message that
// contains want.
func mustPanic(t *testing.T, want string, fn func()) {
	t.Helper()
	defer func() {
		t.Helper()
		got := recover()
		if got == nil {
			t.Errorf("no panic, want one containing %q", want)
			return
		}
		if msg := fmt.Sprint(got); !strings.Contains(msg, want) {
			t.Errorf("panic %q does not contain %q", msg, want)
		}
	}()
	fn()
}
