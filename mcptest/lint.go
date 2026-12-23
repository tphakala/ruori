package mcptest

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/internal/toolname"
)

// Rule names, as they appear in [Finding.Rule]. A rule added with [Check] or
// [CheckSet] uses the name it was given.
const (
	RuleNoTools            = "no-tools"
	RuleAnnotations        = "annotations"
	RuleTitle              = "title"
	RuleDescription        = "description"
	RuleHints              = "hints"
	RuleDestructiveName    = "destructive-name"
	RuleDestructiveWarning = "destructive-warning"
	RuleInputSchema        = "input-schema"
	RuleOpenInput          = "open-input"
	RuleOutputSchema       = "output-schema"
	RuleEnumLeak           = "enum-leak"
	RuleSiblingMention     = "sibling-mention"
	RuleExpectedTools      = "expected-tools"
)

// Finding is one defect in a tool list.
type Finding struct {
	// Tool is the tool's name, or empty for a set-level finding.
	Tool string
	// Rule is one of the Rule constants or the name given to [Check] or [CheckSet].
	Rule    string
	Message string
}

// String returns "tool: rule: message", or "rule: message" without a tool.
func (f Finding) String() string {
	if f.Tool == "" {
		return f.Rule + ": " + f.Message
	}
	return f.Tool + ": " + f.Rule + ": " + f.Message
}

// Lint returns every finding for tools, sorted by tool, then rule, then
// message, so the result does not depend on the order of tools. It does not
// modify tools. See docs/design/mcptest.md for the rules and defaults.
func Lint(tools []*mcp.Tool, opts ...Option) []Finding {
	cfg := newConfig(opts)
	var out []Finding
	if len(tools) == 0 && (!cfg.hasExpect || len(cfg.expect) > 0) {
		out = append(out, Finding{Rule: RuleNoTools, Message: "no tools listed"})
	}
	for _, t := range tools {
		c := &collector{tool: t.Name}
		checkAnnotations(c, t)
		checkTitle(c, t, cfg)
		checkDescription(c, t, cfg)
		checkHints(c, t, cfg)
		checkDestructiveName(c, t, cfg)
		checkDestructiveWarning(c, t, cfg)
		checkSchemas(c, t, cfg)
		if cfg.siblingMention && len(tools) > 1 && !mentionsSibling(t, tools) {
			c.add(RuleSiblingMention, "description names no other listed tool")
		}
		for _, chk := range cfg.checks {
			if err := chk.fn(t); err != nil {
				c.add(chk.rule, "%v", err)
			}
		}
		out = append(out, c.found...)
	}
	if cfg.hasExpect {
		out = append(out, checkExpected(tools, cfg.expect)...)
	}
	for _, chk := range cfg.setChecks {
		if err := chk.fn(tools); err != nil {
			out = append(out, Finding{Rule: chk.rule, Message: err.Error()})
		}
	}
	slices.SortFunc(out, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(a.Tool, b.Tool), cmp.Compare(a.Rule, b.Rule), cmp.Compare(a.Message, b.Message))
	})
	return out
}

// collector gathers the findings for one tool.
type collector struct {
	tool  string
	found []Finding
}

func (c *collector) add(rule, format string, args ...any) {
	c.found = append(c.found, Finding{Tool: c.tool, Rule: rule, Message: fmt.Sprintf(format, args...)})
}

var separators = strings.NewReplacer("_", " ", "-", " ", ".", " ")

// normalize lowercases s, turns "_", "-" and "." into spaces and collapses
// whitespace, so "List VLANs." equals "list_vlans".
func normalize(s string) string {
	return collapseSpace(separators.Replace(strings.ToLower(s)))
}

// collapseSpace replaces each run of whitespace in s with one space and trims
// both ends.
func collapseSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

var nameSeparators = strings.NewReplacer("-", "_", ".", "_")

// nameKey lowercases s and reads "-" and "." as "_", so "Delete.Host" and
// "delete_host" compare equal.
func nameKey(s string) string { return nameSeparators.Replace(strings.ToLower(s)) }

// negationWindow is how many whitespace-separated words before a match can
// negate it.
const negationWindow = 2

// containsWordStart reports whether w occurs in s, which must be lowercase, at
// the start of a word and not negated. A word starts at the start of s or
// after a rune that is not a letter, a digit, a hyphen (see [isHyphen]) or a
// format character (Unicode category Cf), so "destructive" does not match
// "non-destructive" or a soft hyphen before it, while an en or em dash
// separates words. The end stays open, so "permanent" matches "permanently"
// but not "impermanent". A match preceded by a negator is skipped (see
// [negated]). This is a presence check with a short negation window, not a
// reading of the sentence.
func containsWordStart(s, w string) bool {
	for i := 0; ; {
		j := strings.Index(s[i:], w)
		if j < 0 {
			return false
		}
		at := i + j
		prev, _ := utf8.DecodeLastRuneInString(s[:at])
		if (at == 0 || !joinsWord(prev)) && !negated(s[:at]) {
			return true
		}
		i = at + 1
	}
}

// joinsWord reports whether r, directly before a match, makes the match the
// tail of a longer word.
func joinsWord(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || isHyphen(r) || unicode.Is(unicode.Cf, r)
}

// isHyphen reports whether r is a hyphen that joins the words around it:
// U+002D, U+2010 HYPHEN, U+2011 NON-BREAKING HYPHEN, U+FE63 SMALL HYPHEN-MINUS
// or U+FF0D FULLWIDTH HYPHEN-MINUS. En and em dashes are not hyphens.
func isHyphen(r rune) bool {
	switch r {
	case '-', '\u2010', '\u2011', '\ufe63', '\uff0d':
		return true
	}
	return false
}

// negated reports whether one of the last [negationWindow] whitespace-separated
// words of before is a negator. The window stops at a word that ends a
// sentence or clause (a trailing ".", ",", ";", ":", "!" or "?"), which it does
// not include.
func negated(before string) bool {
	words := strings.Fields(before)
	for i := len(words) - 1; i >= 0 && i >= len(words)-negationWindow; i-- {
		if strings.ContainsRune(".,;:!?", rune(words[i][len(words[i])-1])) {
			return false
		}
		if isNegator(strings.TrimFunc(words[i], unicode.IsPunct)) {
			return true
		}
	}
	return false
}

// isNegator reports whether word is "not", "no", "never", "non" or ends in
// "n't" (with an ASCII or a right single quotation mark apostrophe).
func isNegator(word string) bool {
	switch word {
	case "not", "no", "never", "non":
		return true
	}
	return strings.HasSuffix(word, "n't") || strings.HasSuffix(word, "n\u2019t")
}

func annotationTitle(t *mcp.Tool) string {
	if t.Annotations == nil {
		return ""
	}
	return t.Annotations.Title
}

func checkAnnotations(c *collector, t *mcp.Tool) {
	if t.Annotations == nil {
		c.add(RuleAnnotations, "no annotations; clients apply the spec defaults "+
			"(destructiveHint and openWorldHint true), so the tool looks like an open-world destructive write")
	}
}

func checkTitle(c *collector, t *mcp.Tool, cfg *config) {
	var titles []string
	if cfg.title != TitleAnnotations && strings.TrimSpace(t.Title) != "" {
		titles = append(titles, t.Title)
	}
	if at := annotationTitle(t); cfg.title != TitleTool && strings.TrimSpace(at) != "" {
		titles = append(titles, at)
	}
	if len(titles) == 0 {
		c.add(RuleTitle, "no title")
		return
	}
	for _, title := range titles {
		if normalize(title) == normalize(t.Name) {
			c.add(RuleTitle, "title %q only restates the tool name", title)
		}
	}
}

func checkDescription(c *collector, t *mcp.Tool, cfg *config) {
	desc := strings.TrimSpace(t.Description)
	if desc == "" {
		c.add(RuleDescription, "description is empty")
		return
	}
	norm := normalize(desc)
	for _, other := range []string{t.Name, t.Title, annotationTitle(t)} {
		if other != "" && norm == normalize(other) {
			c.add(RuleDescription, "description only restates the tool name or title")
			return
		}
	}
	if n := utf8.RuneCountInString(desc); n < cfg.minDescription {
		c.add(RuleDescription, "description has %d runes, want at least %d", n, cfg.minDescription)
	}
}

func checkHints(c *collector, t *mcp.Tool, cfg *config) {
	a := t.Annotations
	if a == nil {
		return
	}
	if a.OpenWorldHint == nil {
		c.add(RuleHints, "OpenWorldHint is not set")
	}
	if !a.ReadOnlyHint {
		if a.DestructiveHint == nil {
			c.add(RuleHints, "DestructiveHint is not set on a tool that is not read-only")
		}
		return
	}
	switch {
	case a.DestructiveHint != nil && *a.DestructiveHint:
		c.add(RuleHints, "DestructiveHint is true on a read-only tool")
	case cfg.readDestructive == HintUnset && a.DestructiveHint != nil:
		c.add(RuleHints, "DestructiveHint must be unset on a read-only tool")
	case cfg.readDestructive == HintFalse && a.DestructiveHint == nil:
		c.add(RuleHints, "DestructiveHint must be false on a read-only tool, not unset")
	}
}

func checkDestructiveName(c *collector, t *mcp.Tool, cfg *config) {
	a := t.Annotations
	if a == nil || a.DestructiveHint != nil && *a.DestructiveHint {
		return
	}
	name := nameKey(t.Name)
	for _, prefix := range cfg.namePrefixes {
		if strings.HasPrefix(name, prefix) {
			c.add(RuleDestructiveName, "name starts with %q but DestructiveHint is not true", prefix)
			return
		}
	}
}

func checkDestructiveWarning(c *collector, t *mcp.Tool, cfg *config) {
	a := t.Annotations
	if a == nil || a.ReadOnlyHint || a.DestructiveHint == nil || !*a.DestructiveHint {
		return
	}
	desc := collapseSpace(strings.ToLower(t.Description))
	for _, group := range cfg.warnGroups {
		if slices.ContainsFunc(group, func(w string) bool { return containsWordStart(desc, w) }) {
			continue
		}
		quoted := make([]string, len(group))
		for i, w := range group {
			quoted[i] = fmt.Sprintf("%q", w)
		}
		c.add(RuleDestructiveWarning, "description must contain one of %s", strings.Join(quoted, ", "))
	}
}

func checkSchemas(c *collector, t *mcp.Tool, cfg *config) {
	if root := checkSchema(c, RuleInputSchema, "input", t.InputSchema, cfg.inputDepth, true); root != nil {
		checkOpenInput(c, root)
	}
	switch cfg.outputSchema {
	case SchemaForbidden:
		// A schema that cannot be read still exists, so it is not absent.
		if _, present, err := readSchema(t.OutputSchema); present || err != nil {
			c.add(RuleOutputSchema, "tool has an output schema")
		}
	case SchemaRequired:
		checkSchema(c, RuleOutputSchema, "output", t.OutputSchema, cfg.outputDepth, true)
	case SchemaOptional:
		checkSchema(c, RuleOutputSchema, "output", t.OutputSchema, cfg.outputDepth, false)
	}
}

// checkSchema checks one schema: that it exists (when required), that its
// properties are described to the given depth, and that it has no enum= leak. It
// returns the schema's root, or nil when there is none or it cannot be read.
func checkSchema(c *collector, rule, kind string, schema any, depth DescriptionDepth, required bool) map[string]any {
	node, present, err := readSchema(schema)
	switch {
	case err != nil:
		c.add(rule, "cannot read the %s schema: %v", kind, err)
		return nil
	case !present:
		if required {
			c.add(rule, "tool has no %s schema", kind)
		}
		return nil
	}
	for p := range walkProperties(node.value, depth) {
		if !p.covered && !isFalseSchema(p.schema) {
			c.add(rule, "property %q has no description", p.ptr)
		}
	}
	if strings.Contains(node.json, "enum=") {
		c.add(RuleEnumLeak, "the %s schema contains \"enum=\"; a description lists the enum values by hand", kind)
	}
	return node.value
}

// checkOpenInput reports each object value of the input schema at root that does
// not say what happens to a property it does not list. go-sdk then passes the call
// on, and decoding the arguments into a struct drops the property, so a misspelled
// filter or an invented "dry_run" is lost without an error.
func checkOpenInput(c *collector, root map[string]any) {
	for _, ptr := range openObjects(root) {
		where := "the input schema"
		if ptr != "" {
			where = strconv.Quote(ptr)
		}
		c.add(RuleOpenInput, "%s does not say what happens to a property it does not list: "+
			"set additionalProperties to false, or to true if the tool reads other names", where)
	}
}

func mentionsSibling(t *mcp.Tool, tools []*mcp.Tool) bool {
	for _, other := range tools {
		if other.Name != "" && other.Name != t.Name && mentionsWord(t.Description, other.Name) {
			return true
		}
	}
	return false
}

// mentionsWord reports whether s holds name as a whole word: not preceded or
// followed by a name rune, except that a "." after the name is allowed when no
// name rune follows it, so a sentence-ending period counts.
func mentionsWord(s, name string) bool {
	for from := 0; from < len(s); {
		i := strings.Index(s[from:], name)
		if i < 0 {
			return false
		}
		i += from
		before, size := utf8.DecodeLastRuneInString(s[:i])
		if (size == 0 || !toolname.IsRune(before)) && endsWord(s[i+len(name):]) {
			return true
		}
		from = i + 1
	}
	return false
}

func endsWord(rest string) bool {
	r, size := utf8.DecodeRuneInString(rest)
	switch {
	case size == 0:
		return true
	case r != '.':
		return !toolname.IsRune(r)
	}
	next, size := utf8.DecodeRuneInString(rest[1:])
	return size == 0 || !toolname.IsRune(next)
}

func checkExpected(tools []*mcp.Tool, want map[string]*mcp.ToolAnnotations) []Finding {
	var out []Finding
	listed := make(map[string]bool, len(tools))
	for _, t := range tools {
		listed[t.Name] = true
		w, ok := want[t.Name]
		if !ok {
			out = append(out, Finding{Tool: t.Name, Rule: RuleExpectedTools, Message: "tool is not in the expected set"})
			continue
		}
		if w == nil {
			continue
		}
		got := t.Annotations
		if got == nil {
			got = &mcp.ToolAnnotations{}
		}
		for _, diff := range hintDiffs(got, w) {
			out = append(out, Finding{Tool: t.Name, Rule: RuleExpectedTools, Message: diff})
		}
	}
	for name := range want {
		if !listed[name] {
			out = append(out, Finding{Tool: name, Rule: RuleExpectedTools, Message: "expected tool is not listed"})
		}
	}
	return out
}

// hintDiffs describes each hint on which got differs from want.
func hintDiffs(got, want *mcp.ToolAnnotations) []string {
	var diffs []string
	if got.ReadOnlyHint != want.ReadOnlyHint {
		diffs = append(diffs, fmt.Sprintf("ReadOnlyHint is %t, want %t", got.ReadOnlyHint, want.ReadOnlyHint))
	}
	if got.IdempotentHint != want.IdempotentHint {
		diffs = append(diffs, fmt.Sprintf("IdempotentHint is %t, want %t", got.IdempotentHint, want.IdempotentHint))
	}
	if !samePtr(got.DestructiveHint, want.DestructiveHint) {
		diffs = append(diffs, fmt.Sprintf("DestructiveHint is %s, want %s", hintString(got.DestructiveHint), hintString(want.DestructiveHint)))
	}
	if !samePtr(got.OpenWorldHint, want.OpenWorldHint) {
		diffs = append(diffs, fmt.Sprintf("OpenWorldHint is %s, want %s", hintString(got.OpenWorldHint), hintString(want.OpenWorldHint)))
	}
	return diffs
}

func samePtr(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func hintString(p *bool) string {
	if p == nil {
		return "unset"
	}
	return strconv.FormatBool(*p)
}
