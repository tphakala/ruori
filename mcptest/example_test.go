package mcptest_test

import (
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/mcptest"
)

func ExampleLint() {
	tools := []*mcp.Tool{
		{
			Name:        "list_hosts",
			Description: "Lists the hosts in a space, with their names, addresses and status.",
			Annotations: &mcp.ToolAnnotations{Title: "Hosts in a space", ReadOnlyHint: true, OpenWorldHint: new(true)},
			InputSchema: map[string]any{"type": "object"},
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
}
