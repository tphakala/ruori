package mcptest_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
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

func TestListToolsClosesItsSessions(t *testing.T) {
	s := serverWith(0, &mcp.Tool{Name: "echo"})
	if got := len(mcptest.ListTools(t, s)); got != 1 {
		t.Fatalf("ListTools listed %d tools, want 1", got)
	}
	for range s.Sessions() {
		t.Fatal("ListTools left a session open on the server after it returned")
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

func TestConnectClientUsesTheClientAndTheOptions(t *testing.T) {
	const version = "2025-11-25"
	client := mcp.NewClient(&mcp.Implementation{Name: "own-client", Version: "v0"}, nil)
	s := serverWith(0, &mcp.Tool{Name: "echo"})
	cs := mcptest.ConnectClient(t, s, client, &mcp.ClientSessionOptions{ProtocolVersion: version})
	if got := cs.InitializeResult().ProtocolVersion; got != version {
		t.Errorf("protocol version = %q, want %q", got, version)
	}
	for ss := range s.Sessions() {
		if got := ss.InitializeParams().ClientInfo.Name; got != "own-client" {
			t.Errorf("client name = %q, want own-client", got)
		}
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

// fakeTB records the cleanups Connect registers and stops the calling goroutine
// on Fatalf, as testing.T does. Everything else is the real test's.
type fakeTB struct {
	testing.TB

	canceled bool // Context returns an already cancelled context
	cleanups []func()
	fatal    string
}

func (f *fakeTB) Context() context.Context {
	ctx, cancel := context.WithCancel(f.TB.Context())
	if f.canceled {
		cancel()
	} else {
		f.TB.Cleanup(cancel)
	}
	return ctx
}

func (f *fakeTB) Cleanup(fn func()) { f.cleanups = append(f.cleanups, fn) }

func (f *fakeTB) Fatalf(format string, args ...any) {
	f.fatal = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// connectOn runs mcptest.Connect against f on its own goroutine, so a Fatalf
// ends only that goroutine. The session is nil when Connect called Fatalf.
func connectOn(f *fakeTB, s *mcp.Server) *mcp.ClientSession {
	var cs *mcp.ClientSession
	done := make(chan struct{})
	go func() {
		defer close(done)
		cs = mcptest.Connect(f, s)
	}()
	<-done
	return cs
}

func TestConnectClosesBothSessionsOnCleanup(t *testing.T) {
	f := &fakeTB{TB: t}
	cs := connectOn(f, serverWith(0, &mcp.Tool{Name: "echo"}))
	if f.fatal != "" || cs == nil {
		t.Fatalf("Connect failed: %q", f.fatal)
	}
	if len(f.cleanups) != 2 {
		t.Fatalf("Connect registered %d cleanups, want 2 (server and client session)", len(f.cleanups))
	}
	// ListTools rather than Ping: go-sdk v1.9.1 refuses ping on a session at
	// protocol 2026-07-28 or later, which an in-memory session negotiates
	// (mcp/client.go:1170-1176).
	if _, err := cs.ListTools(t.Context(), nil); err != nil {
		t.Fatalf("session is not usable before cleanup: %v", err)
	}
	for _, cleanup := range slices.Backward(f.cleanups) {
		cleanup()
	}
	if _, err := cs.ListTools(t.Context(), nil); err == nil {
		t.Fatal("session still answers after the cleanups ran")
	}
}

func TestListToolsStopsTheTestOnAListingError(t *testing.T) {
	s := serverWith(0, &mcp.Tool{Name: "echo"})
	s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/list" {
				return nil, errors.New("listing refused")
			}
			return next(ctx, method, req)
		}
	})
	f := &fakeTB{TB: t}
	t.Cleanup(func() {
		for _, cleanup := range slices.Backward(f.cleanups) {
			cleanup()
		}
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		mcptest.ListTools(f, s)
	}()
	<-done
	if !strings.Contains(f.fatal, "mcptest: list tools") || !strings.Contains(f.fatal, "listing refused") {
		t.Fatalf("Fatalf message = %q, want the list tools failure with its cause", f.fatal)
	}
}

func TestConnectStopsTheTestOnAConnectError(t *testing.T) {
	f := &fakeTB{TB: t, canceled: true}
	s := serverWith(0, &mcp.Tool{Name: "echo"})
	connectOn(f, s)
	if !strings.Contains(f.fatal, "client connect") {
		t.Fatalf("Fatalf message = %q, want the client connect failure", f.fatal)
	}
	// The server session was already open when the client connect failed, so
	// its cleanup must be registered, and running it must close the session.
	if len(f.cleanups) != 1 {
		t.Fatalf("Connect registered %d cleanups before failing, want 1 (server session)", len(f.cleanups))
	}
	f.cleanups[0]()
	for range s.Sessions() {
		t.Fatal("server session still open after the cleanup ran")
	}
}
