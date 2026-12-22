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
		{
			// The whole list is over the budget, so the search probes shorter
			// prefixes, and each of them fails to marshal.
			"build value that fails to marshal part way", def, fence.DefaultMaxBytes, hosts,
			sizeOf(plainPage, hosts[:5]), func(prefix []string) any {
				if len(prefix) < len(hosts) {
					return json.Number("x")
				}
				return plainPage(prefix)
			}, 0, fence.ErrMarshal,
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
			checkFit(t, tt.f, tt.limit, tt.budget, tt.items, tt.build, text, omitted, tt.omitted)
		})
	}
}

// checkFit asserts the contract of a Fit result. wantOmitted is the expected
// count, or -1 to leave it to the longest-prefix check.
func checkFit(tb testing.TB, f *fence.Fence, limit, budget int, items []string, build func([]string) any, text string, omitted, wantOmitted int) {
	tb.Helper()
	if wantOmitted >= 0 && omitted != wantOmitted {
		tb.Fatalf("omitted = %d, want %d", omitted, wantOmitted)
	}
	k := len(items) - omitted
	if len(text) > budget {
		tb.Fatalf("text is %d bytes, budget %d", len(text), budget)
	}
	if want := mustJSON(f, build(items[:k])); text != want {
		tb.Fatalf("text is not the fenced build of the first %d items:\n got %q\nwant %q", k, text, want)
	}
	body := checkFenceLimit(tb, text, limit)
	if strings.Contains(body, `"truncated"`) {
		tb.Fatalf("body is a truncation marker: %q", body)
	}
	if omitted > 0 && fits(build(items[:k+1]), budget, limit) {
		tb.Fatalf("%d items fit, but only %d were kept", k+1, k)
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
		if seen := c.seen[s]; seen != 0 {
			tb.Fatalf("build saw cutBytes %d for the whole string, FitString returned 0", seen)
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

func TestFitStringMarshalFailurePartWay(t *testing.T) {
	f := fence.MustNew("svc", "")
	build := func(cut string, cutBytes int) any {
		if cutBytes != 0 {
			return json.Number("x")
		}
		return cut
	}
	text, cutBytes, err := fence.FitString(f, overhead()+10, strings.Repeat("a", 100), build)
	if !errors.Is(err, fence.ErrMarshal) || text != "" || cutBytes != 0 {
		t.Fatalf("FitString = %q, %d, %v; want no text and a marshal error", text, cutBytes, err)
	}
}

// TestOverBudgetCarriesNumbers checks the text of ErrOverBudget: the smallest
// framed size and the budget, or the smallest body over the fence's limit. Each
// build is larger for the empty prefix, which the search probes last, than for
// the smallest candidate, so the error cannot just report the last probe.
func TestOverBudgetCarriesNumbers(t *testing.T) {
	const limit = 1024
	limited := fence.MustNew("svc", "").WithMaxBytes(limit)
	def := fence.MustNew("svc", "")
	hosts := hostItems(10)
	bigWhenEmpty := func(prefix []string) any {
		if len(prefix) == 0 {
			return strings.Repeat("a", 50)
		}
		return plainPage(prefix)
	}
	// 1100 body bytes of text for one item, 1101 for two, 1102 for none.
	padded := func(prefix []string) any {
		if len(prefix) == 0 {
			return strings.Repeat("a", 1102)
		}
		return strings.Repeat("a", 1099+len(prefix))
	}
	cutString := func(cut string, _ int) any {
		if cut == fence.CutMarker {
			return cut + strings.Repeat("b", 10)
		}
		return cut
	}
	oneItem := len(mustJSON(unlimited, bigWhenEmpty(hosts[:1])))
	oneBody := len(strings.Split(mustJSON(unlimited, padded(hosts[:1])), "\n")[2])

	_, _, fitErr := fence.Fit(def, overhead(), hosts, bigWhenEmpty)
	// "abcd" is 6 body bytes whole, "a\u2026" is 6, "ab\u2026" is 7 and the marker with its
	// padding is 15.
	_, _, stringErr := fence.FitString(def, overhead()+4, "abcd", cutString)
	_, _, limitErr := fence.Fit(limited, 1<<20, hosts, padded)
	tests := []struct {
		name string
		got  error
		want string
	}{
		{"Fit budget", fitErr, fmt.Sprintf("%v: %d bytes, budget %d", fence.ErrOverBudget, oneItem, overhead())},
		{"FitString budget", stringErr, fmt.Sprintf("%v: %d bytes, budget %d", fence.ErrOverBudget, overhead()+6, overhead()+4)},
		{"body limit", limitErr, fmt.Sprintf("%v: body %d bytes, limit %d", fence.ErrOverBudget, oneBody, limit)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !errors.Is(tt.got, fence.ErrOverBudget) || tt.got.Error() != tt.want {
				t.Fatalf("error = %v, want %q", tt.got, tt.want)
			}
		})
	}
}

// TestFitCount runs every least, and every pattern of counts that fit, for up
// to six items, so it also covers sizes that shrink as the count grows.
func TestFitCount(t *testing.T) {
	f := fence.MustNew("svc", "")
	budget := overhead() + 10
	for n := range 7 {
		for pattern := range 1 << (n + 1) {
			fitsAt := func(k int) bool { return pattern>>k&1 == 1 }
			for least := -1; least <= n+1; least++ {
				t.Run(fmt.Sprintf("least %d of %d, pattern %b", least, n, pattern), func(t *testing.T) {
					checkFitCount(t, f, budget, least, n, fitsAt)
				})
			}
		}
	}
}

// checkFitCount asserts the contract of a FitCount call whose build(k) fits
// budget exactly when fitsAt(k) holds.
func checkFitCount(tb testing.TB, f *fence.Fence, budget, least, n int, fitsAt func(k int) bool) {
	tb.Helper()
	lowest := min(max(least, 0), n)
	calls := 0
	text, k, err := f.FitCount(budget, least, n, func(k int) any {
		calls++
		if k < lowest || k > n {
			tb.Fatalf("build called with %d, want %d to %d", k, lowest, n)
		}
		if fitsAt(k) {
			return k
		}
		return strings.Repeat("a", budget)
	})
	if maxCalls := 1 + bits.Len(uint(n)); calls > maxCalls {
		tb.Fatalf("build called %d times, at most %d allowed", calls, maxCalls)
	}
	if err != nil {
		if !errors.Is(err, fence.ErrOverBudget) || text != "" || k != 0 || fitsAt(lowest) {
			tb.Fatalf("FitCount = %q, %d, %v", text, k, err)
		}
		k = -1
	} else if k < lowest || !fitsAt(k) || text != mustJSON(f, k) {
		tb.Fatalf("FitCount = %q, %d; want the text of a count that fits", text, k)
	}
	if want, exact := largestFit(lowest, n, fitsAt); exact && k != want {
		tb.Fatalf("k = %d, %v; want %d (-1 is none)", k, err, want)
	}
}

// largestFit returns the largest count from lowest to n that fits, or -1. exact
// is false when FitCount does not promise to find it: n does not fit, and a
// count fits after a smaller one that does not.
func largestFit(lowest, n int, fitsAt func(k int) bool) (want int, exact bool) {
	if fitsAt(n) {
		return n, true
	}
	want, exact = -1, true
	for k := lowest; k < n; k++ {
		if fitsAt(k) {
			exact = k == lowest || (exact && want == k-1)
			want = k
		}
	}
	return want, exact
}

func TestFitCountPanicsOnNegativeCount(t *testing.T) {
	defer func() {
		if got, _ := recover().(string); !strings.Contains(got, "FitCount n -1") {
			t.Fatalf("panic = %q, want one that names FitCount and n", got)
		}
	}()
	_, _, _ = fence.MustNew("svc", "").FitCount(1<<20, 0, -1, func(int) any { return nil })
}

// checkFitRunes asserts that FitCount over the runes of s keeps the longest
// prefix of whole runes that fits, with no marker added.
func checkFitRunes(tb testing.TB, f *fence.Fence, limit, budget int, s string) {
	tb.Helper()
	runes := []rune(s)
	text, k, err := f.FitCount(budget, 0, len(runes), func(k int) any { return string(runes[:k]) })
	if err != nil {
		tb.Fatalf("FitCount over the runes of %q, budget %d: %v", s, budget, err)
	}
	if len(text) > budget {
		tb.Fatalf("text is %d bytes, budget %d", len(text), budget)
	}
	decodeBody(tb, checkFenceLimit(tb, text, limit), string(runes[:k]))
	if k < len(runes) && fits(string(runes[:k+1]), budget, limit) {
		tb.Fatalf("%d runes of %q fit, but only %d were kept", k+1, s, k)
	}
}
