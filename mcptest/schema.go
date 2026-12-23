package mcptest

import (
	"encoding/json"
	"fmt"
	"iter"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// schemaDoc is a schema remarshaled into generic JSON.
type schemaDoc struct {
	value map[string]any
	json  string
}

// readSchema remarshals a tool's schema (a map from a client, or a
// *jsonschema.Schema from a server) into a map. A nil value, a nil pointer and
// JSON null are all absent.
func readSchema(schema any) (doc schemaDoc, present bool, err error) {
	if schema == nil {
		return schemaDoc{}, false, nil
	}
	raw, err := json.Marshal(schema)
	if err != nil {
		return schemaDoc{}, false, err
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return schemaDoc{}, false, err
	}
	switch v := value.(type) {
	case nil:
		return schemaDoc{}, false, nil
	case map[string]any:
		return schemaDoc{value: v, json: string(raw)}, true, nil
	default:
		return schemaDoc{}, false, fmt.Errorf("schema is %T, want an object", value)
	}
}

// shape says how a keyword holds its subschemas.
type shape uint8

const (
	// one is a single subschema.
	one shape = iota
	// list is an array of subschemas.
	list
	// named is an object whose values are subschemas.
	named
	// oneOrList is a single subschema or, in draft-07 items, an array.
	oneOrList
)

type keyword struct {
	name  string
	shape shape
}

// The walk enters the keywords below and no others. A schema under not, if or
// propertyNames only says what a value must not be, tests a condition or
// constrains key strings, so nothing a model fills in comes from it. $ref,
// $dynamicRef and $recursiveRef are not followed: each definition is walked
// once where it is defined. const, enum, default and examples hold instance
// data, never schemas.

// inPlaceKeywords hold subschemas that apply to the same value as the node.
var inPlaceKeywords = []keyword{
	{name: "allOf", shape: list},
	{name: "anyOf", shape: list},
	{name: "oneOf", shape: list},
	{name: "then", shape: one},
	{name: "else", shape: one},
	{name: "dependentSchemas", shape: named},
	{name: "dependencies", shape: named},
}

// childKeywords hold subschemas for the elements or members of a value, or
// definitions.
var childKeywords = []keyword{
	{name: "items", shape: oneOrList},
	{name: "prefixItems", shape: list},
	{name: "additionalItems", shape: one},
	{name: "contains", shape: one},
	{name: "unevaluatedItems", shape: one},
	{name: "patternProperties", shape: named},
	{name: "additionalProperties", shape: one},
	{name: "unevaluatedProperties", shape: one},
	{name: "contentSchema", shape: one},
	{name: "$defs", shape: named},
	{name: "definitions", shape: named},
}

// pointerEscaper escapes a JSON Pointer segment (RFC 6901).
var pointerEscaper = strings.NewReplacer("~", "~0", "/", "~1")

// subschemas calls fn with each object subschema that v holds in the given
// shape and its pointer below ptr. Booleans and other non-objects are skipped,
// so a string array under dependencies is never entered. It returns false as
// soon as fn does.
func subschemas(v any, ptr string, s shape, fn func(map[string]any, string) bool) bool {
	switch s {
	case one:
		if m, ok := v.(map[string]any); ok {
			return fn(m, ptr)
		}
	case list:
		items, _ := v.([]any)
		for i, item := range items {
			if m, ok := item.(map[string]any); ok && !fn(m, ptr+"/"+strconv.Itoa(i)) {
				return false
			}
		}
	case named:
		entries, _ := v.(map[string]any)
		for _, key := range slices.Sorted(maps.Keys(entries)) {
			if m, ok := entries[key].(map[string]any); ok && !fn(m, ptr+"/"+pointerEscaper.Replace(key)) {
				return false
			}
		}
	case oneOrList:
		if _, ok := v.([]any); ok {
			return subschemas(v, ptr, list, fn)
		}
		return subschemas(v, ptr, one, fn)
	}
	return true
}

// member is one schema of an in-place group.
type member struct {
	node map[string]any
	ptr  string
}

// collectGroup appends n and every subschema reachable from it through
// in-place keywords, in pre-order.
func collectGroup(n map[string]any, ptr string, out *[]member) {
	*out = append(*out, member{node: n, ptr: ptr})
	for _, kw := range inPlaceKeywords {
		subschemas(n[kw.name], ptr+"/"+kw.name, kw.shape, func(m map[string]any, p string) bool {
			collectGroup(m, p, out)
			return true
		})
	}
}

// schemaProperty is one value of a properties object.
type schemaProperty struct {
	ptr    string
	schema any
	// covered is true when a member of the property's in-place group describes
	// a property of the same name.
	covered bool
}

// walker visits an in-place group, and with all set the groups below it.
type walker struct {
	all   bool
	visit func(members []member) bool
}

// group visits the in-place group rooted at n, then, with all set, walks the
// groups below its members. It returns false as soon as visit does.
func (w walker) group(n map[string]any, ptr string) bool {
	var members []member
	collectGroup(n, ptr, &members)
	if !w.visit(members) {
		return false
	}
	if !w.all {
		return true
	}
	for _, m := range members {
		if !subschemas(m.node["properties"], m.ptr+"/properties", named, w.group) {
			return false
		}
		for _, kw := range childKeywords {
			if !subschemas(m.node[kw.name], m.ptr+"/"+kw.name, kw.shape, w.group) {
				return false
			}
		}
	}
	return true
}

// openObjects yields the pointer of each in-place group below root, root's own
// included, that lists properties and says nothing about others: no member has
// additionalProperties or unevaluatedProperties. The root needs that also when
// it lists none, because the arguments of a call are always an object. A group
// with a reference is left out, because the walk does not follow it.
func openObjects(root map[string]any) iter.Seq[string] {
	return func(yield func(string) bool) {
		walker{all: true, visit: func(members []member) bool {
			open := members[0].ptr == ""
			for _, m := range members {
				for _, kw := range []string{"additionalProperties", "unevaluatedProperties", "$ref", "$dynamicRef", "$recursiveRef"} {
					if m.node[kw] != nil {
						return true
					}
				}
				open = open || m.node["properties"] != nil
			}
			return !open || yield(members[0].ptr)
		}}.group(root, "")
	}
}

// yieldProperties yields the properties of every member, each member's sorted
// by name.
func yieldProperties(members []member, yield func(schemaProperty) bool) bool {
	described := map[string]bool{}
	for _, m := range members {
		props, _ := m.node["properties"].(map[string]any)
		for name, prop := range props {
			if hasDescription(prop) {
				described[name] = true
			}
		}
	}
	for _, m := range members {
		props, _ := m.node["properties"].(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(props)) {
			p := schemaProperty{
				ptr:     m.ptr + "/properties/" + pointerEscaper.Replace(name),
				schema:  props[name],
				covered: described[name],
			}
			if !yield(p) {
				return false
			}
		}
	}
	return true
}

// walkProperties yields every property location at depth, each with whether a
// member of its in-place group describes it.
func walkProperties(root map[string]any, depth DescriptionDepth) iter.Seq[schemaProperty] {
	return func(yield func(schemaProperty) bool) {
		if depth == DescriptionsOff {
			return
		}
		walker{all: depth == DescriptionsAll, visit: func(members []member) bool {
			return yieldProperties(members, yield)
		}}.group(root, "")
	}
}

// SchemaProperties yields every property location the description rules visit
// in a tool's schema at depth, as the property's JSON Pointer (RFC 6901) from
// the schema root and its schema. A property is a value of a "properties"
// object; "~" in a name is written "~0" and "/" is written "~1". The depth
// means what it does for [InputDescriptions] and [OutputDescriptions], and
// docs/design/mcptest.md lists the keywords the walk enters. $ref is not
// followed. The sequence does not say which properties need a description.
//
// The order is fixed: for each group of schemas that apply to the same value,
// the properties of its members, then the groups below them.
//
// schema is the type of the InputSchema and OutputSchema fields of an
// mcp.Tool, so a Check rule passes them directly. A nil schema
// and JSON null give an empty sequence and a nil error. A schema that cannot
// be marshaled or is not a JSON object gives an empty sequence and the error.
// The yielded values are the walk's own copy of the schema; do not modify
// them. SchemaProperties panics on an unknown depth.
func SchemaProperties(schema any, depth DescriptionDepth) (iter.Seq2[string, any], error) {
	checkDepth("SchemaProperties", depth)
	doc, present, err := readSchema(schema)
	if err != nil || !present {
		return func(func(string, any) bool) {}, err
	}
	return func(yield func(string, any) bool) {
		for p := range walkProperties(doc.value, depth) {
			if !yield(p.ptr, p.schema) {
				return
			}
		}
	}, nil
}

// isFalseSchema reports whether v is the boolean schema false, which forbids a
// property.
func isFalseSchema(v any) bool {
	b, ok := v.(bool)
	return ok && !b
}

func hasDescription(schema any) bool {
	m, ok := schema.(map[string]any)
	if !ok {
		return false
	}
	d, _ := m["description"].(string)
	return strings.TrimSpace(d) != ""
}
