// Package escape makes hidden characters in JSON text visible. It holds the one
// list of them, for every package that shows untrusted JSON.
package escape

import (
	"fmt"
	"slices"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	maxBMP = 0xFFFF
	del    = 0x7f
)

// ranges holds the inclusive rune ranges [JSON] escapes beyond the categories
// unicode.Cc, Cf, Zl and Zp (which cover DEL, the C1 controls including NEL,
// bidi controls, zero-width characters and the tag characters): the variation
// selectors, and a closed list of angle-bracket lookalikes. The guillemets
// U+00AB and U+00BB stay raw because they are ordinary quotation marks.
var ranges = [][2]rune{
	{0x02C2, 0x02C3},
	{0x1433, 0x1433},
	{0x1438, 0x1438},
	{0x2039, 0x203A},
	{0x2329, 0x232A},
	{0x276C, 0x2771},
	{0x27E8, 0x27EB},
	{0x29FC, 0x29FD},
	{0x3008, 0x300B},
	{0xFE00, 0xFE0F},
	{0xFE64, 0xFE65},
	{0xFF1C, 0xFF1C},
	{0xFF1E, 0xFF1E},
	{0xE0100, 0xE01EF},
}

// Needed reports whether [JSON] writes r as a \u escape.
func Needed(r rune) bool {
	if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
		return true
	}
	return slices.ContainsFunc(ranges, func(rg [2]rune) bool { return r >= rg[0] && r <= rg[1] })
}

// JSON rewrites the runes of b for which [Needed] holds as lowercase \uXXXX
// escapes (a surrogate pair above U+FFFF), and every invalid UTF-8 byte as
// \ufffd. b is compact output of json.Marshal, which escapes the ASCII controls
// other than DEL, U+2028 and U+2029 itself and leaves the rest raw, and passes
// on the invalid bytes of a json.RawMessage or MarshalJSON result unchecked.
// The JSON structure is ASCII, so each such rune or byte is inside a string and
// the result is the same JSON value. JSON does not change b and may return it.
func JSON(b []byte) []byte {
	i := 0
	for i < len(b) && b[i] < utf8.RuneSelf && b[i] != del {
		i++
	}
	if i == len(b) {
		return b
	}
	out := make([]byte, 0, len(b))
	out = append(out, b[:i]...)
	for i < len(b) {
		r, size := utf8.DecodeRune(b[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			out = appendEscape(out, utf8.RuneError)
		case Needed(r):
			out = appendEscape(out, r)
		default:
			out = append(out, b[i:i+size]...)
		}
		i += size
	}
	return out
}

// appendEscape appends r as one \uXXXX escape, or two for a rune above U+FFFF.
func appendEscape(dst []byte, r rune) []byte {
	if r <= maxBMP {
		return fmt.Appendf(dst, `\u%04x`, r)
	}
	hi, lo := utf16.EncodeRune(r)
	return fmt.Appendf(dst, `\u%04x\u%04x`, hi, lo)
}
