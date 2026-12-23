package escape_test

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode"

	"github.com/tphakala/ruori/internal/escape"
)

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

func TestASCII(t *testing.T) {
	t.Parallel()
	const in = "a \\\"b\" \x7f \u0080 \u00e4 \uffff \U00010000 \xff"
	const want = "a \\\"b\" \x7f " + `\u0080 \u00e4 \uffff \ud800\udc00 \ufffd`
	if got := escape.ASCII(in); got != want {
		t.Errorf("ASCII(%q) = %q, want %q", in, got, want)
	}
}

func TestNeeded(t *testing.T) {
	t.Parallel()
	// A rune that only one of the properties has, for each of them, and the ends
	// of a range with their neighbors outside it.
	for r, want := range map[rune]bool{
		'\r': true, 0x0085: true, 0x00AD: true, 0x2028: true, 0x2029: true, 0x3164: true, 0x180B: true,
		0x276B: false, 0x276C: true, 0x2771: true, 0x2772: false, 0x2800: true,
		'<': false, 0x00AB: false,
	} {
		if got := escape.Needed(r); got != want {
			t.Errorf("Needed(%U) = %v, want %v", r, got, want)
		}
	}
}

// The runes that need an escape without one of the properties are the
// angle-bracket lookalikes and U+2800. They are written out here, apart from the
// implementation, so that a rune that is lost or mistyped there fails.
func TestNeededByHand(t *testing.T) {
	t.Parallel()
	const want = "\u02c2\u02c3\u1433\u1438\u2039\u203a\u2329\u232a\u276c\u276d\u276e\u276f\u2770\u2771" +
		"\u27e8\u27e9\u27ea\u27eb\u2800\u29fc\u29fd\u3008\u3009\u300a\u300b\ufe64\ufe65\uff1c\uff1e"
	var got []rune
	for r := range rune(unicode.MaxRune + 1) {
		if escape.Needed(r) && !unicode.In(r, unicode.C, unicode.Z, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) {
			got = append(got, r)
		}
	}
	if string(got) != want {
		t.Errorf("listed by hand: %U, want %U", got, []rune(want))
	}
}

func TestJSONEscapesEveryRuneNeeded(t *testing.T) {
	t.Parallel()
	for r := range rune(unicode.MaxRune + 1) {
		if !escape.Needed(r) || r < ' ' { // json.Marshal has escaped the first 32
			continue
		}
		out := escape.JSON([]byte(`"` + string(r) + `"`))
		var back string
		if err := json.Unmarshal(out, &back); err != nil || back != string(r) || strings.ContainsRune(string(out), r) {
			t.Errorf("JSON writes %U as %q, which decodes to %q, %v", r, out, back, err)
		}
	}
}
