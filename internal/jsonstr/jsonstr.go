// Package jsonstr rewrites the strings inside JSON text.
package jsonstr

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Map returns b with every string in it, object names included, replaced by fn
// of the decoded string. b is JSON. A string that fn returns unchanged keeps its
// bytes, because decoding and encoding again can change them (an escaped "/" or a
// lone surrogate, for example). The others are written as json.Marshal writes
// them. Two names that become equal both stay.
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
			out = append(append(out, b[done:i]...), encode(t, true)...)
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
// text. It is read in parts, which end at a double quote, at a control character
// such as a line break, and at a backslash that starts no JSON escape. A part that
// holds an escape is decoded, and when fn changes it, it is written again with
// only the escapes JSON needs, so that "<" stays "<". All else keeps its bytes.
// The result of fn is not looked into again, so what is nested in s is not encoded
// again at every level.
func MapEscaped(s string, fn func(string) string) string {
	var out strings.Builder
	done := 0 // out holds the result for s[:done]
	for start := 0; start < len(s); {
		end, escaped := partEnd(s, start)
		var part string
		if escaped && json.Unmarshal([]byte(`"`+s[start:end]+`"`), &part) == nil {
			if t := fn(part); t != part {
				token := encode(t, false)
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

// partEnd returns the offset of what ends the part at s[start:], or len(s), and
// whether the part holds an escape.
func partEnd(s string, start int) (end int, escaped bool) {
	for i := start; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"' || c < ' ':
			return i, escaped
		case c == '\\':
			n := escapeLen(s[i:])
			if n == 0 {
				return i, escaped
			}
			escaped = true
			i += n - 1
		}
	}
	return len(s), escaped
}

// escapeLen returns the length of the JSON escape at the start of s, or 0 when the
// backslash there starts none.
func escapeLen(s string) int {
	const short, long = len(`\n`), len(`\u0000`)
	switch {
	case len(s) >= short && strings.IndexByte(`"\/bfnrt`, s[1]) >= 0:
		return short
	case len(s) >= long && s[1] == 'u' && strings.Trim(s[2:long], "0123456789abcdefABCDEF") == "":
		return long
	}
	return 0
}

// encode returns s as a JSON string. With html, "<", ">" and "&" are escaped too,
// as json.Marshal does. Map has to do that, because its result can be the body of
// a fence. The result of MapEscaped is text, which is encoded once more before it
// is part of one.
func encode(s string, html bool) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(html)
	if err := enc.Encode(s); err != nil {
		// A string has an encoding, and a buffer takes every write.
		panic("jsonstr: cannot encode a string")
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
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
