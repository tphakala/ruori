package policy_test

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/fence"
	"github.com/tphakala/ruori/policy"
)

type hostsInput struct {
	Space string `json:"space" jsonschema:"name of the space to list hosts in"`
}

type deleteHostInput struct {
	Name string `json:"name" jsonschema:"name of the host to delete"`
}

func ExampleNewRegistrar() {
	data := fence.MustNew("inventory", "")
	r, err := policy.NewRegistrar(&policy.Policy{Classes: policy.AccessRead.Classes()})
	if err != nil {
		panic(err)
	}

	policy.AddTool(r, policy.Read, &mcp.Tool{
		Name:        "list_hosts",
		Description: "Lists the hosts in a space with their addresses.",
		Annotations: policy.AnnotateRead("Hosts in a space"),
	}, func(_ context.Context, _ *mcp.CallToolRequest, in hostsInput) (*mcp.CallToolResult, any, error) {
		return data.Result(map[string]any{"space": in.Space, "hosts": []string{"web-1", "web-2"}})
	})
	policy.AddTool(r, policy.Delete, &mcp.Tool{
		Name:        "delete_host",
		Description: "Deletes a host. This is destructive and cannot be undone.",
		Annotations: policy.AnnotateDelete("Delete a host"),
	}, func(_ context.Context, _ *mcp.CallToolRequest, in deleteHostInput) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "deleted " + in.Name}}}, nil, nil
	})

	// Finish checks the policy's tool and toolset names against everything
	// registered and freezes the registrar, so Exposed no longer changes and
	// the server's instructions can be built from it.
	if err := r.Finish(); err != nil {
		panic(err)
	}
	fmt.Println("exposed:", r.Exposed())
	fmt.Println("hidden:", r.Hidden())

	s := mcp.NewServer(&mcp.Implementation{Name: "inventory", Version: "v1"},
		&mcp.ServerOptions{Instructions: data.Instructions()})
	r.Install(s)
	// Output:
	// exposed: [list_hosts]
	// hidden: [delete_host]
}
