package policy_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/mcptest"
	"github.com/tphakala/ruori/policy"
)

// directTools adds tools to s without the registrar: a typed one before or
// after Install, and a raw one. Every handler counts its calls in n.
type directTools struct{ n atomic.Int64 }

func (d *directTools) typed(s *mcp.Server, name string) {
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: "Direct tool " + name + "."},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			d.n.Add(1)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ran"}}}, nil, nil
		})
}

func (d *directTools) raw(s *mcp.Server, name string) {
	s.AddTool(&mcp.Tool{Name: name, Description: "Direct raw tool " + name + ".", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			d.n.Add(1)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ran"}}}, nil
		})
}

// sealedRegistrar returns a finished registrar at AccessRead with the exposed
// tool names and one hidden delete tool, and the handler counters.
func sealedRegistrar(t *testing.T, exposed ...string) (*policy.Registrar, calls) {
	t.Helper()
	r := newRegistrar(t, &policy.Policy{Classes: policy.AccessRead.Classes()})
	c := calls{}
	for _, name := range exposed {
		policy.AddTool(r, policy.Read, fixtureTool(name, policy.AnnotateRead(name)), c.handlerFor(name))
	}
	policy.AddTool(r, policy.Delete, fixtureTool("delete_x", policy.AnnotateDelete("delete_x")), c.handlerFor("delete_x"))
	if err := r.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	return r, c
}

func callError(t *testing.T, cs *mcp.ClientSession, name string) error {
	t.Helper()
	_, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name})
	return err
}

func TestInstallSealsServer(t *testing.T) {
	t.Parallel()
	r, c := sealedRegistrar(t, "list_x")
	s := newServer()
	var direct directTools
	direct.typed(s, "delete_before") // added before Install
	r.Install(s)
	direct.typed(s, "delete_zone") // added after Install
	direct.raw(s, "drop_y")        // raw handler, after Install

	if got, want := listedNames(t, s), []string{"list_x"}; !slices.Equal(got, want) {
		t.Fatalf("tools/list = %v, want %v", got, want)
	}
	cs := mcptest.Connect(t, s)
	for _, name := range []string{"delete_before", "delete_zone", "drop_y", "delete_x", "no_such_tool", "", "LIST_X", "list_x "} {
		err := callError(t, cs, name)
		if err == nil || !strings.Contains(err.Error(), "unknown tool") {
			t.Errorf("CallTool(%q) error = %v, want one containing %q", name, err, "unknown tool")
		}
	}
	if got := direct.n.Load(); got != 0 {
		t.Errorf("direct handlers ran %d times, want 0", got)
	}
	if got := c.count("delete_x"); got != 0 {
		t.Errorf("hidden handler ran %d times, want 0", got)
	}
	if err := callError(t, cs, "list_x"); err != nil {
		t.Errorf("CallTool(list_x) = %v, want nil", err)
	}
	if got := c.count("list_x"); got != 1 {
		t.Errorf("exposed handler ran %d times, want 1", got)
	}
}

func TestSealFiltersEveryPage(t *testing.T) {
	t.Parallel()
	r, _ := sealedRegistrar(t, "list_a", "list_c")
	s := mcp.NewServer(&mcp.Implementation{Name: "paged", Version: "v0"}, &mcp.ServerOptions{PageSize: 1})
	r.Install(s)
	// Sorted by name the direct tools fall between and after the exposed ones,
	// so some pages hold nothing the seal lets through.
	var direct directTools
	direct.typed(s, "list_b_direct")
	direct.raw(s, "zz_direct")

	if got, want := listedNames(t, s), []string{"list_a", "list_c"}; !slices.Equal(got, want) {
		t.Errorf("tools/list over pages = %v, want %v", got, want)
	}
}

func TestInstallTwiceOnOneServer(t *testing.T) {
	t.Parallel()
	r, c := sealedRegistrar(t, "list_x")
	s := newServer()
	var direct directTools
	direct.typed(s, "delete_zone")
	r.Install(s)
	r.Install(s)

	if got, want := listedNames(t, s), []string{"list_x"}; !slices.Equal(got, want) {
		t.Errorf("tools/list = %v, want %v", got, want)
	}
	cs := mcptest.Connect(t, s)
	if err := callError(t, cs, "delete_zone"); err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Errorf("CallTool(delete_zone) = %v, want an unknown tool error", err)
	}
	if err := callError(t, cs, "list_x"); err != nil {
		t.Errorf("CallTool(list_x) = %v, want nil", err)
	}
	if got := c.count("list_x"); got != 1 {
		t.Errorf("exposed handler ran %d times, want 1", got)
	}
}

// A failed Install must leave the server as it found it: no seal and no
// tools.
func TestInstallPanicLeavesServerUntouched(t *testing.T) {
	t.Parallel()
	r := newRegistrar(t, &policy.Policy{Classes: policy.AccessRead.Classes()})
	policy.AddTool(r, policy.Read, fixtureTool("list_x", policy.AnnotateRead("list_x")), calls{}.handlerFor("list_x"))
	s := newServer()
	var direct directTools
	direct.typed(s, "direct")
	mustPanic(t, "before a successful Finish", func() { r.Install(s) })

	if got, want := listedNames(t, s), []string{"direct"}; !slices.Equal(got, want) {
		t.Errorf("tools/list after a panicking Install = %v, want %v", got, want)
	}
}

// A bad cursor keeps the SDK's invalid params code when it passes the seal: it
// does not become an empty list or an error with another code.
func TestSealPassesListErrorsThrough(t *testing.T) {
	t.Parallel()
	r, _ := sealedRegistrar(t, "list_x")
	cs := mcptest.Connect(t, installed(r))
	res, err := cs.ListTools(t.Context(), &mcp.ListToolsParams{Cursor: "not a cursor"})
	if err == nil {
		t.Fatalf("ListTools with a bad cursor = %v, nil; want an error", res)
	}
	wire, ok := errors.AsType[*jsonrpc.Error](err)
	if !ok || wire.Code != jsonrpc.CodeInvalidParams {
		t.Errorf("ListTools with a bad cursor error = %v, want a JSON-RPC error with code %d", err, jsonrpc.CodeInvalidParams)
	}
}
