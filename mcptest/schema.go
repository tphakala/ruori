package mcptest

import (
	"encoding/json"
	"fmt"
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

// undescribed returns the path of every property without a description that
// depth requires, in no particular order.
func undescribed(root map[string]any, depth DescriptionDepth) []string {
	var paths []string
	switch depth {
	case DescriptionsOff:
	case DescriptionsTopLevel:
		props, _ := root["properties"].(map[string]any)
		for name, prop := range props {
			if !hasDescription(prop) {
				paths = append(paths, name)
			}
		}
	case DescriptionsAll:
		walk(root, "", &paths)
	}
	return paths
}

// walk visits a schema node: its properties (each must have a description),
// then items (a schema or an array of schemas), prefixItems and
// additionalProperties (when it is an object), recursing into all of them.
func walk(node map[string]any, path string, paths *[]string) {
	props, _ := node["properties"].(map[string]any)
	for name, prop := range props {
		p := join(path, name)
		if !hasDescription(prop) {
			*paths = append(*paths, p)
		}
		if child, ok := prop.(map[string]any); ok {
			walk(child, p, paths)
		}
	}
	switch items := node["items"].(type) {
	case map[string]any:
		walk(items, join(path, "items"), paths)
	case []any:
		walkAll(items, path, "items", paths)
	}
	if prefix, ok := node["prefixItems"].([]any); ok {
		walkAll(prefix, path, "prefixItems", paths)
	}
	if extra, ok := node["additionalProperties"].(map[string]any); ok {
		walk(extra, join(path, "additionalProperties"), paths)
	}
}

func walkAll(schemas []any, path, key string, paths *[]string) {
	for i, s := range schemas {
		if child, ok := s.(map[string]any); ok {
			walk(child, join(path, fmt.Sprintf("%s[%d]", key, i)), paths)
		}
	}
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

func hasDescription(schema any) bool {
	m, ok := schema.(map[string]any)
	if !ok {
		return false
	}
	d, _ := m["description"].(string)
	return strings.TrimSpace(d) != ""
}
