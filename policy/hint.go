package policy

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Hint is an annotation hint with a value, for a class made by [Custom] to
// require. [Check] applies it after the predicate of the class's base.
//
// A requirement on DestructiveHint or OpenWorldHint, which are pointers, is met
// only when the tool sets the hint: an unset one meets neither value, although
// the MCP specification gives it a default. IdempotentHint is a plain bool, so
// unset is false. ReadOnlyHint has no Hint, because the base fixes it.
type Hint uint8

// The hints a class can require. The zero Hint is invalid.
const (
	NonDestructive Hint = iota + 1 // DestructiveHint set to false: only additive updates
	Destructive                    // DestructiveHint set to true
	Idempotent                     // IdempotentHint true
	NonIdempotent                  // IdempotentHint false or unset
	OpenWorld                      // OpenWorldHint set to true
	ClosedWorld                    // OpenWorldHint set to false
)

// hintRules holds the text and the test of each hint.
var hintRules = [...]struct {
	text string
	met  func(a *mcp.ToolAnnotations) bool
}{
	NonDestructive: {"DestructiveHint false", func(a *mcp.ToolAnnotations) bool { return isSet(a.DestructiveHint, false) }},
	Destructive:    {"DestructiveHint true", func(a *mcp.ToolAnnotations) bool { return isSet(a.DestructiveHint, true) }},
	Idempotent:     {"IdempotentHint true", func(a *mcp.ToolAnnotations) bool { return a.IdempotentHint }},
	NonIdempotent:  {"IdempotentHint false", func(a *mcp.ToolAnnotations) bool { return !a.IdempotentHint }},
	OpenWorld:      {"OpenWorldHint true", func(a *mcp.ToolAnnotations) bool { return isSet(a.OpenWorldHint, true) }},
	ClosedWorld:    {"OpenWorldHint false", func(a *mcp.ToolAnnotations) bool { return isSet(a.OpenWorldHint, false) }},
}

// isSet reports whether the pointer hint is set to want.
func isSet(hint *bool, want bool) bool { return hint != nil && *hint == want }

func (h Hint) valid() bool { return h >= NonDestructive && h <= ClosedWorld }

// String returns the hint and its value, such as "DestructiveHint false", and
// "hint(N)" for an invalid value.
func (h Hint) String() string {
	if !h.valid() {
		return "hint(" + strconv.Itoa(int(h)) + ")"
	}
	return hintRules[h].text
}

// hintSet is a set of hints, one bit per [Hint], so a class that holds one
// stays comparable.
type hintSet uint8

func (s hintSet) has(h Hint) bool { return s&(1<<h) != 0 }

// all returns the hints in s, in the order of the constants.
func (s hintSet) all() []Hint {
	var hints []Hint
	for h := NonDestructive; h.valid(); h++ {
		if s.has(h) {
			hints = append(hints, h)
		}
	}
	return hints
}

// hintSetOf returns the set of hints for a class on base, or why no class can
// require them: an invalid hint, both values of one hint, or a value the base's
// predicate refuses.
func hintSetOf(base Base, hints []Hint) (hintSet, error) {
	var s hintSet
	for _, h := range hints {
		if !h.valid() {
			return 0, fmt.Errorf("invalid hint %s", h)
		}
		s |= 1 << h
	}
	for _, pair := range [...][2]Hint{{NonDestructive, Destructive}, {Idempotent, NonIdempotent}, {OpenWorld, ClosedWorld}} {
		if s.has(pair[0]) && s.has(pair[1]) {
			return 0, fmt.Errorf("requires both %s and %s", pair[0], pair[1])
		}
	}
	for _, clash := range [...]struct {
		base Base
		hint Hint
	}{{Read, Destructive}, {Delete, NonDestructive}} {
		if base == clash.base && s.has(clash.hint) {
			return 0, fmt.Errorf("base %s does not accept %s", base, clash.hint)
		}
	}
	return s, nil
}

// definition returns the base and the required hints of c, such as "base write
// with DestructiveHint false", for the errors about two classes of one name.
func definition(c Class) string {
	base := "base " + c.Base().Name()
	cc, ok := c.(customClass)
	if !ok || cc.needs == 0 {
		return base
	}
	needs := cc.needs.all()
	texts := make([]string, len(needs))
	for i, h := range needs {
		texts[i] = h.String()
	}
	return base + " with " + strings.Join(texts, ", ")
}
