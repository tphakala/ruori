package toolname_test

import (
	"strings"
	"testing"

	"github.com/tphakala/ruori/internal/toolname"
)

func TestCheck(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want string // empty for a valid name, else a part of the error
	}{
		{"letters digits and separators", "Get_host-2.v1", ""},
		{"one byte", "a", ""},
		{"128 bytes", strings.Repeat("a", 128), ""},
		{"empty", "", "empty"},
		{"129 bytes", strings.Repeat("a", 129), "128"},
		{"space", "list hosts", `" "`},
		{"newline", "list\nhosts", `"\n"`},
		{"closing tag", "</untrusted-data>", `"<"`},
		{"non-ASCII letter", "h\u00e4mta", "\"\u00e4\""},
		{"slash", "a/b", `"/"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := toolname.Check(tc.in)
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("Check(%q) = %v, want nil", tc.in, err)
			case tc.want != "" && err == nil:
				t.Errorf("Check(%q) = nil, want an error containing %q", tc.in, tc.want)
			case tc.want != "" && !strings.Contains(err.Error(), tc.want):
				t.Errorf("Check(%q) = %q, want it to contain %q", tc.in, err, tc.want)
			}
		})
	}
}

func TestCheckReportsEachInvalidRuneOnce(t *testing.T) {
	t.Parallel()
	err := toolname.Check("a  b  c")
	if err == nil {
		t.Fatal("Check = nil")
	}
	if n := strings.Count(err.Error(), `" "`); n != 1 {
		t.Errorf("error %q names the space %d times, want once", err, n)
	}
}

func TestIsRune(t *testing.T) {
	t.Parallel()
	for _, r := range "azAZ09_-." {
		if !toolname.IsRune(r) {
			t.Errorf("IsRune(%q) = false", r)
		}
	}
	for _, r := range []rune{' ', '\n', '<', '/', '\u00e4', '\u2010', '\u200b', 0, '@', '[', '`', '{', ':', '/'} {
		if toolname.IsRune(r) {
			t.Errorf("IsRune(%q) = true", r)
		}
	}
}
