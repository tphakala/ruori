package mcptest_test

import (
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/mcptest"
)

func ExampleLint() {
	tools := []*mcp.Tool{
		{
			Name:        "list_hosts",
			Description: "Lists the hosts in a space, with their names, addresses and status.",
			Annotations: &mcp.ToolAnnotations{Title: "Hosts in a space", ReadOnlyHint: true, OpenWorldHint: new(true)},
			InputSchema: map[string]any{"type": "object", "additionalProperties": false},
		},
		{
			Name:        "delete_host",
			Description: "Deletes a host by name and releases its address in the address plan.",
			Annotations: &mcp.ToolAnnotations{Title: "Delete a host", DestructiveHint: new(true), OpenWorldHint: new(true)},
			InputSchema: map[string]any{"type": "object"},
		},
	}
	for _, f := range mcptest.Lint(tools) {
		fmt.Println(f)
	}
	// Output:
	// delete_host: destructive-warning: description must contain one of "destructive", "cannot be undone", "irreversible", "permanent"
	// delete_host: open-input: the input schema does not say what happens to a property it does not list: it has neither additionalProperties nor unevaluatedProperties
}

func ExampleSchemaProperties() {
	endsWithPeriod := mcptest.Check("house-rules", func(t *mcp.Tool) error {
		props, err := mcptest.SchemaProperties(t.InputSchema, mcptest.DescriptionsAll)
		if err != nil {
			return err
		}
		var errs []error
		for ptr, schema := range props {
			prop, _ := schema.(map[string]any)
			if desc, _ := prop["description"].(string); !strings.HasSuffix(desc, ".") {
				errs = append(errs, fmt.Errorf("%s: description does not end with a period", ptr))
			}
		}
		return errors.Join(errs...)
	})
	tools := []*mcp.Tool{{
		Name:        "list_hosts",
		Description: "Lists the hosts in a space, with their names, addresses and status.",
		Annotations: &mcp.ToolAnnotations{Title: "Hosts in a space", ReadOnlyHint: true, OpenWorldHint: new(true)},
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"space": map[string]any{"type": "string", "description": "Space to list."}},
			"anyOf": []any{map[string]any{
				"properties": map[string]any{"name": map[string]any{"type": "string", "description": "Host name"}},
			}},
			"unevaluatedProperties": false,
		},
	}}
	for _, f := range mcptest.Lint(tools, endsWithPeriod) {
		fmt.Println(f)
	}
	// Output:
	// list_hosts: house-rules: /anyOf/0/properties/name: description does not end with a period
}
