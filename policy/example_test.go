package policy_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"slices"
	"strings"
	"time"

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
	// Confirm asks the user before a delete tool runs, in case the operator
	// enables that class.
	p := &policy.Policy{Classes: policy.AccessRead.Classes(), Confirm: []policy.Class{policy.Delete}}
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
	// policy: classes=read toolsets=all allow=all deny=none confirm=delete
	// exposed: [list_hosts]
	// hidden: [delete_host]
}

// ExampleRegistrar_Use has no output: it runs a server that needs a client and
// a context, so it only has to compile.
func ExampleRegistrar_Use() {
	data := fence.MustNew("inventory", "")
	r, err := policy.NewRegistrar(&policy.Policy{Classes: policy.AccessRead.Classes()}, data)
	if err != nil {
		panic(err)
	}
	expires := time.Now().Add(time.Hour) // when the API token stops working

	// A hook runs around every call to an exposed tool. It sees the call after
	// the policy's seal, and what it returns reaches the client through the
	// fence, so an error with upstream text in it is fenced and a
	// fence.Refuse error is the server's own words.
	r.Use(func(ctx context.Context, req *mcp.CallToolRequest, info policy.CallInfo, next mcp.ToolHandler) (res *mcp.CallToolResult, err error) {
		// Deferred calls run last in first out, so the log line is written after
		// the recovery below has set the result.
		start := time.Now()
		defer func() {
			slog.Info("tool call", "tool", info.Name, "class", info.Class, "took", time.Since(start), "failed", err != nil || res.IsError)
		}()
		// The handler runs on this goroutine, so a hook can turn its panic into
		// a refusal. The panic value can hold upstream data, so it is not
		// logged here.
		defer func() {
			if v := recover(); v != nil {
				slog.Error("tool panicked", "tool", info.Name, "class", info.Class)
				res, err = nil, fence.Refuse("internal error")
			}
		}()

		if time.Now().After(expires) {
			return nil, fence.Refuse("the API token has expired")
		}
		res, err = next(ctx, req)
		if err != nil || res.IsError || time.Until(expires) > 10*time.Minute {
			return res, err
		}
		// next can return the handler's own result: copy it before changing it.
		out := *res
		out.Content = append(slices.Clone(res.Content), &mcp.TextContent{Text: "The API token expires soon."})
		return &out, nil
	})

	policy.AddTool(r, policy.Read, &mcp.Tool{
		Name:        "list_hosts",
		Description: "Lists the hosts in a space with their addresses.",
		Annotations: policy.AnnotateRead("Hosts in a space"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in hostsInput) (*mcp.CallToolResult, any, error) {
		hosts, err := inventory{}.Hosts(ctx, in.Space)
		if err != nil {
			return nil, nil, fence.Refuse("inventory is unreachable")
		}
		return data.Result(map[string]any{"space": in.Space, "hosts": hosts})
	})
	if err := r.Finish(); err != nil {
		panic(err)
	}
	r.Install(mcp.NewServer(&mcp.Implementation{Name: "inventory", Version: "v1"}, nil))
}

// ExampleHandlerError shows a hook that answers every failure of a tool with
// the server's own words. It leaves an argument the SDK refused as it is, so the
// client can read what to correct, and a call the user did not confirm.
func ExampleHandlerError() {
	const reason = "the inventory call failed"
	r, err := policy.NewRegistrar(&policy.Policy{Classes: policy.AccessRead.Classes()}, fence.MustNew("inventory", ""))
	if err != nil {
		panic(err)
	}
	// Added last, so it runs closest to the tool and replaces no other hook's
	// answer.
	r.Use(func(ctx context.Context, req *mcp.CallToolRequest, info policy.CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
		res, err := next(ctx, req)
		if err == nil {
			failed, ok := errors.AsType[*policy.HandlerError](res.GetError())
			if !ok {
				return res, nil // a success, a refused argument or a call the user did not confirm
			}
			err = failed
		}
		slog.Debug("tool failed", "tool", info.Name, "err", err)
		return nil, fence.Refuse(reason)
	})
	policy.AddTool(r, policy.Read, &mcp.Tool{
		Name:        "list_hosts",
		Description: "Lists the hosts in a space with their addresses.",
		Annotations: policy.AnnotateRead("Hosts in a space"),
	}, func(context.Context, *mcp.CallToolRequest, hostsInput) (*mcp.CallToolResult, any, error) {
		return nil, nil, errors.New("GET https://inventory.example/hosts?key=secret: connection refused")
	})
	if err := r.Finish(); err != nil {
		panic(err)
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "inventory", Version: "v1"}, nil)
	r.Install(s)

	// The handler fails for the first call. The SDK refuses the argument of the
	// second.
	for _, args := range []map[string]any{{"space": "lab"}, {"space": 7}} {
		text := callExample(s, nil, "list_hosts", args)
		fmt.Println("fixed reason:", text == reason)
		fmt.Println("validation message:", strings.Contains(text, "validating"))
	}

	// Output:
	// fixed reason: true
	// validation message: false
	// fixed reason: false
	// validation message: true
}

// ExamplePolicy_confirm shows a delete tool that runs only after the user of
// the client has agreed to the call.
func ExamplePolicy_confirm() {
	r, err := policy.NewRegistrar(&policy.Policy{
		Classes: policy.AccessFull.Classes(),
		Confirm: []policy.Class{policy.Delete},
	}, fence.MustNew("inventory", ""))
	if err != nil {
		panic(err)
	}
	policy.AddTool(r, policy.Delete, &mcp.Tool{
		Name:        "delete_host",
		Description: "Deletes a host. This is destructive and cannot be undone.",
		Annotations: policy.AnnotateDelete("Delete a host"),
	}, func(_ context.Context, _ *mcp.CallToolRequest, in deleteHostInput) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "deleted " + in.Name}}}, nil, nil
	})
	if err := r.Finish(); err != nil {
		panic(err)
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "inventory", Version: "v1"}, nil)
	r.Install(s)

	// The client shows the question. This user keeps web-1.
	user := &mcp.ClientOptions{ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		fmt.Println(req.Params.Message)
		if strings.Contains(req.Params.Message, "web-1") {
			return &mcp.ElicitResult{Action: "decline"}, nil
		}
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirm": true}}, nil
	}}
	for _, name := range []string{"web-1", "web-2"} {
		fmt.Println(callExample(s, user, "delete_host", map[string]any{"name": name}))
	}

	// Output:
	// delete_host ("Delete a host") will run with this argument if you agree:
	// "name": "web-1"
	// delete_host did not run: the user declined it. Do not call it again unless the user asks for it.
	// delete_host ("Delete a host") will run with this argument if you agree:
	// "name": "web-2"
	// deleted web-2
}

// exampleCtx is the context of the examples, which have no *testing.T to take
// one from.
var exampleCtx = context.Background()

// callExample calls a tool of s over an in-memory session, with a client made
// with opts, and returns the text of the result.
func callExample(s *mcp.Server, opts *mcp.ClientOptions, tool string, args map[string]any) string {
	ctx := exampleCtx
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, serverTransport, nil)
	if err != nil {
		panic(err)
	}
	defer func() { _ = ss.Close() }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "v1"}, opts).Connect(ctx, clientTransport, nil)
	if err != nil {
		panic(err)
	}
	defer func() { _ = cs.Close() }()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		panic(err)
	}
	var texts []string
	for _, c := range res.Content {
		if text, ok := c.(*mcp.TextContent); ok {
			texts = append(texts, text.Text)
		}
	}
	return strings.Join(texts, "\n")
}
