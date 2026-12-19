package mcptest

import (
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// DefaultMinDescriptionLength is the shortest description, in runes, that
// passes the description rule unless [MinDescriptionLength] says otherwise.
const DefaultMinDescriptionLength = 40

// TitleRule says where a tool's title may be.
type TitleRule uint8

// Title locations for [TitleIn].
const (
	// TitleEither accepts Tool.Title or Annotations.Title. It is the default.
	TitleEither TitleRule = iota
	// TitleTool requires Tool.Title.
	TitleTool
	// TitleAnnotations requires Annotations.Title.
	TitleAnnotations
)

// HintRule says how a read tool must set DestructiveHint. A read tool with
// DestructiveHint true is always a finding.
type HintRule uint8

// DestructiveHint conventions for [ReadDestructiveHint].
const (
	// HintAny accepts unset or false. It is the default.
	HintAny HintRule = iota
	// HintUnset requires DestructiveHint to be unset.
	HintUnset
	// HintFalse requires DestructiveHint to be explicitly false.
	HintFalse
)

// SchemaRule says whether a tool must have an output schema.
type SchemaRule uint8

// Output schema requirements for [OutputSchema].
const (
	// SchemaOptional accepts a tool with or without an output schema. It is the
	// default.
	SchemaOptional SchemaRule = iota
	// SchemaRequired requires an output schema.
	SchemaRequired
	// SchemaForbidden requires that there is none, for servers whose tools all
	// return fenced text.
	SchemaForbidden
)

// DescriptionDepth says which schema properties need a description. A property
// counts as described when a schema applied in place to the same value describes
// a property of that name; see docs/design/mcptest.md.
type DescriptionDepth uint8

// Description depths for [InputDescriptions] and [OutputDescriptions].
const (
	// DescriptionsOff checks no property.
	DescriptionsOff DescriptionDepth = iota
	// DescriptionsTopLevel checks the properties of the root value: the root's
	// own and those of subschemas that apply to the root value itself through
	// allOf, anyOf, oneOf, then, else, dependentSchemas and dependencies,
	// nested to any depth. It does not follow $ref.
	DescriptionsTopLevel
	// DescriptionsAll checks every property the schema walk reaches; see
	// [SchemaProperties] and docs/design/mcptest.md.
	DescriptionsAll
)

// Option changes how [Lint] and [AssertTools] check a tool list.
type Option func(*config)

type toolCheck struct {
	rule string
	fn   func(*mcp.Tool) error
}

type setCheck struct {
	rule string
	fn   func([]*mcp.Tool) error
}

type config struct {
	minDescription  int
	warnGroups      [][]string
	namePrefixes    []string
	title           TitleRule
	readDestructive HintRule
	outputSchema    SchemaRule
	inputDepth      DescriptionDepth
	outputDepth     DescriptionDepth
	siblingMention  bool
	expect          map[string]*mcp.ToolAnnotations
	hasExpect       bool
	checks          []toolCheck
	setChecks       []setCheck
}

func newConfig(opts []Option) *config {
	c := &config{
		minDescription: DefaultMinDescriptionLength,
		warnGroups:     DefaultDestructiveWarning(),
		namePrefixes:   DefaultDestructiveNamePrefixes(),
		inputDepth:     DescriptionsAll,
		outputDepth:    DescriptionsTopLevel,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// MinDescriptionLength sets the shortest description, in runes after trimming.
// It panics if n is negative.
func MinDescriptionLength(n int) Option {
	if n < 0 {
		panic(fmt.Sprintf("mcptest: MinDescriptionLength(%d): negative length", n))
	}
	return func(c *config) { c.minDescription = n }
}

// DefaultDestructiveWarning returns a new copy of the default warning rule: one
// group, "destructive", "cannot be undone", "irreversible", "permanent".
func DefaultDestructiveWarning() [][]string {
	return [][]string{{"destructive", "cannot be undone", "irreversible", "permanent"}}
}

// DestructiveWarning requires the description of a destructive tool (not
// read-only, DestructiveHint true), lowercased and with whitespace collapsed,
// to contain at least one word from every group, starting a word. A word
// starts at the beginning of the description or after a rune that is not a
// letter, a digit, a hyphen (U+002D, U+2010, U+2011, U+FE63 or U+FF0D) or a
// format character (Unicode category Cf, such as the soft hyphen and the
// zero-width characters), so "non-destructive" does not count as "destructive"
// while "permanently" counts as "permanent". En and em dashes separate words.
// A match does not count when "not", "no", "never", "non" or a word ending in
// "n't" is one of the two whitespace-separated words before it, with
// surrounding punctuation ignored; the window stops at a word that ends a
// sentence or clause (a trailing ".", ",", ";", ":", "!" or "?"). So "This is not
// destructive" does not count, while "not used. Destructive" does. The rule is
// a presence check with that short negation window, not a reading of the
// sentence. With no groups the rule is off. It lowercases, collapses
// whitespace in and copies the groups, and panics on an empty group or an
// empty word.
func DestructiveWarning(groups ...[]string) Option {
	copied := make([][]string, len(groups))
	for i, g := range groups {
		if len(g) == 0 {
			panic(fmt.Sprintf("mcptest: DestructiveWarning: group %d is empty", i))
		}
		copied[i] = make([]string, len(g))
		for j, w := range g {
			copied[i][j] = collapseSpace(strings.ToLower(w))
			if copied[i][j] == "" {
				panic(fmt.Sprintf("mcptest: DestructiveWarning: group %d has an empty word", i))
			}
		}
	}
	return func(c *config) { c.warnGroups = copied }
}

// DefaultDestructiveNamePrefixes returns a new copy of the default name
// prefixes: "delete_", "remove_", "purge_", "drop_", "reset_", "destroy_",
// "erase_", "wipe_", "truncate_" and "revoke_".
func DefaultDestructiveNamePrefixes() []string {
	return []string{
		"delete_", "remove_", "purge_", "drop_", "reset_",
		"destroy_", "erase_", "wipe_", "truncate_", "revoke_",
	}
}

// DestructiveNamePrefixes sets the name prefixes that mark a tool as
// destructive. A tool with annotations whose DestructiveHint is unset or false
// is a finding when its name, lowercased with "-" and "." read as "_", starts
// with one of them; a read-only tool is not exempt. A tool with nil
// annotations is left to the annotations rule. Camel case names ("deleteHost")
// and names with a leading namespace ("ipam_delete_host") do not match the
// defaults; pass the prefixes the server uses. With no prefixes the rule is
// off. It lowercases the prefixes, reads "-" and "." in them as "_" like the
// name, copies them, and panics on an empty one.
func DestructiveNamePrefixes(prefixes ...string) Option {
	copied := make([]string, len(prefixes))
	for i, p := range prefixes {
		if p == "" {
			panic(fmt.Sprintf("mcptest: DestructiveNamePrefixes: prefix %d is empty", i))
		}
		copied[i] = nameKey(p)
	}
	return func(c *config) { c.namePrefixes = copied }
}

// TitleIn sets where a tool's title may be. It panics on an unknown rule.
func TitleIn(r TitleRule) Option {
	if r > TitleAnnotations {
		panic(fmt.Sprintf("mcptest: TitleIn: unknown TitleRule %d", r))
	}
	return func(c *config) { c.title = r }
}

// ReadDestructiveHint sets how a read tool must set DestructiveHint. It panics
// on an unknown rule.
func ReadDestructiveHint(r HintRule) Option {
	if r > HintFalse {
		panic(fmt.Sprintf("mcptest: ReadDestructiveHint: unknown HintRule %d", r))
	}
	return func(c *config) { c.readDestructive = r }
}

// OutputSchema sets whether tools must have an output schema. It panics on an
// unknown rule. The rule sees only the listed schema, not what a handler
// returns at run time, so it cannot detect a handler that returns a non-nil
// output next to fenced text.
func OutputSchema(r SchemaRule) Option {
	if r > SchemaForbidden {
		panic(fmt.Sprintf("mcptest: OutputSchema: unknown SchemaRule %d", r))
	}
	return func(c *config) { c.outputSchema = r }
}

// InputDescriptions sets which input schema properties need a description. The
// default is [DescriptionsAll]. It panics on an unknown depth.
func InputDescriptions(d DescriptionDepth) Option {
	checkDepth("InputDescriptions", d)
	return func(c *config) { c.inputDepth = d }
}

// OutputDescriptions sets which output schema properties need a description.
// The default is [DescriptionsTopLevel]. It panics on an unknown depth.
func OutputDescriptions(d DescriptionDepth) Option {
	checkDepth("OutputDescriptions", d)
	return func(c *config) { c.outputDepth = d }
}

func checkDepth(name string, d DescriptionDepth) {
	if d > DescriptionsAll {
		panic(fmt.Sprintf("mcptest: %s: unknown DescriptionDepth %d", name, d))
	}
}

// RequireSiblingMention requires each description to name another listed tool
// as a whole word. It is skipped when only one tool is listed.
func RequireSiblingMention() Option {
	return func(c *config) { c.siblingMention = true }
}

// ExpectTools requires the listed tools to be exactly the keys of want. A
// non-nil value also fixes the tool's ReadOnlyHint, IdempotentHint,
// DestructiveHint and OpenWorldHint; a nil value checks presence only. The
// annotations are copied. An empty want expects no tools, so an empty list
// then gives no no-tools finding.
func ExpectTools(want map[string]*mcp.ToolAnnotations) Option {
	copied := make(map[string]*mcp.ToolAnnotations, len(want))
	for name, a := range want {
		if a == nil {
			copied[name] = nil
			continue
		}
		cp := *a
		if a.DestructiveHint != nil {
			cp.DestructiveHint = new(*a.DestructiveHint)
		}
		if a.OpenWorldHint != nil {
			cp.OpenWorldHint = new(*a.OpenWorldHint)
		}
		copied[name] = &cp
	}
	return func(c *config) {
		c.expect = copied
		c.hasExpect = true
	}
}

// ExpectNames requires the listed tools to be exactly names, for example the
// names policy.Registrar.Exposed returns. It is [ExpectTools] with a nil value for
// each name, so it checks presence only, and no names expects no tools.
// ExpectNames and ExpectTools replace each other: the last one wins.
func ExpectNames(names ...string) Option {
	want := make(map[string]*mcp.ToolAnnotations, len(names))
	for _, name := range names {
		want[name] = nil
	}
	return ExpectTools(want)
}

// Check adds a per-tool rule. A non-nil error from fn becomes a finding under
// rule for that tool. [SchemaProperties] walks a schema's properties for a rule
// over them. It panics on an empty rule or a nil fn.
func Check(rule string, fn func(*mcp.Tool) error) Option {
	if rule == "" || fn == nil {
		panic("mcptest: Check needs a rule name and a function")
	}
	return func(c *config) { c.checks = append(c.checks, toolCheck{rule, fn}) }
}

// CheckSet adds a set-level rule, such as a minimum tool count. A non-nil error
// from fn becomes a finding under rule with an empty Tool. fn must not modify
// the slice. It panics on an empty rule or a nil fn.
func CheckSet(rule string, fn func([]*mcp.Tool) error) Option {
	if rule == "" || fn == nil {
		panic("mcptest: CheckSet needs a rule name and a function")
	}
	return func(c *config) { c.setChecks = append(c.setChecks, setCheck{rule, fn}) }
}
