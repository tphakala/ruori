package mcptest_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/mcptest"
)

func str(description string) map[string]any {
	m := map[string]any{"type": "string"}
	if description != "" {
		m["description"] = description
	}
	return m
}

// obj returns an object schema that takes no other properties.
func obj(props map[string]any) map[string]any {
	return map[string]any{"type": "object", "properties": props, "additionalProperties": false}
}

// described returns a property schema with a description around m.
func described(m map[string]any) map[string]any {
	m["description"] = "A documented property of the record."
	return m
}

// clean is a well-formed read, write and delete tool built from literals.
type clean struct{ read, write, del *mcp.Tool }

func newClean() *clean {
	return &clean{
		read: &mcp.Tool{
			Name:        "list_vlans",
			Description: "Lists every VLAN in the selected space with its domain, ID and name.",
			Annotations: &mcp.ToolAnnotations{Title: "List all VLANs", ReadOnlyHint: true, OpenWorldHint: new(true)},
			InputSchema: obj(map[string]any{"space": str("Space to list VLANs from.")}),
		},
		write: &mcp.Tool{
			Name:        "create_vlan",
			Description: "Creates a VLAN in the given domain and returns the new VLAN with its ID.",
			Annotations: &mcp.ToolAnnotations{
				Title: "Create a VLAN", DestructiveHint: new(false), OpenWorldHint: new(true),
			},
			InputSchema: obj(map[string]any{"domain": str("Domain that owns the VLAN.")}),
		},
		del: &mcp.Tool{
			Name:        "delete_vlan",
			Description: "Deletes a VLAN by ID. This is destructive and cannot be undone.",
			Annotations: &mcp.ToolAnnotations{
				Title: "Delete a VLAN", DestructiveHint: new(true), IdempotentHint: true, OpenWorldHint: new(true),
			},
			InputSchema: obj(map[string]any{"id": str("ID of the VLAN to delete.")}),
		},
	}
}

func (c *clean) list() []*mcp.Tool { return []*mcp.Tool{c.read, c.write, c.del} }

// mutated returns a tool list builder that applies fn to a fresh clean set.
func mutated(fn func(c *clean)) func() []*mcp.Tool {
	return func() []*mcp.Tool {
		c := newClean()
		fn(c)
		return c.list()
	}
}

// siblings returns n well-formed read tools; descriptions[i] is the
// description of the tool named names[i].
func siblings(names, descriptions []string) []*mcp.Tool {
	tools := make([]*mcp.Tool, len(names))
	for i, name := range names {
		tools[i] = &mcp.Tool{
			Name:        name,
			Description: descriptions[i],
			Annotations: &mcp.ToolAnnotations{Title: "Tool " + name, ReadOnlyHint: true, OpenWorldHint: new(true)},
			InputSchema: obj(map[string]any{}),
		}
	}
	return tools
}

// keys returns tool/rule for each finding, in order.
func keys(findings []mcptest.Finding) []string {
	out := make([]string, len(findings))
	for i, f := range findings {
		out[i] = f.Tool + "/" + f.Rule
	}
	return out
}

func assertKeys(tb testing.TB, findings []mcptest.Finding, want []string) {
	tb.Helper()
	if got := keys(findings); !slices.Equal(got, want) {
		tb.Fatalf("findings = %q, want %q\nfull: %v", got, want, findings)
	}
}

func TestLintCleanToolHasNoFindings(t *testing.T) {
	if got := mcptest.Lint(newClean().list()); len(got) != 0 {
		t.Fatalf("clean set has findings: %v", got)
	}
}

func TestLintRules(t *testing.T) {
	tests := []struct {
		name    string
		tools   func() []*mcp.Tool
		want    []string
		wantMsg string // substring of the first finding's message, when set
	}{
		{"empty list", func() []*mcp.Tool { return nil }, []string{"/" + mcptest.RuleNoTools}, ""},
		{
			"nil annotations",
			mutated(func(c *clean) { c.read.Annotations = nil }),
			[]string{"list_vlans/annotations", "list_vlans/title"},
			"spec defaults",
		},
		{
			"empty title",
			mutated(func(c *clean) { c.read.Annotations.Title = "" }),
			[]string{"list_vlans/title"},
			"",
		},
		{
			"title equal to the spaced name",
			mutated(func(c *clean) { c.read.Annotations.Title = "List  Vlans" }),
			[]string{"list_vlans/title"},
			"",
		},
		{
			"description equal to the name with a period",
			mutated(func(c *clean) { c.read.Description = "List_VLANs." }),
			[]string{"list_vlans/description"},
			"restates",
		},
		{
			"description equal to the title",
			mutated(func(c *clean) { c.read.Description = "List all VLANs." }),
			[]string{"list_vlans/description"},
			"restates",
		},
		{
			"empty description",
			mutated(func(c *clean) { c.read.Description = "  " }),
			[]string{"list_vlans/description"},
			"empty",
		},
		{
			"description of 39 runes",
			mutated(func(c *clean) { c.read.Description = strings.Repeat("é", 39) }),
			[]string{"list_vlans/description"},
			"39",
		},
		{
			"description of 40 runes",
			mutated(func(c *clean) { c.read.Description = strings.Repeat("é", 40) }),
			nil, "",
		},
		{
			"nil open world hint",
			mutated(func(c *clean) { c.read.Annotations.OpenWorldHint = nil }),
			[]string{"list_vlans/hints"},
			"OpenWorldHint",
		},
		{
			"write tool with nil destructive hint",
			mutated(func(c *clean) { c.write.Annotations.DestructiveHint = nil }),
			[]string{"create_vlan/hints"},
			"DestructiveHint",
		},
		{
			"read tool with destructive hint true",
			mutated(func(c *clean) { c.read.Annotations.DestructiveHint = new(true) }),
			[]string{"list_vlans/hints"},
			"DestructiveHint",
		},
		{
			"destructive tool without a warning word",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID and returns nothing." }),
			[]string{"delete_vlan/destructive-warning"},
			"destructive",
		},
		{
			"destructive name with DestructiveHint false",
			mutated(func(c *clean) { c.write.Name = "purge_records" }),
			[]string{"purge_records/destructive-name"},
			"purge_",
		},
		{
			"destructive name with DestructiveHint unset",
			mutated(func(c *clean) { c.write.Name, c.write.Annotations.DestructiveHint = "purge_records", nil }),
			[]string{"purge_records/destructive-name", "purge_records/hints"},
			"",
		},
		{
			"destructive name on a read-only tool",
			mutated(func(c *clean) { c.read.Name = "delete_cache" }),
			[]string{"delete_cache/destructive-name"},
			"",
		},
		{
			"namespaced name does not match the default prefixes",
			mutated(func(c *clean) { c.write.Name, c.read.Name = "ipam_delete_host", "bulk_purge_x" }),
			nil, "",
		},
		{
			"destructive name with a hyphen separator",
			mutated(func(c *clean) { c.write.Name = "remove-host" }),
			[]string{"remove-host/destructive-name"},
			"",
		},
		{
			"destructive name with a dot separator and capitals",
			mutated(func(c *clean) { c.write.Name = "Delete.Host" }),
			[]string{"Delete.Host/destructive-name"},
			"",
		},
		{
			"name that only contains a destructive word",
			mutated(func(c *clean) { c.read.Name = "list_deleted_hosts" }),
			nil, "",
		},
		{
			"destructive name with nil annotations only reports the annotations",
			mutated(func(c *clean) { c.write.Name, c.write.Title, c.write.Annotations = "delete_x", "Remove an item", nil }),
			[]string{"delete_x/annotations"},
			"",
		},
		{
			"undocumented top-level input property",
			mutated(func(c *clean) { c.read.InputSchema = obj(map[string]any{"space": str("")}) }),
			[]string{"list_vlans/input-schema"},
			"\"/properties/space\"",
		},
		{
			"input property given as the true schema has no description",
			mutated(func(c *clean) { c.read.InputSchema = obj(map[string]any{"flag": true}) }),
			[]string{"list_vlans/input-schema"},
			"\"/properties/flag\"",
		},
		{
			"input schema that cannot be marshaled",
			mutated(func(c *clean) {
				c.read.InputSchema = map[string]any{"type": "object", "properties": map[string]any{"x": make(chan int)}}
			}),
			[]string{"list_vlans/input-schema"},
			"cannot read the input schema",
		},
		{
			"input schema that is JSON null counts as missing",
			mutated(func(c *clean) { c.read.InputSchema = json.RawMessage("null") }),
			[]string{"list_vlans/input-schema"},
			"no input schema",
		},
		{
			"undocumented nested input property",
			mutated(func(c *clean) {
				c.read.InputSchema = obj(map[string]any{"filter": described(obj(map[string]any{"name": str("")}))})
			}),
			[]string{"list_vlans/input-schema"},
			"\"/properties/filter/properties/name\"",
		},
		{
			"undocumented property under items",
			mutated(func(c *clean) {
				c.read.InputSchema = obj(map[string]any{
					"filter": described(map[string]any{"type": "array", "items": obj(map[string]any{"name": str("")})}),
				})
			}),
			[]string{"list_vlans/input-schema"},
			"\"/properties/filter/items/properties/name\"",
		},
		{
			"undocumented property under an items array",
			mutated(func(c *clean) {
				c.read.InputSchema = obj(map[string]any{
					"filter": described(map[string]any{"type": "array", "items": []any{obj(map[string]any{"name": str("")})}}),
				})
			}),
			[]string{"list_vlans/input-schema"},
			"\"/properties/filter/items/0/properties/name\"",
		},
		{
			"undocumented property under prefixItems",
			mutated(func(c *clean) {
				c.read.InputSchema = obj(map[string]any{
					"pair": described(map[string]any{
						"type":        "array",
						"prefixItems": []any{obj(map[string]any{"name": str("")})},
					}),
				})
			}),
			[]string{"list_vlans/input-schema"},
			"\"/properties/pair/prefixItems/0/properties/name\"",
		},
		{
			"undocumented property under additionalProperties",
			mutated(func(c *clean) {
				c.read.InputSchema = obj(map[string]any{
					"labels": described(map[string]any{
						"type":                 "object",
						"additionalProperties": obj(map[string]any{"label": str("")}),
					}),
				})
			}),
			[]string{"list_vlans/input-schema"},
			"\"/properties/labels/additionalProperties/properties/label\"",
		},
		{
			"root-level items schema",
			mutated(func(c *clean) {
				c.read.InputSchema = map[string]any{
					"type": "array", "items": obj(map[string]any{"name": str("")}), "additionalProperties": false,
				}
			}),
			[]string{"list_vlans/input-schema"},
			"\"/items/properties/name\"",
		},
		{
			"root-level additionalProperties schema",
			mutated(func(c *clean) {
				c.read.InputSchema = map[string]any{
					"type":                 "object",
					"additionalProperties": obj(map[string]any{"label": str("")}),
				}
			}),
			[]string{"list_vlans/input-schema"},
			"\"/additionalProperties/properties/label\"",
		},
		{
			"undocumented top-level output property",
			mutated(func(c *clean) { c.read.OutputSchema = obj(map[string]any{"count": str("")}) }),
			[]string{"list_vlans/output-schema"},
			"\"/properties/count\"",
		},
		{
			"undocumented nested output property at the default depth",
			mutated(func(c *clean) {
				c.read.OutputSchema = obj(map[string]any{"item": described(obj(map[string]any{"x": str("")}))})
			}),
			nil, "",
		},
		{
			"a property given as the false schema needs no description",
			mutated(func(c *clean) {
				c.read.InputSchema = obj(map[string]any{"space": str("Space to list VLANs from."), "legacy": false})
			}),
			nil, "",
		},
		{
			"a branch that only constrains a described property needs no description",
			mutated(func(c *clean) {
				c.read.InputSchema = map[string]any{
					"type":       "object",
					"properties": map[string]any{"count": str("Item count.")},
					"then":       map[string]any{"properties": map[string]any{"count": map[string]any{"minimum": 2}}},
					"allOf": []any{
						obj(map[string]any{"z": str("Zone to list.")}),
						obj(map[string]any{"z": map[string]any{"minimum": 1}}),
					},
				}
			}),
			nil, "",
		},
		{
			"a property that only a branch declares needs its own description",
			mutated(func(c *clean) {
				c.read.InputSchema = map[string]any{
					"type":       "object",
					"properties": map[string]any{"count": str("Item count.")},
					"oneOf":      []any{obj(map[string]any{"extra": str("")})},
				}
			}),
			[]string{"list_vlans/input-schema"},
			"\"/oneOf/0/properties/extra\"",
		},
		{
			"a described name does not cover a nested property of the same name",
			mutated(func(c *clean) {
				c.read.InputSchema = obj(map[string]any{
					"name":   str("Name of the VLAN."),
					"filter": described(obj(map[string]any{"name": str("")})),
				})
			}),
			[]string{"list_vlans/input-schema"},
			"\"/properties/filter/properties/name\"",
		},
		{
			"a property that only references a definition needs its own description",
			mutated(func(c *clean) {
				c.read.InputSchema = map[string]any{
					"type":                 "object",
					"properties":           map[string]any{"home": map[string]any{"$ref": "#/$defs/Address"}},
					"additionalProperties": false,
					"$defs": map[string]any{"Address": described(obj(map[string]any{
						"street": str("Street name."),
					}))},
				}
			}),
			[]string{"list_vlans/input-schema"},
			"\"/properties/home\"",
		},
		{
			"undocumented property under a root union in the output schema at the default depth",
			mutated(func(c *clean) {
				c.read.OutputSchema = map[string]any{"anyOf": []any{obj(map[string]any{"count": str("")})}}
			}),
			[]string{"list_vlans/output-schema"},
			"\"/anyOf/0/properties/count\"",
		},
		{
			"enum= in an input property description",
			mutated(func(c *clean) {
				c.read.InputSchema = obj(map[string]any{"space": str("Kind of space, enum=a,b")})
			}),
			[]string{"list_vlans/enum-leak"},
			"input",
		},
		{
			"enum= in an output schema",
			mutated(func(c *clean) {
				c.read.OutputSchema = obj(map[string]any{"kind": str("Kind of record, enum=a,b")})
			}),
			[]string{"list_vlans/enum-leak"},
			"output",
		},
		{
			"input schema that is not an object",
			mutated(func(c *clean) { c.read.InputSchema = true }),
			[]string{"list_vlans/input-schema"},
			"cannot read the input schema",
		},
		{
			"missing input schema",
			mutated(func(c *clean) { c.read.InputSchema = nil }),
			[]string{"list_vlans/input-schema"},
			"no input schema",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mcptest.Lint(tt.tools())
			assertKeys(t, got, tt.want)
			if tt.wantMsg != "" && !strings.Contains(got[0].Message, tt.wantMsg) {
				t.Fatalf("message %q does not contain %q", got[0].Message, tt.wantMsg)
			}
		})
	}
}

// openInputs returns the places the open-input findings of a tool with this input
// schema name. Its output schema is open, which is no finding.
func openInputs(schema any) []string {
	tool := newClean().read
	tool.InputSchema = schema
	tool.OutputSchema = json.RawMessage(`{"type":"object","properties":{}}`)
	var places []string
	for _, f := range mcptest.Lint([]*mcp.Tool{tool}, mcptest.InputDescriptions(mcptest.DescriptionsOff)) {
		if place, _, ok := strings.Cut(f.Message, " does not say"); ok && f.Rule == mcptest.RuleOpenInput {
			places = append(places, place)
		}
	}
	return places
}

func TestLintOpenInput(t *testing.T) {
	const root = "the input schema"
	tests := []struct {
		name, schema string
		want         []string
	}{
		{"no properties", `{"type":"object"}`, []string{root}},
		{"properties", `{"properties":{"a":{}}}`, []string{root}},
		{"null, which is no schema", `{"additionalProperties":null}`, []string{root}},
		{"false", `{"properties":{"a":{}},"additionalProperties":false}`, nil},
		{"true", `{"properties":{"a":{}},"additionalProperties":true}`, nil},
		{"unevaluatedProperties", `{"allOf":[{"properties":{"a":{}}}],"unevaluatedProperties":false}`, nil},
		{"a branch that says it", `{"properties":{"a":{}},"allOf":[{"additionalProperties":false}]}`, nil},
		{"a reference", `{"$ref":"#/$defs/a/b","properties":{"c":{}}}`, nil},
		{
			"the older and the dynamic references",
			`{"properties":{"a":{"$recursiveRef":"#","properties":{}},"b":{"$dynamicRef":"#x","properties":{}}},"additionalProperties":false}`,
			nil,
		},
		{
			"values below the root", `{
				"properties": {
					"any": {}, "object": {"type":"object"},
					"closed": {"properties":{"a":{}},"additionalProperties":false},
					"branch": {"oneOf":[{"properties":{"a":{}}},{"properties":{"b":{}}}]},
					"list": {"items":{"properties":{"a":{}}}},
					"map": {"additionalProperties":{"properties":{"a":{}}}},
					"named": {"$ref":"#/$defs/D"}
				},
				"additionalProperties": false,
				"$defs": {"D":{"properties":{"a":{}}}}
			}`,
			[]string{`"/$defs/D"`, `"/properties/branch"`, `"/properties/list/items"`, `"/properties/map/additionalProperties"`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := openInputs(json.RawMessage(tt.schema)); !slices.Equal(got, tt.want) {
				t.Fatalf("open values = %q, want %q", got, tt.want)
			}
		})
	}
}

// The schemas go-sdk derives say what happens to other properties, except the one
// for an input of type any.
func TestLintOpenInputOfDerivedSchemas(t *testing.T) {
	type item struct {
		Name string `json:"name"`
	}
	type nested struct {
		One  item            `json:"one"`
		Ptr  *item           `json:"ptr"`
		List []item          `json:"list"`
		Map  map[string]item `json:"map"`
		Any  any             `json:"any"`
		Open map[string]any  `json:"open"`
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "derived", Version: "v0"}, nil)
	addDerived[nested](s, "struct")
	addDerived[struct{}](s, "empty")
	addDerived[map[string]any](s, "map")
	addDerived[any](s, "any")
	for _, tool := range mcptest.ListTools(t, s) {
		if got := openInputs(tool.InputSchema); (len(got) != 0) != (tool.Name == "any") {
			t.Errorf("open values of %s = %q", tool.Name, got)
		}
	}
}

func addDerived[In any](s *mcp.Server, name string) {
	mcp.AddTool(s, &mcp.Tool{Name: name}, func(context.Context, *mcp.CallToolRequest, In) (*mcp.CallToolResult, any, error) {
		return nil, nil, nil
	})
}

func TestLintOptions(t *testing.T) {
	nestedInput := func(c *clean) {
		c.read.InputSchema = obj(map[string]any{"filter": described(obj(map[string]any{"name": str("")}))})
	}
	topOutput := func(c *clean) { c.read.OutputSchema = obj(map[string]any{"count": str("")}) }
	nestedOutput := func(c *clean) {
		c.read.OutputSchema = obj(map[string]any{"item": described(obj(map[string]any{"x": str("")}))})
	}
	noWarning := func(c *clean) { c.del.Description = "Deletes a VLAN by its ID and returns nothing." }
	solidserver := mcptest.DestructiveWarning([]string{"destructive"}, []string{"cannot be undone", "permanent"})
	expected := func() map[string]*mcp.ToolAnnotations {
		c := newClean()
		return map[string]*mcp.ToolAnnotations{
			"list_vlans": c.read.Annotations, "create_vlan": c.write.Annotations, "delete_vlan": c.del.Annotations,
		}
	}

	tests := []struct {
		name  string
		tools func() []*mcp.Tool
		opts  []mcptest.Option
		want  []string
	}{
		{
			"MinDescriptionLength(200)", mutated(func(*clean) {}),
			[]mcptest.Option{mcptest.MinDescriptionLength(200)},
			[]string{"create_vlan/description", "delete_vlan/description", "list_vlans/description"},
		},
		{
			"two-group warning passes with both words", mutated(func(*clean) {}),
			[]mcptest.Option{solidserver},
			nil,
		},
		{
			"two-group warning fails with destructive alone",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID. This is destructive." }),
			[]mcptest.Option{solidserver},
			[]string{"delete_vlan/destructive-warning"},
		},
		{
			"two-group warning passes with destructive and permanent",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID. A destructive, permanent change." }),
			[]mcptest.Option{solidserver},
			nil,
		},
		{
			"DestructiveWarning matches a phrase wrapped across lines",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID. The change cannot be\n\tundone, ever." }),
			[]mcptest.Option{mcptest.DestructiveWarning([]string{"Cannot   Be Undone"})},
			nil,
		},
		{
			"DestructiveWarning ignores case in the description",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID. This is DESTRUCTIVE." }),
			nil, nil,
		},
		{
			"DestructiveWarning ignores case in a group word",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID; the change is irreversible." }),
			[]mcptest.Option{mcptest.DestructiveWarning([]string{"Irreversible"})},
			nil,
		},
		{"DestructiveWarning() disables the rule", mutated(noWarning), []mcptest.Option{mcptest.DestructiveWarning()}, nil},
		{
			"default warning does not take non-destructive for destructive",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID. This is a non-destructive change." }),
			nil,
			[]string{"delete_vlan/destructive-warning"},
		},
		{
			"default warning does not take nondestructive for destructive",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID. This is a nondestructive change." }),
			nil,
			[]string{"delete_vlan/destructive-warning"},
		},
		{
			"default warning does not take impermanent for permanent",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID; the change is impermanent." }),
			nil,
			[]string{"delete_vlan/destructive-warning"},
		},
		{
			"default warning takes an inflected word such as permanently",
			mutated(func(c *clean) { c.del.Description = "Permanently deletes a VLAN by its ID and frees its number." }),
			nil, nil,
		},
		{
			"default warning takes a word start after a rejected occurrence",
			mutated(func(c *clean) {
				c.del.Description = "Unlike the non-destructive preview, this call is destructive and removes the VLAN."
			}),
			nil, nil,
		},
		{
			"default warning does not take a word after a digit",
			mutated(func(c *clean) { c.del.Description = "Deletes VLAN 42 by its ID, a v2destructive call in old tooling." }),
			nil,
			[]string{"delete_vlan/destructive-warning"},
		},
		{
			"default warning does not take a hyphenated non before the word",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID. This change is non\u2010destructive." }),
			nil,
			[]string{"delete_vlan/destructive-warning"},
		},
		{
			"default warning does not take a soft hyphen as a word break",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID. This change is non\u00addestructive." }),
			nil,
			[]string{"delete_vlan/destructive-warning"},
		},
		{
			"default warning does not take a negated word",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID. This is not destructive in any way." }),
			nil,
			[]string{"delete_vlan/destructive-warning"},
		},
		{
			"default warning does not take never permanent",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID; the change is never permanent." }),
			nil,
			[]string{"delete_vlan/destructive-warning"},
		},
		{
			"default warning does not take a contraction with a curly apostrophe",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID. This isn\u2019t destructive." }),
			nil,
			[]string{"delete_vlan/destructive-warning"},
		},
		{
			"default warning does not take a negator two tokens back",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID; in no way destructive." }),
			nil,
			[]string{"delete_vlan/destructive-warning"},
		},
		{
			"default warning takes a negator three tokens back",
			mutated(func(c *clean) {
				c.del.Description = "Deletes a VLAN by its ID. This change is not reversible and cannot be undone."
			}),
			nil,
			nil,
		},
		{
			"default warning takes a word after a hyphenated compound",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN (non-reversible, destructive)." }),
			nil,
			nil,
		},
		{
			"default warning takes a word after a negated sentence",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID if not used. Destructive." }),
			nil,
			nil,
		},
		{
			"default warning does not take a word after a hyphen-minus in a compound",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID. This is a semi-destructive change." }),
			nil,
			[]string{"delete_vlan/destructive-warning"},
		},
		{
			"default warning does not take a word after a hyphen in a compound",
			mutated(func(c *clean) {
				c.del.Description = "Deletes a VLAN by its ID. This is a semi\u2010destructive change."
			}),
			nil,
			[]string{"delete_vlan/destructive-warning"},
		},
		{
			"default warning does not take a word after a non-breaking hyphen in a compound",
			mutated(func(c *clean) {
				c.del.Description = "Deletes a VLAN by its ID. This is a semi\u2011destructive change."
			}),
			nil,
			[]string{"delete_vlan/destructive-warning"},
		},
		{
			"default warning does not take a word after a small hyphen-minus in a compound",
			mutated(func(c *clean) {
				c.del.Description = "Deletes a VLAN by its ID. This is a semi\ufe63destructive change."
			}),
			nil,
			[]string{"delete_vlan/destructive-warning"},
		},
		{
			"default warning does not take a word after a fullwidth hyphen-minus in a compound",
			mutated(func(c *clean) {
				c.del.Description = "Deletes a VLAN by its ID. This is a semi\uff0ddestructive change."
			}),
			nil,
			[]string{"delete_vlan/destructive-warning"},
		},
		{
			"default warning does not take an ASCII contraction negator",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID. This isn't destructive." }),
			nil,
			[]string{"delete_vlan/destructive-warning"},
		},
		{
			"default warning takes a word after a negated clause and a comma",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID. Not reversible, permanent." }),
			nil,
			nil,
		},
		{
			"default warning takes a word after a no and a comma",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its ID. There is no undo, destructive." }),
			nil,
			nil,
		},
		{
			"default warning takes a word after an em dash",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its numeric ID\u2014destructive." }),
			nil,
			nil,
		},
		{
			"default warning takes a word after an en dash",
			mutated(func(c *clean) { c.del.Description = "Deletes a VLAN by its numeric ID\u2013destructive." }),
			nil,
			nil,
		},
		{
			"TitleIn(TitleTool) with only the annotation title", mutated(func(*clean) {}),
			[]mcptest.Option{mcptest.TitleIn(mcptest.TitleTool)},
			[]string{"create_vlan/title", "delete_vlan/title", "list_vlans/title"},
		},
		{
			"TitleIn(TitleAnnotations) with only the tool title",
			mutated(func(c *clean) { c.read.Title, c.read.Annotations.Title = "List all VLANs", "" }),
			[]mcptest.Option{mcptest.TitleIn(mcptest.TitleAnnotations)},
			[]string{"list_vlans/title"},
		},
		{
			"TitleIn(TitleTool) with only the tool title",
			mutated(func(c *clean) {
				for _, tool := range c.list() {
					tool.Title, tool.Annotations.Title = tool.Annotations.Title, ""
				}
			}),
			[]mcptest.Option{mcptest.TitleIn(mcptest.TitleTool)},
			nil,
		},
		{
			"TitleIn(TitleAnnotations) with nil annotations",
			mutated(func(c *clean) { c.read.Annotations = nil }),
			[]mcptest.Option{mcptest.TitleIn(mcptest.TitleAnnotations)},
			[]string{"list_vlans/annotations", "list_vlans/title"},
		},
		{
			"HintUnset with an explicit false",
			mutated(func(c *clean) { c.read.Annotations.DestructiveHint = new(false) }),
			[]mcptest.Option{mcptest.ReadDestructiveHint(mcptest.HintUnset)},
			[]string{"list_vlans/hints"},
		},
		{
			"HintUnset with an unset hint", mutated(func(*clean) {}),
			[]mcptest.Option{mcptest.ReadDestructiveHint(mcptest.HintUnset)},
			nil,
		},
		{
			"HintFalse with nil", mutated(func(*clean) {}),
			[]mcptest.Option{mcptest.ReadDestructiveHint(mcptest.HintFalse)},
			[]string{"list_vlans/hints"},
		},
		{
			"HintFalse with an explicit false",
			mutated(func(c *clean) { c.read.Annotations.DestructiveHint = new(false) }),
			[]mcptest.Option{mcptest.ReadDestructiveHint(mcptest.HintFalse)},
			nil,
		},
		{
			"OutputSchema(SchemaRequired)", mutated(func(*clean) {}),
			[]mcptest.Option{mcptest.OutputSchema(mcptest.SchemaRequired)},
			[]string{"create_vlan/output-schema", "delete_vlan/output-schema", "list_vlans/output-schema"},
		},
		{
			"OutputSchema(SchemaForbidden)",
			mutated(func(c *clean) { c.read.OutputSchema = obj(map[string]any{"count": str("Number of VLANs.")}) }),
			[]mcptest.Option{mcptest.OutputSchema(mcptest.SchemaForbidden)},
			[]string{"list_vlans/output-schema"},
		},
		{
			"OutputSchema(SchemaForbidden) with a schema that is not an object",
			mutated(func(c *clean) { c.read.OutputSchema = true }),
			[]mcptest.Option{mcptest.OutputSchema(mcptest.SchemaForbidden)},
			[]string{"list_vlans/output-schema"},
		},
		{
			"InputDescriptions(DescriptionsTopLevel) skips a nested property", mutated(nestedInput),
			[]mcptest.Option{mcptest.InputDescriptions(mcptest.DescriptionsTopLevel)},
			nil,
		},
		{
			"InputDescriptions(DescriptionsOff) skips a top-level property",
			mutated(func(c *clean) { c.read.InputSchema = obj(map[string]any{"space": str("")}) }),
			[]mcptest.Option{mcptest.InputDescriptions(mcptest.DescriptionsOff)},
			nil,
		},
		{
			"OutputDescriptions(DescriptionsAll) reports a nested property", mutated(nestedOutput),
			[]mcptest.Option{mcptest.OutputDescriptions(mcptest.DescriptionsAll)},
			[]string{"list_vlans/output-schema"},
		},
		{
			"OutputDescriptions(DescriptionsOff) skips a top-level property", mutated(topOutput),
			[]mcptest.Option{mcptest.OutputDescriptions(mcptest.DescriptionsOff)},
			nil,
		},
		{
			"RequireSiblingMention with no mention", mutated(func(*clean) {}),
			[]mcptest.Option{mcptest.RequireSiblingMention()},
			[]string{
				"create_vlan/sibling-mention", "delete_vlan/sibling-mention", "list_vlans/sibling-mention",
			},
		},
		{
			"RequireSiblingMention with every tool naming a sibling",
			mutated(func(c *clean) {
				c.read.Description = "Lists every VLAN in the space; use create_vlan to add one."
				c.write.Description = "Creates a VLAN in the domain; use delete_vlan to remove one."
				c.del.Description = "Deletes a VLAN by ID, destructive and cannot be undone; see list_vlans."
			}),
			[]mcptest.Option{mcptest.RequireSiblingMention()},
			nil,
		},
		{
			"RequireSiblingMention rejects a substring-only mention",
			func() []*mcp.Tool {
				return siblings(
					[]string{"agy_run", "agy_run_sync"},
					[]string{
						"Starts a run in the background; poll with agy_run_sync for the result.",
						"Like agy_run_sync, starts a run and waits for the result inline.",
					})
			},
			[]mcptest.Option{mcptest.RequireSiblingMention()},
			[]string{"agy_run_sync/sibling-mention"},
		},
		{
			"RequireSiblingMention counts a mention after an unrelated suffix as no mention",
			func() []*mcp.Tool {
				return siblings(
					[]string{"a.list", "a.list-all"},
					[]string{
						"Lists some records; use a.list-all for the complete set of records.",
						"Lists all records; not a.list-all-v2 and not a.list-ally, only itself.",
					})
			},
			[]mcptest.Option{mcptest.RequireSiblingMention()},
			[]string{"a.list-all/sibling-mention"},
		},
		{
			"RequireSiblingMention counts a mention before a sentence-ending period",
			func() []*mcp.Tool {
				return siblings(
					[]string{"a.list", "a.list-all"},
					[]string{
						"Lists some records; use a.list-all for the complete set of records.",
						"Lists all records; for a filtered subset of the records see a.list.",
					})
			},
			[]mcptest.Option{mcptest.RequireSiblingMention()},
			nil,
		},
		{
			"RequireSiblingMention counts a mention that ends the description",
			func() []*mcp.Tool {
				return siblings(
					[]string{"a.list", "a.list-all"},
					[]string{
						"Lists some records; use a.list-all for the complete set of records.",
						"Lists all records; for a filtered subset of the records see a.list",
					})
			},
			[]mcptest.Option{mcptest.RequireSiblingMention()},
			nil,
		},
		{
			"RequireSiblingMention rejects a period followed by a name rune",
			func() []*mcp.Tool {
				return siblings(
					[]string{"a.list", "a.list-all"},
					[]string{
						"Lists some records; use a.list-all for the complete set of records.",
						"Lists all records; for a filtered subset of the records see a.list.x",
					})
			},
			[]mcptest.Option{mcptest.RequireSiblingMention()},
			[]string{"a.list-all/sibling-mention"},
		},
		{
			"RequireSiblingMention rejects a name preceded by a name rune",
			func() []*mcp.Tool {
				return siblings(
					[]string{"a.list", "a.list-all"},
					[]string{
						"Lists some records; use a.list-all for the complete set of records.",
						"Lists all records; for a filtered subset of the records see xa.list for more.",
					})
			},
			[]mcptest.Option{mcptest.RequireSiblingMention()},
			[]string{"a.list-all/sibling-mention"},
		},
		{
			"RequireSiblingMention finds a valid mention after a rejected one",
			func() []*mcp.Tool {
				return siblings(
					[]string{"a.list", "a.list-all"},
					[]string{
						"Lists some records; use a.list-all for the complete set of records.",
						"Lists all records; not xa.list, but a.list works for filtered subsets.",
					})
			},
			[]mcptest.Option{mcptest.RequireSiblingMention()},
			nil,
		},
		{
			"RequireSiblingMention counts a mention in parentheses",
			func() []*mcp.Tool {
				return siblings(
					[]string{"a.list", "a.list-all"},
					[]string{
						"Lists some records; use a.list-all for the complete set of records.",
						"Lists all records; for a filtered subset of the records (a.list) is the better tool.",
					})
			},
			[]mcptest.Option{mcptest.RequireSiblingMention()},
			nil,
		},
		{
			"RequireSiblingMention skips a single tool",
			func() []*mcp.Tool { return []*mcp.Tool{newClean().read} },
			[]mcptest.Option{mcptest.RequireSiblingMention()},
			nil,
		},
		{
			"ExpectTools matching the set", mutated(func(*clean) {}),
			[]mcptest.Option{mcptest.ExpectTools(expected())},
			nil,
		},
		{
			"ExpectTools with a missing tool", mutated(func(*clean) {}),
			[]mcptest.Option{mcptest.ExpectTools(func() map[string]*mcp.ToolAnnotations {
				m := expected()
				m["restore_vlan"] = m["create_vlan"]
				return m
			}())},
			[]string{"restore_vlan/expected-tools"},
		},
		{
			"ExpectTools with an unexpected tool", mutated(func(*clean) {}),
			[]mcptest.Option{mcptest.ExpectTools(func() map[string]*mcp.ToolAnnotations {
				m := expected()
				delete(m, "delete_vlan")
				return m
			}())},
			[]string{"delete_vlan/expected-tools"},
		},
		{
			"ExpectTools with nil versus false DestructiveHint", mutated(func(*clean) {}),
			[]mcptest.Option{mcptest.ExpectTools(func() map[string]*mcp.ToolAnnotations {
				m := expected()
				m["create_vlan"] = &mcp.ToolAnnotations{OpenWorldHint: new(true)}
				return m
			}())},
			[]string{"create_vlan/expected-tools"},
		},
		{
			"ExpectTools with an empty set accepts an empty list",
			func() []*mcp.Tool { return nil },
			[]mcptest.Option{mcptest.ExpectTools(map[string]*mcp.ToolAnnotations{})},
			nil,
		},
		{
			"ExpectTools with tools still reports an empty list",
			func() []*mcp.Tool { return nil },
			[]mcptest.Option{mcptest.ExpectTools(expected())},
			[]string{"/no-tools", "create_vlan/expected-tools", "delete_vlan/expected-tools", "list_vlans/expected-tools"},
		},
		{
			"ExpectTools with a nil value checks presence only", mutated(func(c *clean) { c.read.Annotations.IdempotentHint = true }),
			[]mcptest.Option{mcptest.ExpectTools(map[string]*mcp.ToolAnnotations{
				"list_vlans": nil, "create_vlan": nil, "delete_vlan": nil,
			})},
			nil,
		},
		{
			"DestructiveNamePrefixes() disables the name rule",
			mutated(func(c *clean) { c.write.Name = "purge_records" }),
			[]mcptest.Option{mcptest.DestructiveNamePrefixes()},
			nil,
		},
		{
			"DestructiveNamePrefixes replaces the defaults",
			mutated(func(c *clean) { c.write.Name, c.read.Name = "ipam_delete_host", "delete_x" }),
			[]mcptest.Option{mcptest.DestructiveNamePrefixes("ipam_delete_")},
			[]string{"ipam_delete_host/destructive-name"},
		},
		{
			"DestructiveNamePrefixes reads separators and case like a name",
			mutated(func(c *clean) { c.write.Name, c.read.Name = "delete_host", "delete-host" }),
			[]mcptest.Option{mcptest.DestructiveNamePrefixes("Delete-")},
			[]string{"delete-host/destructive-name", "delete_host/destructive-name"},
		},
		{
			"ExpectNames matching the set", mutated(func(*clean) {}),
			[]mcptest.Option{mcptest.ExpectNames("list_vlans", "create_vlan", "delete_vlan")},
			nil,
		},
		{
			"ExpectNames with an unexpected tool", mutated(func(*clean) {}),
			[]mcptest.Option{mcptest.ExpectNames("list_vlans", "create_vlan")},
			[]string{"delete_vlan/expected-tools"},
		},
		{
			"ExpectNames with a missing tool", mutated(func(*clean) {}),
			[]mcptest.Option{mcptest.ExpectNames("list_vlans", "create_vlan", "delete_vlan", "restore_vlan")},
			[]string{"restore_vlan/expected-tools"},
		},
		{
			"ExpectNames checks presence only", mutated(func(c *clean) { c.read.Annotations.IdempotentHint = true }),
			[]mcptest.Option{mcptest.ExpectNames("list_vlans", "create_vlan", "delete_vlan")},
			nil,
		},
		{
			"ExpectNames() accepts an empty list",
			func() []*mcp.Tool { return nil },
			[]mcptest.Option{mcptest.ExpectNames()},
			nil,
		},
		{
			"ExpectNames replaces an earlier ExpectTools", mutated(func(*clean) {}),
			[]mcptest.Option{mcptest.ExpectTools(expected()), mcptest.ExpectNames("list_vlans")},
			[]string{"create_vlan/expected-tools", "delete_vlan/expected-tools"},
		},
		{
			"ExpectTools replaces an earlier ExpectNames", mutated(func(*clean) {}),
			[]mcptest.Option{mcptest.ExpectNames("list_vlans"), mcptest.ExpectTools(expected())},
			nil,
		},
		{
			"Check returning an error", mutated(func(*clean) {}),
			[]mcptest.Option{mcptest.Check("house-rule", func(tool *mcp.Tool) error {
				if tool.Name == "create_vlan" {
					return errors.New("name breaks the house rule")
				}
				return nil
			})},
			[]string{"create_vlan/house-rule"},
		},
		{
			"CheckSet enforcing a minimum of three tools",
			func() []*mcp.Tool { return []*mcp.Tool{newClean().read, newClean().write} },
			[]mcptest.Option{mcptest.CheckSet("min-tools", func(tools []*mcp.Tool) error {
				if len(tools) < 3 {
					return errors.New("want at least 3 tools")
				}
				return nil
			})},
			[]string{"/min-tools"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertKeys(t, mcptest.Lint(tt.tools(), tt.opts...), tt.want)
		})
	}
}

// wantAll returns the annotations of every tool in c, as an ExpectTools map.
func wantAll(c *clean) map[string]*mcp.ToolAnnotations {
	return map[string]*mcp.ToolAnnotations{
		c.read.Name: c.read.Annotations, c.write.Name: c.write.Annotations, c.del.Name: c.del.Annotations,
	}
}

// expectedFindings returns the messages of the expected-tools findings.
func expectedFindings(findings []mcptest.Finding) []string {
	var msgs []string
	for _, f := range findings {
		if f.Rule == mcptest.RuleExpectedTools {
			msgs = append(msgs, f.Tool+": "+f.Message)
		}
	}
	return msgs
}

func TestExpectToolsComparesEveryHint(t *testing.T) {
	tests := []struct {
		name   string
		change func(want map[string]*mcp.ToolAnnotations)
		wantIn string
	}{
		{"ReadOnlyHint", func(w map[string]*mcp.ToolAnnotations) {
			w["list_vlans"] = &mcp.ToolAnnotations{OpenWorldHint: new(true)}
		}, "list_vlans: ReadOnlyHint is true, want false"},
		{"IdempotentHint", func(w map[string]*mcp.ToolAnnotations) {
			w["delete_vlan"] = &mcp.ToolAnnotations{DestructiveHint: new(true), OpenWorldHint: new(true)}
		}, "delete_vlan: IdempotentHint is true, want false"},
		{"OpenWorldHint", func(w map[string]*mcp.ToolAnnotations) {
			w["list_vlans"] = &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(false)}
		}, "list_vlans: OpenWorldHint is true, want false"},
		{"DestructiveHint unset versus set", func(w map[string]*mcp.ToolAnnotations) {
			w["list_vlans"] = &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: new(false), OpenWorldHint: new(true)}
		}, "list_vlans: DestructiveHint is unset, want false"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newClean()
			want := wantAll(c)
			tt.change(want)
			got := expectedFindings(mcptest.Lint(c.list(), mcptest.ExpectTools(want)))
			if len(got) != 1 || got[0] != tt.wantIn {
				t.Fatalf("expected-tools findings = %q, want exactly %q", got, tt.wantIn)
			}
		})
	}
}

func TestExpectToolsReportsEveryMissingAndUnexpectedName(t *testing.T) {
	c := newClean()
	want := map[string]*mcp.ToolAnnotations{"a_missing": nil, "b_missing": nil, "create_vlan": nil}
	got := expectedFindings(mcptest.Lint(c.list(), mcptest.ExpectTools(want)))
	wantMsgs := []string{
		"a_missing: expected tool is not listed",
		"b_missing: expected tool is not listed",
		"delete_vlan: tool is not in the expected set",
		"list_vlans: tool is not in the expected set",
	}
	slices.Sort(got)
	if !slices.Equal(got, wantMsgs) {
		t.Fatalf("expected-tools findings = %q, want %q", got, wantMsgs)
	}
}

func TestExpectToolsTreatsNilAnnotationsAsEmpty(t *testing.T) {
	c := newClean()
	want := wantAll(c)
	c.read.Annotations = nil
	got := expectedFindings(mcptest.Lint(c.list(), mcptest.ExpectTools(want)))
	wantMsgs := []string{
		"list_vlans: OpenWorldHint is unset, want true",
		"list_vlans: ReadOnlyHint is false, want true",
	}
	slices.Sort(got)
	if !slices.Equal(got, wantMsgs) {
		t.Fatalf("expected-tools findings = %q, want %q", got, wantMsgs)
	}
}

func TestExpectToolsCopiesItsArgument(t *testing.T) {
	c := newClean()
	want := wantAll(c)
	opt := mcptest.ExpectTools(want)
	// Edits made after the call must not change what the option expects.
	*want["create_vlan"].DestructiveHint = true
	*want["create_vlan"].OpenWorldHint = false
	delete(want, "delete_vlan")
	if got := expectedFindings(mcptest.Lint(newClean().list(), opt)); len(got) != 0 {
		t.Fatalf("a caller's edit changed the option: %q", got)
	}
}

func TestExpectToolsNamesTheDifferingHint(t *testing.T) {
	c := newClean()
	want := map[string]*mcp.ToolAnnotations{
		"list_vlans":  c.read.Annotations,
		"create_vlan": {OpenWorldHint: new(true)},
		"delete_vlan": c.del.Annotations,
	}
	got := mcptest.Lint(c.list(), mcptest.ExpectTools(want))
	if len(got) != 1 || !strings.Contains(got[0].Message, "DestructiveHint") ||
		!strings.Contains(got[0].Message, "false") || !strings.Contains(got[0].Message, "unset") {
		t.Fatalf("findings = %v, want one naming DestructiveHint, false and unset", got)
	}
}

func TestLintReportsEveryFindingSorted(t *testing.T) {
	// b_tool has three defects (no title, a short description, an undocumented
	// property); a_tool has one (no open world hint).
	build := func() (a, b *mcp.Tool) {
		a = &mcp.Tool{
			Name:        "a_tool",
			Description: "Returns the record for the caller with every field filled in.",
			Annotations: &mcp.ToolAnnotations{Title: "Record", ReadOnlyHint: true},
			InputSchema: obj(map[string]any{}),
		}
		b = &mcp.Tool{
			Name:        "b_tool",
			Description: "Short.",
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(true)},
			InputSchema: obj(map[string]any{"x": str("")}),
		}
		return a, b
	}
	want := []string{"a_tool/hints", "b_tool/description", "b_tool/input-schema", "b_tool/title"}

	a, b := build()
	forward := mcptest.Lint([]*mcp.Tool{a, b})
	assertKeys(t, forward, want)

	a, b = build()
	reverse := mcptest.Lint([]*mcp.Tool{b, a})
	assertKeys(t, reverse, want)
	if !slices.Equal(forward, reverse) {
		t.Fatalf("output depends on tool order:\n%v\n%v", forward, reverse)
	}
}

func TestLintSortsMessagesWithinARule(t *testing.T) {
	c := newClean()
	c.read.InputSchema = obj(map[string]any{"zeta": str(""), "alpha": str(""), "mid": str("")})
	got := mcptest.Lint(c.list())
	if len(got) != 3 {
		t.Fatalf("findings = %v, want three", got)
	}
	for i, name := range []string{"alpha", "mid", "zeta"} {
		if !strings.Contains(got[i].Message, name) {
			t.Fatalf("finding %d = %q, want it to name %s", i, got[i].Message, name)
		}
	}
}

func TestFindingString(t *testing.T) {
	tests := []struct {
		f    mcptest.Finding
		want string
	}{
		{mcptest.Finding{Tool: "list_vlans", Rule: "title", Message: "no title"}, "list_vlans: title: no title"},
		{mcptest.Finding{Rule: "no-tools", Message: "no tools listed"}, "no-tools: no tools listed"},
	}
	for _, tt := range tests {
		if got := tt.f.String(); got != tt.want {
			t.Fatalf("String() = %q, want %q", got, tt.want)
		}
	}
}

func TestDefaultDestructiveWarning(t *testing.T) {
	want := []string{"destructive", "cannot be undone", "irreversible", "permanent"}
	got := mcptest.DefaultDestructiveWarning()
	if len(got) != 1 || !slices.Equal(got[0], want) {
		t.Fatalf("DefaultDestructiveWarning() = %q, want one group %q", got, want)
	}
	got[0][0] = "changed"
	if again := mcptest.DefaultDestructiveWarning(); !slices.Equal(again[0], want) {
		t.Fatalf("a caller's edit reached the default: %q", again)
	}
	if mcptest.DefaultMinDescriptionLength != 40 {
		t.Fatalf("DefaultMinDescriptionLength = %d, want 40", mcptest.DefaultMinDescriptionLength)
	}
}

func TestDestructiveWarningCopiesGroups(t *testing.T) {
	group := []string{"destructive"}
	opt := mcptest.DestructiveWarning(group)
	group[0] = "zzz"
	if got := mcptest.Lint(newClean().list(), opt); len(got) != 0 {
		t.Fatalf("a caller's edit changed the option: %v", got)
	}
}

func TestDefaultDestructiveNamePrefixes(t *testing.T) {
	want := []string{
		"delete_", "remove_", "purge_", "drop_", "reset_",
		"destroy_", "erase_", "wipe_", "truncate_", "revoke_",
	}
	got := mcptest.DefaultDestructiveNamePrefixes()
	if !slices.Equal(got, want) {
		t.Fatalf("DefaultDestructiveNamePrefixes() = %q, want %q", got, want)
	}
	got[0] = "changed"
	if again := mcptest.DefaultDestructiveNamePrefixes(); !slices.Equal(again, want) {
		t.Fatalf("a caller's edit reached the default: %q", again)
	}
}

func TestDestructiveNamePrefixesCopiesPrefixes(t *testing.T) {
	prefixes := []string{"purge_"}
	opt := mcptest.DestructiveNamePrefixes(prefixes...)
	prefixes[0] = "zzz_"
	tools := newClean().list()
	tools[1].Name = "purge_records"
	assertKeys(t, mcptest.Lint(tools, opt), []string{"purge_records/destructive-name"})
}

func TestOptionConstructorsPanic(t *testing.T) {
	noop := func(*mcp.Tool) error { return nil }
	noopSet := func([]*mcp.Tool) error { return nil }
	tests := map[string]func(){
		"MinDescriptionLength negative":  func() { mcptest.MinDescriptionLength(-1) },
		"DestructiveWarning empty group": func() { mcptest.DestructiveWarning([]string{"a"}, nil) },
		"DestructiveWarning empty word":  func() { mcptest.DestructiveWarning([]string{""}) },
		"DestructiveWarning blank word":  func() { mcptest.DestructiveWarning([]string{" \n"}) },
		"DestructiveNamePrefixes empty":  func() { mcptest.DestructiveNamePrefixes("delete_", "") },
		"TitleIn":                        func() { mcptest.TitleIn(mcptest.TitleRule(9)) },
		"ReadDestructiveHint":            func() { mcptest.ReadDestructiveHint(mcptest.HintRule(9)) },
		"OutputSchema":                   func() { mcptest.OutputSchema(mcptest.SchemaRule(9)) },
		"InputDescriptions":              func() { mcptest.InputDescriptions(mcptest.DescriptionDepth(9)) },
		"OutputDescriptions":             func() { mcptest.OutputDescriptions(mcptest.DescriptionDepth(9)) },
		"Check empty rule":               func() { mcptest.Check("", noop) },
		"Check nil func":                 func() { mcptest.Check("r", nil) },
		"CheckSet empty rule":            func() { mcptest.CheckSet("", noopSet) },
		"CheckSet nil func":              func() { mcptest.CheckSet("r", nil) },
	}
	for name, fn := range tests {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("constructor did not panic")
				}
			}()
			fn()
		})
	}
}
