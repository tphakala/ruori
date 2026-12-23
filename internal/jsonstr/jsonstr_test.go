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

// marked returns v with mark applied to every string in it.
func marked(v any) any {
	switch v := v.(type) {
	case string:
		return mark(v)
	case []any:
		for i := range v {
			v[i] = marked(v[i])
		}
	case map[string]any:
		out := map[string]any{}
		for name, value := range v {
			out[mark(name)] = marked(value)
		}
		return out
	}
	return v
}

// FuzzMap compares Map with a change of the decoded value.
func FuzzMap(f *testing.F) {
	f.Add([]byte(`{"a\\":["\\\"",{"\u0070":"\ud800\/"}],"":-1.5e3}`))
	f.Add([]byte("[\"\xff\", \"\\\\\"]"))
	f.Fuzz(func(t *testing.T, b []byte) {
		var want any
		if json.Unmarshal(b, &want) != nil {
			return
		}
		var got any
		if err := json.Unmarshal(jsonstr.Map(b, mark), &got); err != nil || !reflect.DeepEqual(got, marked(want)) {
			t.Fatalf("Map(%q) decodes to %#v, %v", b, got, err)
		}
	})
}
