package jsonstr_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/tphakala/ruori/internal/jsonstr"
)

func TestMap(t *testing.T) {
	t.Parallel()
	redact := func(s string) string { return strings.ReplaceAll(s, `p"w`, "<R>") }
	cases := []struct{ name, in, want string }{
		{"a value and a name", `{"p\"w":"a p\"w b","n":1}`, `{"\u003cR\u003e":"a \u003cR\u003e b","n":1}`},
		{"names that become equal", `{"p\"w":1,"\u0070\"w":2}`, `{"\u003cR\u003e":1,"\u003cR\u003e":2}`},
		{"an unchanged string keeps its bytes", `["\/\u0041\ud800","p\"w","\/"]`, `["\/\u0041\ud800","\u003cR\u003e","\/"]`},
		{"a backslash before the closing quote", `["\\","p\"w\\"]`, `["\\","\u003cR\u003e\\"]`},
		{"a number, a bool and null", `[1,true,null,""]`, `[1,true,null,""]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := []byte(tc.in)
			if got := string(jsonstr.Map(in, redact)); got != tc.want {
				t.Errorf("Map(%s) = %s, want %s", tc.in, got, tc.want)
			}
			if string(in) != tc.in {
				t.Errorf("Map changed its argument to %s", in)
			}
		})
	}
}

func TestMapEscaped(t *testing.T) {
	t.Parallel()
	redact := func(s string) string { return strings.ReplaceAll(s, `p"w`, "<R>") }
	cases := []struct{ name, in, want string }{
		{"no backslash", `p"w and "p"w"`, `p"w and "p"w"`},
		{"a string of JSON", `{"p\"w":["\/","a \u0070\"w"]}`, `{"\u003cR\u003e":["\/","a \u003cR\u003e"]}`},
		{"an odd quote before it", `5" disk: {"a":"p\"w"}`, `5" disk: {"a":"\u003cR\u003e"}`},
		{"the first and the last part", `p\"w" and "p\"w`, `\u003cR\u003e" and "\u003cR\u003e`},
		{"a backslash before the closing quote", `"p\"w\\" "p\"w"`, `"\u003cR\u003e\\" "\u003cR\u003e"`},
		{"line breaks end a part", "\\x\np\\\"w\r\n\\x", "\\x\n\\u003cR\\u003e\r\n\\x"},
		{"a part that is no JSON string", `\x p\"w`, `\x p\"w`},
		{"a backslash at the end", `p\"w" \`, `\u003cR\u003e" \`},
		{"one level", `"\"p\\\"w\""`, `"\"p\\\"w\""`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := jsonstr.MapEscaped(tc.in, redact); got != tc.want {
				t.Errorf("MapEscaped(%s) = %s, want %s", tc.in, got, tc.want)
			}
		})
	}
}

func TestMapPanicsOnTextThatIsNotJSON(t *testing.T) {
	t.Parallel()
	defer func() {
		if recover() == nil {
			t.Error("Map did not panic on a string without an end")
		}
	}()
	jsonstr.Map([]byte(`{"a":"b`), strings.ToUpper)
}

// mark is a change that no string is left out of, and that keeps names apart.
func mark(s string) string { return "\u00e5<" + s }

// quoted is a change of strings that JSON writes with a backslash, and only of
// those. It keeps names apart.
func quoted(s string) string { return strings.ReplaceAll(s, `"`, `""`) }

// changed returns a copy of v with fn applied to every string in it.
func changed(v any, fn func(string) string) any {
	switch v := v.(type) {
	case string:
		return fn(v)
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = changed(v[i], fn)
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for name, value := range v {
			out[fn(name)] = changed(value, fn)
		}
		return out
	}
	return v
}

// FuzzMap compares Map and MapEscaped with a change of the decoded value.
func FuzzMap(f *testing.F) {
	f.Add([]byte(`{"a\\":["\\\"",{"\u0070":"\ud800\/"}],"":-1.5e3}`))
	f.Add([]byte("[\"\xff\", \"\\\\\"]"))
	f.Fuzz(func(t *testing.T, b []byte) {
		var v any
		if json.Unmarshal(b, &v) != nil {
			return
		}
		var got any
		if err := json.Unmarshal(jsonstr.Map(b, mark), &got); err != nil || !reflect.DeepEqual(got, changed(v, mark)) {
			t.Fatalf("Map(%q) decodes to %#v, %v", b, got, err)
		}
		got = nil
		if err := json.Unmarshal([]byte(jsonstr.MapEscaped(string(b), quoted)), &got); err != nil || !reflect.DeepEqual(got, changed(v, quoted)) {
			t.Fatalf("MapEscaped(%q) decodes to %#v, %v", b, got, err)
		}
	})
}
