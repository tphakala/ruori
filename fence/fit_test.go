package fence_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/tphakala/ruori/fence"
)

// hostPage is the value a list tool returns: the hosts that fit and a cursor
// for the rest.
type hostPage struct {
	Hosts      []string `json:"hosts"`
	HasMore    bool     `json:"has_more,omitempty"`
	NextOffset int      `json:"next_offset,omitempty"`
}

// unlimited is a fence with no body limit, whose output is the framed size of a
// value; the fence under test may have a limit.
var unlimited = fence.MustNew("svc", "").WithMaxBytes(0)

// overhead is the framed length of an empty body: note, tags and line breaks.
func overhead() int { return len(unlimited.Text("")) - len(`""`) }

// fits reports whether the fenced text of v is within budget and, when limit is
// not 0, has a body within limit.
func fits(v any, budget, limit int) bool {
	text := mustJSON(unlimited, v)
	body := strings.Split(text, "\n")[2]
	return len(text) <= budget && (limit == 0 || len(body) <= limit)
}

func hostItems(n int) []string {
	items := make([]string, n)
	for i := range items {
		items[i] = fmt.Sprintf("host-%04d", i)
	}
	return items
}

func plainPage(prefix []string) any { return hostPage{Hosts: prefix} }

// cursorPage adds a cursor to a page that was cut, which makes the cut page
// larger than the whole list it was cut from for a short enough tail.
func cursorPage(total int) func(prefix []string) any {
	return func(prefix []string) any {
		if len(prefix) == total {
			return hostPage{Hosts: prefix}
		}
		return hostPage{Hosts: prefix, HasMore: true, NextOffset: len(prefix)}
	}
}

// sizeOf returns the framed length of build(items) on an unlimited fence.
func sizeOf(build func([]string) any, items []string) int {
	return len(mustJSON(unlimited, build(items)))
}

func TestFit(t *testing.T) {
	const limit = 1024
	hosts := hostItems(40)
	tags := make([]string, 30)
	for i := range tags {
		tags[i] = strings.Repeat("\U000e0041", 20)
	}
	limited := fence.MustNew("svc", "").WithMaxBytes(limit)
	def := fence.MustNew("svc", "")

	tests := []struct {
		name   string
		f      *fence.Fence
		limit  int
		items  []string
		budget int
		build  func([]string) any
		// omitted is the expected count; -1 leaves it to the longest-prefix check.
		omitted int
		wantErr error
	}{
		{"whole list fits", def, fence.DefaultMaxBytes, hosts, sizeOf(plainPage, hosts), plainPage, 0, nil},
		{
			// A tag character is 4 bytes raw and 12 escaped: a budget cut for the
			// escaped text fits far fewer items than the raw JSON suggests.
			"escape-heavy items", def, fence.DefaultMaxBytes, tags, sizeOf(plainPage, tags[:5]), plainPage, len(tags) - 5, nil,
		},
		{"only the empty prefix fits", def, fence.DefaultMaxBytes, hosts, sizeOf(plainPage, hosts[:0:0]), plainPage, len(hosts), nil},
		{"below every candidate", def, fence.DefaultMaxBytes, hosts, sizeOf(plainPage, hosts[:0:0]) - 1, plainPage, 0, fence.ErrOverBudget},
		{"negative budget", def, fence.DefaultMaxBytes, hosts, -1, plainPage, 0, fence.ErrOverBudget},
		{"no items and a small budget", def, fence.DefaultMaxBytes, nil, sizeOf(plainPage, nil) - 1, plainPage, 0, fence.ErrOverBudget},
		{"no items that fit", def, fence.DefaultMaxBytes, nil, sizeOf(plainPage, nil), plainPage, 0, nil},
		{"body limit below the budget", limited, limit, hostItems(500), 1 << 20, plainPage, -1, nil},
		{
			"cursor added only when cut", def, fence.DefaultMaxBytes, hosts,
			sizeOf(cursorPage(len(hosts)), hosts) - 1, cursorPage(len(hosts)), -1, nil,
		},
		{"build value that fails to marshal", def, fence.DefaultMaxBytes, hosts, 1 << 20, func([]string) any { return json.Number("x") }, 0, fence.ErrMarshal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text, omitted, err := fence.Fit(tt.f, tt.budget, tt.items, tt.build)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) || text != "" || omitted != 0 {
					t.Fatalf("Fit = %q, %d, %v; want no text and an error matching %v", text, omitted, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Fit error: %v", err)
			}
			if tt.omitted >= 0 && omitted != tt.omitted {
				t.Fatalf("omitted = %d, want %d", omitted, tt.omitted)
			}
			k := len(tt.items) - omitted
			if len(text) > tt.budget {
				t.Fatalf("text is %d bytes, budget %d", len(text), tt.budget)
			}
			if want := mustJSON(tt.f, tt.build(tt.items[:k])); text != want {
				t.Fatalf("text is not the fenced build of the first %d items:\n got %q\nwant %q", k, text, want)
			}
			body := checkFenceLimit(t, text, tt.limit)
			if strings.Contains(body, `"truncated"`) {
				t.Fatalf("body is a truncation marker: %q", body)
			}
			if omitted > 0 && fits(tt.build(tt.items[:k+1]), tt.budget, tt.limit) {
				t.Fatalf("%d items fit, but only %d were kept", k+1, k)
			}
		})
	}
}

func TestFitWholeListIsOneBuild(t *testing.T) {
	f := fence.MustNew("svc", "")
	items := hostItems(40)
	calls := 0
	build := func(prefix []string) any { calls++; return plainPage(prefix) }
	if _, omitted, err := fence.Fit(f, sizeOf(plainPage, items), items, build); err != nil || omitted != 0 {
		t.Fatalf("Fit = %d, %v", omitted, err)
	}
	if calls != 1 {
		t.Fatalf("build called %d times for a list that fits whole, want 1", calls)
	}
}

func TestFitKeepsCallerItems(t *testing.T) {
	f := fence.MustNew("svc", "")
	items := []string{"a", "b", "c", "d", "e"}
	want := slices.Clone(items)
	// The builder appends to its prefix, which would overwrite items[k] unless
	// the prefix has no spare capacity.
	build := func(prefix []string) any { return append(prefix, "X") }
	budget := sizeOf(func(p []string) any { return append(p, "X") }, items[:2:2])
	if _, omitted, err := fence.Fit(f, budget, items, build); err != nil || omitted != 3 {
		t.Fatalf("Fit = %d, %v, want 3 omitted", omitted, err)
	}
	if strings.Join(items, "") != strings.Join(want, "") {
		t.Fatalf("items changed to %v", items)
	}
}

func TestFitBuildCalls(t *testing.T) {
	f := fence.MustNew("svc", "")
	items := hostItems(1000)
	calls := 0
	build := func(prefix []string) any { calls++; return plainPage(prefix) }
	budget := sizeOf(plainPage, items[:500])
	_, omitted, err := fence.Fit(f, budget, items, build)
	if err != nil || omitted != 500 {
		t.Fatalf("Fit = %d, %v, want 500 omitted", omitted, err)
	}
	if maxCalls := 1 + bits.Len(uint(len(items))); calls > maxCalls {
		t.Fatalf("build called %d times, at most %d allowed", calls, maxCalls)
	}
}

// roundTrip returns what json.Marshal and json.Unmarshal make of s: invalid
// UTF-8 bytes become U+FFFD one by one.
func roundTrip(tb testing.TB, s string) string {
	tb.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		tb.Fatalf("Marshal: %v", err)
	}
	var out string
	if err := json.Unmarshal(b, &out); err != nil {
		tb.Fatalf("Unmarshal: %v", err)
	}
	return out
}

// unitStarts returns the offsets in s at which json.Marshal starts a unit: a
// valid rune, or one invalid byte. len(s) is the last offset.
func unitStarts(s string) []int {
	var starts []int
	for i := 0; i < len(s); {
		starts = append(starts, i)
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}
	return append(starts, len(s))
}

// fitStringCheck is what the build function of a FitString call saw, keyed by
// the candidate it was given.
type fitStringCheck struct {
	seen map[string]int
}

func (c *fitStringCheck) build(cut string, cutBytes int) any {
	c.seen[cut] = cutBytes
	return cut
}

// checkFitString asserts the contract of a FitString result for s.
func checkFitString(tb testing.TB, f *fence.Fence, limit, budget int, s string) {
	tb.Helper()
	c := &fitStringCheck{seen: map[string]int{}}
	text, cutBytes, err := fence.FitString(f, budget, s, c.build)
	if err != nil {
		tb.Fatalf("FitString(%q, budget %d) error: %v", s, budget, err)
	}
	if len(text) > budget {
		tb.Fatalf("text is %d bytes, budget %d", len(text), budget)
	}
	body := checkFenceLimit(tb, text, limit)
	var got string
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		tb.Fatalf("body %q is not a JSON string: %v", body, err)
	}
	if cutBytes == 0 {
		if got != roundTrip(tb, s) {
			tb.Fatalf("body decodes to %q, want the whole string %q", got, s)
		}
		return
	}
	b := len(s) - cutBytes
	starts := unitStarts(s)
	if cutBytes < 0 || b < 0 || !slices.Contains(starts, b) {
		tb.Fatalf("cutBytes %d leaves %d bytes of %q, not a unit boundary", cutBytes, b, s)
	}
	if want := roundTrip(tb, s[:b]) + fence.CutMarker; got != want {
		tb.Fatalf("body decodes to %q, want %q", got, want)
	}
	if seen, ok := c.seen[s[:b]+fence.CutMarker]; !ok || seen != cutBytes {
		tb.Fatalf("build saw cutBytes %d for the kept candidate, FitString returned %d", seen, cutBytes)
	}
	next := nextUnitStart(starts, b)
	candidate := s
	if next < len(s) {
		candidate = s[:next] + fence.CutMarker
	}
	if fits(candidate, budget, limit) {
		tb.Fatalf("the next unit of %q (cut at %d) fits, but the cut was at %d", s, next, b)
	}
}

// nextUnitStart returns the first of starts after i, or the last one (the
// length of the string) when none is.
func nextUnitStart(starts []int, i int) int {
	n, _ := slices.BinarySearch(starts, i+1)
	return starts[min(n, len(starts)-1)]
}

func TestFitString(t *testing.T) {
	const limit = 1024
	def := fence.MustNew("svc", "")
	limited := fence.MustNew("svc", "").WithMaxBytes(limit)
	// budgetFor returns the framed length of a body of n bytes.
	budgetFor := func(n int) int { return overhead() + n }
	tests := []struct {
		name   string
		f      *fence.Fence
		limit  int
		s      string
		budget int
	}{
		{"ASCII", def, fence.DefaultMaxBytes, strings.Repeat("a", 3000), budgetFor(1002)},
		{"less-than signs, six bytes each", def, fence.DefaultMaxBytes, strings.Repeat("<", 500), budgetFor(2 + 3 + 6*100 + 5)},
		{"tag characters, twelve bytes each", def, fence.DefaultMaxBytes, strings.Repeat("\U000e0041", 500), budgetFor(2 + 3 + 12*40 + 11)},
		{"emoji, four bytes each, never split", def, fence.DefaultMaxBytes, strings.Repeat("\U0001f600", 500), budgetFor(2 + 3 + 4*50 + 3)},
		{"invalid bytes and runes", def, fence.DefaultMaxBytes, strings.Repeat("a\xffb\xe2\x82", 200), budgetFor(300)},
		{"fits whole", def, fence.DefaultMaxBytes, "short", budgetFor(2 + len("short"))},
		{"fits whole, empty", def, fence.DefaultMaxBytes, "", budgetFor(2)},
		{"whole string fits but the marker alone would not", def, fence.DefaultMaxBytes, "a", budgetFor(3)},
		{"body limit below the budget", limited, limit, strings.Repeat("a", 5000), 1 << 20},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkFitString(t, tt.f, tt.limit, tt.budget, tt.s)
		})
	}
}

func TestFitStringWholeStringIsUncut(t *testing.T) {
	f := fence.MustNew("svc", "")
	text, cutBytes, err := fence.FitString(f, 1<<20, "short", func(cut string, _ int) any { return cut })
	if err != nil || cutBytes != 0 || text != f.Text("short") {
		t.Fatalf("FitString = %q, %d, %v; want the whole string, uncut", text, cutBytes, err)
	}
}

func TestFitStringOverBudget(t *testing.T) {
	f := fence.MustNew("svc", "")
	secret := strings.Repeat("s3cret-", 100)
	tests := []struct {
		name   string
		s      string
		budget int
	}{
		{"below the marker alone", "abc", overhead() + 2 + 3 - 1},
		{"empty string", "", overhead() + 2 - 1},
		{"negative budget", secret, -1},
		{"long string", secret, overhead()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text, cutBytes, err := fence.FitString(f, tt.budget, tt.s, func(cut string, _ int) any { return cut })
			if !errors.Is(err, fence.ErrOverBudget) || text != "" || cutBytes != 0 {
				t.Fatalf("FitString = %q, %d, %v; want no text and ErrOverBudget", text, cutBytes, err)
			}
			if strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "abc") {
				t.Fatalf("error %q holds the string", err)
			}
		})
	}
}

func TestFitStringBuildCalls(t *testing.T) {
	f := fence.MustNew("svc", "")
	s := strings.Repeat("a", 5000)
	calls := 0
	build := func(cut string, _ int) any { calls++; return cut }
	if _, _, err := fence.FitString(f, overhead()+2000, s, build); err != nil {
		t.Fatalf("FitString error: %v", err)
	}
	if maxCalls := 1 + bits.Len(uint(len(s))); calls > maxCalls {
		t.Fatalf("build called %d times, at most %d allowed", calls, maxCalls)
	}
}
