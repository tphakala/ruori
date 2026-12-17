package mcptest_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/mcptest"
)

// serverWith returns a server with the given page size and one no-argument tool
// per name, each answering "called <name>".
func serverWith(pageSize int, tools ...*mcp.Tool) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "test-server", Version: "v0"}, &mcp.ServerOptions{PageSize: pageSize})
	for _, tool := range tools {
		mcp.AddTool(s, tool, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "called " + tool.Name}}}, nil, nil
		})
	}
	return s
}

func TestListToolsFollowsPagination(t *testing.T) {
	names := []string{"t1", "t2", "t3", "t4", "t5"}
	tools := make([]*mcp.Tool, 0, len(names))
	for _, n := range names {
		tools = append(tools, &mcp.Tool{Name: n})
	}
	s := serverWith(2, tools...)

	// The premise: the server really pages at two tools.
	first, err := mcptest.Connect(t, s).ListTools(t.Context(), nil)
	if err != nil || len(first.Tools) != 2 || first.NextCursor == "" {
		t.Fatalf("first page = %d tools, cursor %q, err %v; want 2 tools and a cursor", len(first.Tools), first.NextCursor, err)
	}

	listed := mcptest.ListTools(t, s)
	got := make([]string, 0, len(listed))
	for _, tool := range listed {
		got = append(got, tool.Name)
	}
	slices.Sort(got)
	if !slices.Equal(got, names) {
		t.Fatalf("ListTools names = %v, want %v", got, names)
	}
}

func TestConnectCallsTools(t *testing.T) {
	cs := mcptest.Connect(t, serverWith(0, &mcp.Tool{Name: "echo"}))
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "echo", Arguments: map[string]any{}})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if len(res.Content) != 1 {
		t.Fatalf("content blocks = %d, want 1", len(res.Content))
	}
	if text, ok := res.Content[0].(*mcp.TextContent); !ok || text.Text != "called echo" {
		t.Fatalf("content = %#v, want text %q", res.Content[0], "called echo")
	}
}

// recorder collects Errorf calls and delegates everything else to the real test.
type recorder struct {
	testing.TB

	errs []string
}

func (r *recorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}

func TestAssertToolsReportsEachFinding(t *testing.T) {
	good := &mcp.Tool{
		Name:        "beta",
		Description: "Returns the beta record for the caller, with every field filled in.",
		Annotations: &mcp.ToolAnnotations{Title: "Beta record", ReadOnlyHint: true, OpenWorldHint: new(true)},
	}
	bad := &mcp.Tool{Name: "alpha"}
	s := serverWith(0, good, bad)

	rec := &recorder{TB: t}
	mcptest.AssertTools(rec, s)

	// alpha has no annotations, no title and no description; beta is clean.
	wantRules := []string{mcptest.RuleAnnotations, mcptest.RuleDescription, mcptest.RuleTitle}
	if len(rec.errs) != len(wantRules) {
		t.Fatalf("Errorf called %d times, want %d: %q", len(rec.errs), len(wantRules), rec.errs)
	}
	for i, rule := range wantRules {
		if !strings.Contains(rec.errs[i], "alpha") || !strings.Contains(rec.errs[i], rule) {
			t.Fatalf("Errorf call %d = %q, want it to name tool alpha and rule %s", i, rec.errs[i], rule)
		}
	}
}

func TestAssertToolsPassesCleanServer(t *testing.T) {
	good := &mcp.Tool{
		Name:        "beta",
		Description: "Returns the beta record for the caller, with every field filled in.",
		Annotations: &mcp.ToolAnnotations{Title: "Beta record", ReadOnlyHint: true, OpenWorldHint: new(true)},
	}
	rec := &recorder{TB: t}
	mcptest.AssertTools(rec, serverWith(0, good))
	if len(rec.errs) != 0 {
		t.Fatalf("AssertTools reported %q on a clean server", rec.errs)
	}
}
