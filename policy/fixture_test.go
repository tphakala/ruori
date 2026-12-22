package policy_test

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/fence"
	"github.com/tphakala/ruori/mcptest"
	"github.com/tphakala/ruori/policy"
)

// testFence is the fence every test registrar is made with. A Fence is
// immutable, so tests share it.
var testFence = fence.MustNew("fixture", "")

// operate is a custom class on the write base, as a server with an "operate"
// scope would define it.
var operate = policy.Custom("operate", policy.Write)

type toolDef struct {
	name    string
	class   policy.Class
	toolset string // empty for a core tool
	ann     func(string) *mcp.ToolAnnotations
}

// fixtureTools is the tool set most registrar tests register: one core tool,
// and a read, write and delete tool in each of two toolsets, plus one tool of
// the custom class.
var fixtureTools = []toolDef{
	{"doctor", policy.Read, "", policy.AnnotateRead},
	{"ipam_list", policy.Read, "ipam", policy.AnnotateRead},
	{"ipam_create", policy.Write, "ipam", policy.AnnotateCreate},
	{"ipam_delete", policy.Delete, "ipam", policy.AnnotateDelete},
	{"dns_list", policy.Read, "dns", policy.AnnotateRead},
	{"dns_update", policy.Write, "dns", policy.AnnotateUpdate},
	{"dns_delete", policy.Delete, "dns", policy.AnnotateDelete},
	{"dns_flush", operate, "dns", policy.AnnotateUpdate},
}

// calls counts handler calls by tool name.
type calls map[string]*atomic.Int64

func (c calls) count(name string) int64 { return c[name].Load() }

// handlerFor returns a handler that counts its calls under name.
func (c calls) handlerFor(name string) mcp.ToolHandlerFor[struct{}, any] {
	n := new(atomic.Int64)
	c[name] = n
	return func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		n.Add(1)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil, nil
	}
}

func fixtureTool(name string, ann *mcp.ToolAnnotations) *mcp.Tool {
	return &mcp.Tool{Name: name, Description: "Fixture tool " + name + " used by the registrar tests.", Annotations: ann}
}

// scope returns r for a core tool and r.Toolset(toolset) otherwise.
func scope(r *policy.Registrar, toolset string) *policy.Registrar {
	if toolset == "" {
		return r
	}
	return r.Toolset(toolset)
}

// register adds defs to r in order and returns the handler call counters.
func register(r *policy.Registrar, defs []toolDef) calls {
	c := calls{}
	for _, d := range defs {
		policy.AddTool(scope(r, d.toolset), d.class, fixtureTool(d.name, d.ann(d.name)), c.handlerFor(d.name))
	}
	return c
}

func newRegistrar(t *testing.T, p *policy.Policy) *policy.Registrar {
	t.Helper()
	r, err := policy.NewRegistrar(p, testFence)
	if err != nil {
		t.Fatalf("NewRegistrar: %v", err)
	}
	return r
}

func finish(t *testing.T, r *policy.Registrar) {
	t.Helper()
	if err := r.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}
}

func newServer() *mcp.Server {
	return mcp.NewServer(&mcp.Implementation{Name: "registrar-test", Version: "v0"}, nil)
}

// installed returns a new server with r installed.
func installed(r *policy.Registrar) *mcp.Server {
	s := newServer()
	r.Install(s)
	return s
}

// listedNames returns the sorted names s lists.
func listedNames(t *testing.T, s *mcp.Server) []string {
	t.Helper()
	tools := mcptest.ListTools(t, s)
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	return names
}

func fixtureNames() []string {
	names := make([]string, 0, len(fixtureTools))
	for _, d := range fixtureTools {
		names = append(names, d.name)
	}
	slices.Sort(names)
	return names
}

// without returns the sorted names minus the given ones.
func without(names []string, drop ...string) []string {
	var out []string
	for _, n := range names {
		if !slices.Contains(drop, n) {
			out = append(out, n)
		}
	}
	return out
}
