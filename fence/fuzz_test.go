package fence_test

import (
	"encoding/json"
	"reflect"
	"testing"
	"unicode/utf8"

	"github.com/tphakala/ruori/fence"
)

func FuzzText(f *testing.F) {
	for _, tt := range forgeryCases() {
		if s, ok := tt.v.(string); ok {
			f.Add(s)
		}
	}
	f.Add("a\xffb")
	f.Add("\u2028\u2029\r\n<>&")
	fn := fence.MustNew("svc", "")
	f.Fuzz(func(t *testing.T, s string) {
		body := checkFence(t, fn.Text(s))
		var got string
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatalf("body %q is not a JSON string: %v", body, err)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("body decodes to invalid UTF-8: %q", got)
		}
		if utf8.ValidString(s) && !reflect.DeepEqual(got, s) {
			t.Fatalf("body decodes to %q, want %q", got, s)
		}
	})
}
