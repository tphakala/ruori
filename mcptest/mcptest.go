// Package mcptest checks the tools an MCP server lists, and connects a test
// client to a server in memory.
//
// [Lint] returns every finding for a tool list, [AssertTools] reports them on a
// testing.TB, and [Connect] and [ListTools] give a test the client side of a
// server. The rules, their defaults and the options that change them are in
// docs/design/mcptest.md.
package mcptest

import (
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Connect connects a client to s over an in-memory transport and returns the
// client session. Both sessions close when the test ends; a connect error
// fails the test.
func Connect(tb testing.TB, s *mcp.Server) *mcp.ClientSession {
	tb.Helper()
	ctx := tb.Context()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, serverTransport, nil)
	if err != nil {
		tb.Fatalf("mcptest: server connect: %v", err)
	}
	tb.Cleanup(func() { _ = ss.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "mcptest-client", Version: "v0"}, nil)
	cs, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		tb.Fatalf("mcptest: client connect: %v", err)
	}
	tb.Cleanup(func() { _ = cs.Close() })
	return cs
}

// ListTools returns every tool s lists, following pagination. A listing error
// fails the test.
func ListTools(tb testing.TB, s *mcp.Server) []*mcp.Tool {
	tb.Helper()
	var tools []*mcp.Tool
	for tool, err := range Connect(tb, s).Tools(tb.Context(), nil) {
		if err != nil {
			tb.Fatalf("mcptest: list tools: %v", err)
		}
		tools = append(tools, tool)
	}
	return tools
}

// AssertTools lints the tools s lists and reports each finding with tb.Errorf,
// so one run shows every defect.
func AssertTools(tb testing.TB, s *mcp.Server, opts ...Option) {
	tb.Helper()
	for _, f := range Lint(ListTools(tb, s), opts...) {
		tb.Errorf("%s", f)
	}
}
