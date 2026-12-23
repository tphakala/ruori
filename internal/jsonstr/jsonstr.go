// Package jsonstr rewrites the strings inside JSON text.
package jsonstr

import (
	"encoding/json"
)

// Map returns b with every string in it, object names included, replaced by fn
// of the decoded string. b is JSON as json.Marshal writes it. A string that fn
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
			token, err := json.Marshal(t)
			if err != nil {
				// json.Marshal does not fail on a string.
				panic("jsonstr: cannot marshal a string")
			}
			out = append(append(out, b[done:i]...), token...)
			done = end
		}
		i = end - 1
	}
	if done == 0 {
		return b
	}
	return append(out, b[done:]...)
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
