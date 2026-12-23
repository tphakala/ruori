// Package jsonstr rewrites the strings inside JSON text.
package jsonstr

import (
	"encoding/json"
	"strings"
)

// Map returns b with every string in it, object names included, replaced by fn
// of the decoded string. b is JSON. A string that fn
// returns unchanged keeps its bytes, because decoding and encoding again can
// change them (an escaped "/" or a lone surrogate, for example). The others are
// written as json.Marshal writes them. Two names that become equal both stay.
//
// Map does not change b, and returns b itself when no string changed. It panics
// when a string in b is not valid JSON.
func Map(b []byte, fn func(string) string) []byte {
	var out []byte
	done := 0 // out holds the result for b[:done]
	for i := 0; i < len(b); i++ {
		if b[i] != '"' {
			continue
		}
		end := stringEnd(b, i)
		var s string
		if err := json.Unmarshal(b[i:end], &s); err != nil {
			panic("jsonstr: not JSON")
		}
		if t := fn(s); t != s {
			out = append(append(out, b[done:i]...), marshal(t)...)
			done = end
		}
		i = end - 1
	}
	if done == 0 {
		return b
	}
	return append(out, b[done:]...)
}

// MapEscaped returns s with fn applied to what JSON escapes in it hide. s is any
// text. Each part of it between two double quotes, line breaks or ends that holds
// a backslash is read as the inside of a JSON string, and when fn changes the
// decoded part, it is written again as json.Marshal writes it. All else keeps its
// bytes, a part that is no such string too. The result of fn is not looked into
// again, so the length grows by a constant factor at most.
func MapEscaped(s string, fn func(string) string) string {
	var out strings.Builder
	done := 0 // out holds the result for s[:done]
	for start := 0; start < len(s); {
		end, escaped := partEnd(s, start)
		var part string
		if escaped && json.Unmarshal([]byte(`"`+s[start:end]+`"`), &part) == nil {
			if t := fn(part); t != part {
				token := marshal(t)
				out.WriteString(s[done:start])
				out.Write(token[1 : len(token)-1])
				done = end
			}
		}
		start = end + 1
	}
	if done == 0 {
		return s
	}
	out.WriteString(s[done:])
	return out.String()
}

// partEnd returns the offset of the quote or control character that ends the part
// at s[start:], or len(s), and whether the part holds a backslash.
func partEnd(s string, start int) (end int, escaped bool) {
	for i := start; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\':
			escaped = true
			i++
		case c == '"' || c < ' ':
			return i, escaped
		}
	}
	return len(s), escaped
}

func marshal(s string) []byte {
	b, err := json.Marshal(s)
	if err != nil {
		// json.Marshal does not fail on a string.
		panic("jsonstr: cannot marshal a string")
	}
	return b
}

// stringEnd returns the offset after the string that starts at b[start], or
// len(b) when it does not end.
func stringEnd(b []byte, start int) int {
	for i := start + 1; i < len(b); i++ {
		switch b[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return len(b)
}
