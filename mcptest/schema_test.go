package mcptest_test

import (
	"encoding/json"
	"iter"
	"reflect"
	"slices"
	"testing"

	"github.com/tphakala/ruori/mcptest"
)

// walked ranges over a property sequence and returns the pointers in order and
// the value yielded for each.
func walked(seq iter.Seq2[string, any]) (pointers []string, values map[string]any) {
	values = map[string]any{}
	for ptr, schema := range seq {
		pointers = append(pointers, ptr)
		values[ptr] = schema
	}
	return pointers, values
}

func TestSchemaProperties(t *testing.T) {
	tests := []struct {
		name   string
		schema any
		depth  mcptest.DescriptionDepth
		want   []string
		values map[string]any // checked only for the pointers it names
	}{
		{
			"every entered keyword at DescriptionsAll",
			json.RawMessage(`{
				"properties": {"r": {}},
				"allOf": [{"properties": {"a": {}}}],
				"anyOf": [{"properties": {"b": {}}}],
				"oneOf": [{"properties": {"c": {}}}],
				"then": {"properties": {"d": {}}},
				"else": {"properties": {"e": {}}},
				"dependentSchemas": {"k": {"properties": {"f": {}}}},
				"dependencies": {"k": {"properties": {"g": {}}}},
				"items": {"properties": {"h": {}}},
				"prefixItems": [{"properties": {"i": {}}}],
				"additionalItems": {"properties": {"j": {}}},
				"contains": {"properties": {"k": {}}},
				"unevaluatedItems": {"properties": {"l": {}}},
				"patternProperties": {"^p": {"properties": {"m": {}}}},
				"additionalProperties": {"properties": {"n": {}}},
				"unevaluatedProperties": {"properties": {"o": {}}},
				"contentSchema": {"properties": {"p": {}}},
				"$defs": {"D": {"properties": {"q": {}}}},
				"definitions": {"E": {"properties": {"s": {}}}}
			}`),
			mcptest.DescriptionsAll,
			[]string{
				"/properties/r",
				"/allOf/0/properties/a",
				"/anyOf/0/properties/b",
				"/oneOf/0/properties/c",
				"/then/properties/d",
				"/else/properties/e",
				"/dependentSchemas/k/properties/f",
				"/dependencies/k/properties/g",
				"/items/properties/h",
				"/prefixItems/0/properties/i",
				"/additionalItems/properties/j",
				"/contains/properties/k",
				"/unevaluatedItems/properties/l",
				"/patternProperties/^p/properties/m",
				"/additionalProperties/properties/n",
				"/unevaluatedProperties/properties/o",
				"/contentSchema/properties/p",
				"/$defs/D/properties/q",
				"/definitions/E/properties/s",
			},
			nil,
		},
		{
			"skipped keywords and instance data",
			json.RawMessage(`{
				"$ref": "#/$defs/Missing",
				"properties": {"control": {}},
				"not": {"properties": {"x": {}}},
				"if": {"properties": {"x": {}}},
				"propertyNames": {"properties": {"x": {}}},
				"const": {"properties": {"x": {}}},
				"default": {"properties": {"x": {}}},
				"examples": [{"properties": {"x": {}}}],
				"enum": [{"properties": {"x": {}}}],
				"x-vendor": {"properties": {"x": {}}}
			}`),
			mcptest.DescriptionsAll,
			[]string{"/properties/control"},
			nil,
		},
		{
			"draft-07 forms",
			json.RawMessage(`{
				"items": [{"properties": {"a": {}}}, {"properties": {"b": {}}}],
				"dependencies": {"s": ["a", "b"], "t": {"properties": {"c": {}}}}
			}`),
			mcptest.DescriptionsAll,
			[]string{"/dependencies/t/properties/c", "/items/0/properties/a", "/items/1/properties/b"},
			nil,
		},
		{
			"boolean subschemas",
			json.RawMessage(`{
				"properties": {"t": true, "f": false},
				"items": true,
				"additionalProperties": false,
				"anyOf": [true, {"properties": {"u": {}}}]
			}`),
			mcptest.DescriptionsAll,
			[]string{"/properties/f", "/properties/t", "/anyOf/1/properties/u"},
			map[string]any{
				"/properties/t":         true,
				"/properties/f":         false,
				"/anyOf/1/properties/u": map[string]any{},
			},
		},
		{
			"shared and recursive definitions",
			json.RawMessage(`{
				"properties": {"a": {"$ref": "#/$defs/Node"}, "b": {"$ref": "#/$defs/Node"}},
				"$defs": {"Node": {"properties": {"next": {"$ref": "#/$defs/Node"}}}}
			}`),
			mcptest.DescriptionsAll,
			[]string{"/properties/a", "/properties/b", "/$defs/Node/properties/next"},
			nil,
		},
		{
			"nested combination",
			json.RawMessage(`{
				"properties": {"list": {"items": {"anyOf": [
					{"$defs": {"D": {"patternProperties": {"^k": {"properties": {"deep": {}}}}}}}
				]}}}
			}`),
			mcptest.DescriptionsAll,
			[]string{
				"/properties/list",
				"/properties/list/items/anyOf/0/$defs/D/patternProperties/^k/properties/deep",
			},
			nil,
		},
		{
			"pointer escaping",
			json.RawMessage(`{
				"properties": {"a/b~c": {}},
				"patternProperties": {"^x/y~$": {"properties": {"p": {}}}},
				"$defs": {"~/": {"properties": {"q": {}}}}
			}`),
			mcptest.DescriptionsAll,
			[]string{
				"/properties/a~1b~0c",
				"/patternProperties/^x~1y~0$/properties/p",
				"/$defs/~0~1/properties/q",
			},
			nil,
		},
		{
			"map keys in sorted order",
			json.RawMessage(`{
				"properties": {"d": {"properties": {"y": {}}}, "c": {}, "b": {}, "a": {"properties": {"y": {}}}},
				"dependentSchemas": {
					"d": {"properties": {"p": {}}}, "c": {"properties": {"p": {}}},
					"b": {"properties": {"p": {}}}, "a": {"properties": {"p": {}}}
				},
				"patternProperties": {
					"^d": {"properties": {"p": {}}}, "^c": {"properties": {"p": {}}},
					"^b": {"properties": {"p": {}}}, "^a": {"properties": {"p": {}}}
				},
				"$defs": {
					"D": {"properties": {"p": {}}}, "C": {"properties": {"p": {}}},
					"B": {"properties": {"p": {}}}, "A": {"properties": {"p": {}}}
				}
			}`),
			mcptest.DescriptionsAll,
			[]string{
				"/properties/a", "/properties/b", "/properties/c", "/properties/d",
				"/dependentSchemas/a/properties/p", "/dependentSchemas/b/properties/p",
				"/dependentSchemas/c/properties/p", "/dependentSchemas/d/properties/p",
				"/properties/a/properties/y", "/properties/d/properties/y",
				"/patternProperties/^a/properties/p", "/patternProperties/^b/properties/p",
				"/patternProperties/^c/properties/p", "/patternProperties/^d/properties/p",
				"/$defs/A/properties/p", "/$defs/B/properties/p",
				"/$defs/C/properties/p", "/$defs/D/properties/p",
			},
			nil,
		},
		{
			"DescriptionsTopLevel",
			json.RawMessage(`{
				"properties": {"p": {"properties": {"inner": {}}}},
				"allOf": [{"properties": {"a": {}}, "anyOf": [{"properties": {"b": {}}}]}],
				"then": {"properties": {"t": {}}},
				"else": {"properties": {"e": {}}},
				"dependentSchemas": {"k": {"properties": {"ds": {}}}},
				"dependencies": {"k": {"properties": {"dep": {}}}},
				"items": {"properties": {"skipped": {}}},
				"patternProperties": {"^p": {"properties": {"skipped": {}}}},
				"$defs": {"D": {"properties": {"skipped": {}}}}
			}`),
			mcptest.DescriptionsTopLevel,
			[]string{
				"/properties/p",
				"/allOf/0/properties/a",
				"/allOf/0/anyOf/0/properties/b",
				"/then/properties/t",
				"/else/properties/e",
				"/dependentSchemas/k/properties/ds",
				"/dependencies/k/properties/dep",
			},
			nil,
		},
		{
			"DescriptionsOff",
			json.RawMessage(`{"properties": {"p": {}}}`),
			mcptest.DescriptionsOff,
			nil,
			nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			seq, err := mcptest.SchemaProperties(tt.schema, tt.depth)
			if err != nil {
				t.Fatalf("SchemaProperties: %v", err)
			}
			got, values := walked(seq)
			if !slices.Equal(got, tt.want) {
				t.Fatalf("pointers\n got %q\nwant %q", got, tt.want)
			}
			for ptr, want := range tt.values {
				if !reflect.DeepEqual(values[ptr], want) {
					t.Fatalf("value at %s = %#v, want %#v", ptr, values[ptr], want)
				}
			}
		})
	}
}

func TestSchemaPropertiesAbsentAndInvalid(t *testing.T) {
	tests := []struct {
		name    string
		schema  any
		wantErr bool
	}{
		{"nil", nil, false},
		{"JSON null", json.RawMessage("null"), false},
		{"nil pointer", (*map[string]any)(nil), false},
		{"boolean schema", true, true},
		{"unmarshalable schema", map[string]any{"properties": map[string]any{"x": make(chan int)}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			seq, err := mcptest.SchemaProperties(tt.schema, mcptest.DescriptionsAll)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, want error: %v", err, tt.wantErr)
			}
			if seq == nil {
				t.Fatal("sequence is nil")
			}
			if got, _ := walked(seq); len(got) != 0 {
				t.Fatalf("yielded %q, want nothing", got)
			}
		})
	}
}

func TestSchemaPropertiesStopsOnBreak(t *testing.T) {
	schema := json.RawMessage(`{
		"properties": {"r": {"properties": {"inner": {}}}},
		"allOf": [{"properties": {"a": {}}, "items": {"properties": {"b": {}}}}],
		"then": {"properties": {"t": {}}},
		"items": {"properties": {"i": {}}},
		"prefixItems": [{"properties": {"pi": {}}}],
		"additionalProperties": {"properties": {"x": {}}},
		"$defs": {"D": {"properties": {"d": {}}}}
	}`)
	seq, err := mcptest.SchemaProperties(schema, mcptest.DescriptionsAll)
	if err != nil {
		t.Fatalf("SchemaProperties: %v", err)
	}
	all, _ := walked(seq)
	if len(all) < 6 {
		t.Fatalf("schema yields %d properties, want enough to stop in several groups", len(all))
	}
	// A walk that kept yielding after the loop body stopped would end in a
	// runtime panic, so every stopping point must end the walk cleanly.
	for stop := 1; stop <= len(all); stop++ {
		var got []string
		for ptr := range seq {
			got = append(got, ptr)
			if len(got) == stop {
				break
			}
		}
		if !slices.Equal(got, all[:stop]) {
			t.Fatalf("stop after %d: got %q, want %q", stop, got, all[:stop])
		}
	}
}

func TestSchemaPropertiesPanicsOnUnknownDepth(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("SchemaProperties did not panic on an unknown depth")
		}
	}()
	_, _ = mcptest.SchemaProperties(nil, mcptest.DescriptionDepth(9))
}
