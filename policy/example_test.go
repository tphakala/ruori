package policy_test

import (
	"context"
	"errors"
	"fmt"
	"log"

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

// apiError is an error reply from the upstream inventory API, as opposed to a
// failure to reach it.
type apiError struct{ Message string }

func (e *apiError) Error() string { return "inventory API: " + e.Message }

// inventory stands in for the upstream API client.
type inventory struct{}

func (inventory) Hosts(_ context.Context, _ string) ([]string, error) {
	return []string{"web-1", "web-2"}, nil
}

func ExampleNewRegistrar() {
	var client inventory
	data := fence.MustNew("inventory", "")
	p := &policy.Policy{Classes: policy.AccessRead.Classes()}
	r, err := policy.NewRegistrar(p, data)
	if err != nil {
		panic(err)
	}

	policy.AddTool(r, policy.Read, &mcp.Tool{
		Name:        "list_hosts",
		Description: "Lists the hosts in a space with their addresses.",
		Annotations: policy.AnnotateRead("Hosts in a space"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in hostsInput) (*mcp.CallToolResult, any, error) {
		hosts, err := client.Hosts(ctx, in.Space)
		if err != nil {
			if apiErr, ok := errors.AsType[*apiError](err); ok {
				return data.ErrorResult(apiErr.Message) // the API's own words, inside the fence
			}
			// Any other error can hold a URL with a key. Log it, and tell the
			// client only what the server writes.
			log.Printf("list_hosts: %v", err)
			return nil, nil, fence.Refuse("inventory is unreachable")
		}
		return data.Result(map[string]any{"space": in.Space, "hosts": hosts})
	})
	policy.AddTool(r, policy.Delete, &mcp.Tool{
		Name:        "delete_host",
		Description: "Deletes a host. This is destructive and cannot be undone.",
		Annotations: policy.AnnotateDelete("Delete a host"),
	}, func(_ context.Context, _ *mcp.CallToolRequest, in deleteHostInput) (*mcp.CallToolResult, any, error) {
		if in.Name == "" {
			return nil, nil, fence.Refuse("name is required")
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "deleted " + in.Name}}}, nil, nil
	})

	// Finish checks the policy's tool and toolset names against everything
	// registered and freezes the registrar, so Exposed no longer changes and
	// the server's instructions can be built from it.
	if err := r.Finish(); err != nil {
		panic(err)
	}
	// The startup log shows which policy is in force and what it hides.
	fmt.Println("policy:", p)
	fmt.Println("exposed:", r.Exposed())
	fmt.Println("hidden:", r.Hidden())

	// SchemaCache lets a server built per request find the schemas the
	// registrar already derived.
	s := mcp.NewServer(&mcp.Implementation{Name: "inventory", Version: "v1"},
		&mcp.ServerOptions{Instructions: data.Instructions(), SchemaCache: r.SchemaCache()})
	r.Install(s)
	// Output:
	// policy: classes=read toolsets=all allow=all deny=none
	// exposed: [list_hosts]
	// hidden: [delete_host]
}
