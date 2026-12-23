// Package mcptest checks the tools an MCP server lists, and connects a test
// client to a server in memory.
//
// [Lint] returns every finding for a tool list, [AssertTools] reports them on a
// testing.TB, and [Connect] and [ListTools] give a test the client side of a
// server. [ConnectClient] does so with a client of the test's own, such as one
// that answers an elicitation. [ExpectNames] checks the listed names against a
// set the test holds, such as the tools a policy exposes. [AssertGolden]
// compares a tool list with a golden file, so a change to the tool surface shows
// in a diff.
// [SchemaProperties] walks the properties of a schema the way the description
// rules do, for a custom [Check] rule. The rules, their defaults and the
// options that change them are in docs/design/mcptest.md.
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
	return ConnectClient(tb, s, newClient(), nil)
}

// ConnectClient is [Connect] with the test's own client, for a test that needs
// an elicitation or sampling handler, roots, client middleware or, through opts,
// a protocol version. opts may be nil.
func ConnectClient(tb testing.TB, s *mcp.Server, client *mcp.Client, opts *mcp.ClientSessionOptions) *mcp.ClientSession {
	tb.Helper()
	cs, _ := connect(tb, s, client, opts)
	return cs
}

func newClient() *mcp.Client {
	return mcp.NewClient(&mcp.Implementation{Name: "mcptest-client", Version: "v0"}, nil)
}

// connect is [ConnectClient] that also returns the server session, so a caller
// can close both sessions before the test ends.
func connect(tb testing.TB, s *mcp.Server, client *mcp.Client, opts *mcp.ClientSessionOptions) (*mcp.ClientSession, *mcp.ServerSession) {
	tb.Helper()
	ctx := tb.Context()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, serverTransport, nil)
	if err != nil {
		tb.Fatalf("mcptest: server connect: %v", err)
	}
	tb.Cleanup(func() { _ = ss.Close() })
	cs, err := client.Connect(ctx, clientTransport, opts)
	if err != nil {
		tb.Fatalf("mcptest: client connect: %v", err)
	}
	tb.Cleanup(func() { _ = cs.Close() })
	return cs, ss
}

// ListTools returns every tool s lists, following pagination. Its sessions
// are closed before it returns, so it leaves no session open on s. A listing
// error fails the test.
func ListTools(tb testing.TB, s *mcp.Server) []*mcp.Tool {
	tb.Helper()
	cs, ss := connect(tb, s, newClient(), nil)
	defer func() {
		_ = cs.Close()
		_ = ss.Close()
	}()
	var tools []*mcp.Tool
	for tool, err := range cs.Tools(tb.Context(), nil) {
		if err != nil {
			tb.Fatalf("mcptest: list tools: %v", err)
		}
		tools = append(tools, tool)
	}
	return tools
}

// AssertTools lints the tools s lists and reports each finding with tb.Errorf,
// so one run shows every defect.
//
// It sees only what s lists. A server whose policy hides tools is linted on
// the exposed subset, so build the server under test with a policy that
// exposes every tool (every class, custom ones included, every toolset, empty
// allow and deny lists), or lint the full registered set with [Lint] over
// policy.Registrar.Tools.
func AssertTools(tb testing.TB, s *mcp.Server, opts ...Option) {
	tb.Helper()
	for _, f := range Lint(ListTools(tb, s), opts...) {
		tb.Errorf("%s", f)
	}
}
