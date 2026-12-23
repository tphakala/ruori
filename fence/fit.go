package fence

import (
	"errors"
	"fmt"
	"math"
	"unicode/utf8"
)

// CutMarker is the text [Fence.FitString] appends to a string it shortens. It
// is the ellipsis U+2026.
const CutMarker = "\u2026"

// ErrOverBudget is returned by [Fence.FitCount], [Fence.Fit] and
// [Fence.FitString] when no candidate they tried, the smallest one allowed
// included, fits the budget and the body limit of the fence. Its text holds
// only numbers, never the data. Answer it with [Refuse] and a message the
// handler wrote. When the minimum given to [Fence.FitCount] keeps items, a
// caller can first make them smaller and try again; the smallest candidate of
// [Fence.Fit] and [Fence.FitString] keeps nothing, so smaller items do not make
// it fit. It is an ordinary error: unlike [*MarshalError] and [*RefusalError],
// [Fence.Middleware] fences its text if a handler returns it.
var ErrOverBudget = errors.New("fence: result is over the budget")

// Fit returns the fenced text of the longest prefix of items that fits budget
// bytes, and the number of items left out. build turns a prefix into the value
// to fence, so a server can put a count or a cursor next to the items; the
// value is measured with those, so they cannot push the text over the budget.
//
// The budget is the byte length of the whole returned text: the note, both
// tags, the line breaks and the body after escaping. The body must also be
// within the limit of f (see [Fence.WithMaxBytes]) when it has one, so the text
// is never a truncation marker. The text equals f.JSON(build(items[:len(items)-omitted])),
// is already fenced, and goes into a text block as it is: pass it to
// [Fence.Result] and it is fenced a second time.
//
// Fit calls build for the whole list first, and then searches for the longest
// prefix, at most 1 + bits.Len(len(items)) calls in all, each followed by one
// marshal. build is called several times and must return an equal value for an
// equal prefix. It receives a prefix with no spare capacity, so appending to it
// does not touch items. The prefix is the longest that fits when the fenced size
// of the candidates does not shrink as the prefix grows, except that the whole
// list may be smaller than a cut one; see [Fence.FitCount] for what happens
// otherwise, and for a minimum or several lists.
//
// When the items are the parts of one text, such as the lines of a log, and f has
// a transform, pass the text through [Fence.Transform] before you split it.
//
// It returns [ErrOverBudget] when no prefix it tried, the empty one included,
// fits, and the [*MarshalError] when a value built from a prefix cannot be
// marshaled, with no text. Fit panics on a nil or zero-value Fence.
func (f *Fence) Fit[T any](budget int, items []T, build func(prefix []T) any) (text string, omitted int, err error) {
	text, k, err := f.FitCount(budget, 0, len(items), func(k int) any { return build(items[:k:k]) })
	if err != nil {
		return "", 0, err
	}
	return text, len(items) - k, nil
}

// FitString returns the fenced text of s cut to fit budget bytes, and the
// number of bytes of s it cut. build turns a candidate into the value to fence;
// it is given the candidate and its cutBytes, so a server can put the count in
// a field the model reads as data. A string that fits whole is passed as it is,
// with cutBytes 0. A shorter one is passed as the longest prefix of s that fits,
// followed by [CutMarker], with cutBytes the length of what was left out.
//
// The budget, the body limit, the text and the [ErrOverBudget] and
// [*MarshalError] results are those of [Fence.Fit], and the text is already
// fenced. build is called at most 1 + bits.Len(len(s)) times and must return an
// equal value for an equal candidate. The prefix is the longest that fits under
// the condition given for [Fence.Fit]. To cut without a marker, or to count
// runes, use [Fence.FitCount].
//
// The cut falls on the boundary of a UTF-8 sequence that json.Marshal reads as
// one unit (a valid rune, or one invalid byte), so it never leaves half a rune
// or half an escape. It is not a grapheme boundary: a cut can split a sequence
// joined by a zero width joiner, or a flag. cutBytes counts the bytes of s, not
// of the body.
//
// When f has a transform (see [Fence.WithTransform]), the string that is cut is
// the one [Fence.Transform] returns for s, so a cut cannot leave a part of a
// secret that the transform no longer finds. Everything above then holds for
// that string and not for s: build is given a prefix of it, and cutBytes counts
// its bytes. To go on after the cut, call Transform once, and pass and cut what
// it returned.
//
// FitString panics on a nil or zero-value Fence.
func (f *Fence) FitString(budget int, s string, build func(cut string, cutBytes int) any) (text string, cutBytes int, err error) {
	s = f.Transform(s)
	candidate := func(k int) any {
		if k == len(s) {
			return build(s, 0)
		}
		b := unitFloor(s, k)
		return build(s[:b]+CutMarker, len(s)-b)
	}
	text, k, err := f.FitCount(budget, 0, len(s), candidate)
	if err != nil {
		return "", 0, err
	}
	if k == len(s) {
		return text, 0, nil
	}
	return text, len(s) - unitFloor(s, k), nil
}

// FitCount returns the fenced text of build(k) for the largest count k, from
// least to n, that fits budget bytes, and that k. It is the search under
// [Fence.Fit] and [Fence.FitString], for a value that is not one list or one
// string cut at its end: build decides what a count of k keeps.
//
// The budget, the body limit and the text are those of [Fence.Fit]: the text
// equals f.JSON(build(k)), is never a truncation marker and is already fenced.
// least is the smallest count the caller accepts. A negative least counts as 0
// and a least over n as n, so a minimum of 1 accepts an empty list.
//
// FitCount calls build with n first and then binary-searches the smaller counts,
// at most 1 + bits.Len(n) calls in all, never with a count below the minimum or
// over n. build must return an equal value for an equal k. The k is the largest
// that fits when the fenced size of build(k) does not shrink as k grows;
// build(n) alone may be smaller than the ones before it, so a field can be
// present only when something was cut. A value of several lists needs the count
// of omitted items of each list at every k: a field that goes away once one list
// is whole makes the size shrink there. When the size does shrink, a text
// FitCount returns still fits, but a larger k may fit too, and it can return
// [ErrOverBudget] although a k it did not try fits.
//
// It returns [ErrOverBudget], with no text and a k of 0, when no count it tried
// fits. The minimum is always one of those, so when it keeps items the caller
// can make them smaller and try again. A value that cannot be marshaled gives
// the [*MarshalError]. FitCount panics on a nil or zero-value Fence and on a
// negative n.
//
// A transform (see [Fence.WithTransform]) sees what build returns. When build
// cuts a string, call [Fence.Transform] before FitCount, cut what it returned and
// let n count that, or the cut can leave a part of a secret that the transform no
// longer finds.
func (f *Fence) FitCount(budget, least, n int, build func(k int) any) (text string, k int, err error) {
	f.mustInit()
	if n < 0 {
		panic(fmt.Sprintf("fence: FitCount n %d: want 0 or more", n))
	}
	s := fitSearch{f: f, budget: budget, build: build, smallest: math.MaxInt}
	body, ok, err := s.probe(n)
	if err != nil {
		return "", 0, err
	}
	if ok {
		return f.frame(body), n, nil
	}
	best, bestBody, lo, hi := -1, []byte(nil), max(least, 0), n
	for lo < hi {
		mid := lo + (hi-lo)>>1
		body, ok, err := s.probe(mid)
		switch {
		case err != nil:
			return "", 0, err
		case ok:
			best, bestBody, lo = mid, body, mid+1
		default:
			hi = mid
		}
	}
	if best < 0 {
		return "", 0, s.overBudget()
	}
	return f.frame(bestBody), best, nil
}

// unitFloor returns the largest offset at most i in s that does not fall inside
// a unit. A unit is a valid multi-byte rune, or any other single byte, as
// json.Marshal reads s. i is inside a unit only when a valid multi-byte rune
// starts one to three bytes before it and spans it.
func unitFloor(s string, i int) int {
	for back := 1; back < utf8.UTFMax && back <= i; back++ {
		j := i - back
		if !utf8.RuneStart(s[j]) {
			continue
		}
		if _, size := utf8.DecodeRuneInString(s[j:]); size > 1 && j+size > i {
			return j
		}
		return i
	}
	return i
}

// fitSearch holds what [Fence.FitCount] knows about the probes it has made, for
// the error when none fits.
type fitSearch struct {
	f      *Fence
	budget int
	build  func(k int) any
	// smallest is the smallest framed length over all probes.
	smallest int
	// overLimit is the smallest body, of the probes within the budget, that is
	// over the fence's limit; 0 when there is none.
	overLimit int
}

// probe builds the candidate for k and returns its body when it fits the
// budget and the limit.
func (s *fitSearch) probe(k int) (body []byte, ok bool, err error) {
	body, err = s.f.marshalBody(s.build(k))
	if err != nil {
		return nil, false, err
	}
	size := s.f.frameLen(len(body))
	s.smallest = min(s.smallest, size)
	if size > s.budget {
		return nil, false, nil
	}
	if s.f.maxBytes != 0 && len(body) > s.f.maxBytes {
		if s.overLimit == 0 || len(body) < s.overLimit {
			s.overLimit = len(body)
		}
		return nil, false, nil
	}
	return body, true, nil
}

// overBudget returns the [ErrOverBudget] error for a search that found nothing.
func (s *fitSearch) overBudget() error {
	if s.overLimit != 0 {
		return fmt.Errorf("%w: body %d bytes, limit %d", ErrOverBudget, s.overLimit, s.f.maxBytes)
	}
	return fmt.Errorf("%w: %d bytes, budget %d", ErrOverBudget, s.smallest, s.budget)
}
