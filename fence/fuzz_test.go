package fence_test

import (
	"encoding/json"
	"reflect"
	"strings"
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
	f.Add(strings.Repeat("<\U000e0041\"\\", 400))
	// A body over DefaultMaxBytes: an unlimited fence must not be held to it.
	f.Add(strings.Repeat("a", fence.DefaultMaxBytes))
	unlimited := fence.MustNew("svc", "").WithMaxBytes(0)
	const limit = 1024
	limited := fence.MustNew("svc", "").WithMaxBytes(limit)
	f.Fuzz(func(t *testing.T, s string) {
		body := checkFenceLimit(t, unlimited.Text(s), 0)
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

		// A limited fence gives the same body when it fits, and otherwise a
		// marker whose prefix is a prefix of that body.
		limitedBody := checkFenceLimit(t, limited.Text(s), limit)
		if len(body) <= limit {
			if limitedBody != body {
				t.Fatalf("limited body = %q, want %q", limitedBody, body)
			}
			return
		}
		m := decodeTruncated(t, limitedBody)
		if m.TotalBytes != len(body) || !strings.HasPrefix(body, m.Prefix) {
			t.Fatalf("marker %+v does not describe body %q", m, body)
		}
	})
}

// FuzzFitString checks that a string fitted by FitString, or rune by rune with
// FitCount, is never over budget or the body limit, never a truncation marker,
// and is cut only on a unit boundary, with the next unit not fitting.
func FuzzFitString(f *testing.F) {
	for _, tt := range forgeryCases() {
		if s, ok := tt.v.(string); ok {
			f.Add(s, uint16(200))
		}
	}
	f.Add("a\xffb", uint16(0))
	f.Add("\u2028\u2029\r\n<>&", uint16(10))
	f.Add("\xe2\x82", uint16(0))
	f.Add(strings.Repeat("<\U000e0041\"\\", 400), uint16(1500))
	f.Add(strings.Repeat("\U0001f600", 600), uint16(300))
	const limit = 1024
	fences := []struct {
		f     *fence.Fence
		limit int
	}{
		{fence.MustNew("svc", "").WithMaxBytes(0), 0},
		{fence.MustNew("svc", "").WithMaxBytes(limit), limit},
	}
	f.Fuzz(func(t *testing.T, s string, slack uint16) {
		for _, tt := range fences {
			// The marker alone always fits this budget, so FitString has an answer.
			budget := len(tt.f.Text(fence.CutMarker)) + int(slack)%4096
			checkFitString(t, tt.f, tt.limit, budget, s)
			checkFitRunes(t, tt.f, tt.limit, budget, s)
		}
	})
}
