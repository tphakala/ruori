package escape_test

import (
	"testing"

	"github.com/tphakala/ruori/internal/escape"
)

// TestEveryEscapedRuneIsEscaped in package fence checks the whole list.
func TestJSON(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, in, want string }{
		{"nothing to escape", `{"name":"web-1"}`, `{"name":"web-1"}`},
		{"visible runes stay", "\"h\u00e4mta \u00ab1\u00bb \U0001f600\"", "\"h\u00e4mta \u00ab1\u00bb \U0001f600\""},
		{"an escape that is already there", `"\u003c\\"`, `"\u003c\\"`},
		{"DEL", "\"a\x7fb\"", `"a\u007fb"`},
		{"bidi override and zero width", "{\"\u202eeman\":\"a\u200bb\"}", `{"\u202eeman":"a\u200bb"}`},
		{"angle bracket lookalike", "\"\uff1c\"", `"\uff1c"`},
		{"above the BMP", "\"\U000e0041\"", `"\udb40\udc41"`},
		{"invalid byte", "\"a\xffb\"", `"a\ufffdb"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := []byte(tc.in)
			if got := string(escape.JSON(in)); got != tc.want {
				t.Errorf("JSON(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if string(in) != tc.in {
				t.Errorf("JSON changed its argument to %q", in)
			}
		})
	}
}

func TestNeeded(t *testing.T) {
	t.Parallel()
	// The ends of a range, and their neighbors outside it.
	for r, want := range map[rune]bool{
		0xFDFF: false, 0xFE00: true, 0xFE0F: true, 0xFE10: false,
		'<': false, '\u00ab': false, '\u0085': true, '\u2028': true,
	} {
		if got := escape.Needed(r); got != want {
			t.Errorf("Needed(%U) = %v, want %v", r, got, want)
		}
	}
}
