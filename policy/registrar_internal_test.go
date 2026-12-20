package policy

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/fence"
)

// lockProbe is the writer behind a server's logger. On every write it records
// whether the registry's write lock was free at that moment.
type lockProbe struct {
	reg     *registry
	writes  int
	blocked int
}

func (p *lockProbe) Write(b []byte) (int, error) {
	p.writes++
	if p.reg.mu.TryLock() {
		p.reg.mu.Unlock()
	} else {
		p.blocked++
	}
	return len(b), nil
}

// Install calls into the caller's server, which runs the server's logger. A
// logger that reaches back into the registrar (Finish takes the write lock)
// would deadlock if Install still held the registry lock there.
func TestInstallCallsIntoTheServerWithoutTheLock(t *testing.T) {
	r, err := NewRegistrar(&Policy{Classes: []Class{Read}}, fence.MustNew("internal", ""))
	if err != nil {
		t.Fatalf("NewRegistrar: %v", err)
	}
	AddTool(r, Read, &mcp.Tool{Name: "list_hosts", Annotations: AnnotateRead("Hosts")},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{}, nil, nil
		})
	// AddTool refuses an invalid name, but the SDK only logs one through the
	// server's logger (go-sdk v1.8.0 mcp/server.go:316-318, v1.9.1 :339-341).
	// This installer adds such a tool, so the logger runs while Install adds
	// the tools.
	r.registry().installers = append(r.registry().installers, func(s *mcp.Server) {
		s.AddTool(&mcp.Tool{Name: "list hosts", InputSchema: map[string]any{"type": "object"}},
			func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{}, nil
			})
	})
	if err := r.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}

	probe := &lockProbe{reg: r.registry()}
	s := mcp.NewServer(&mcp.Implementation{Name: "probe", Version: "v0"},
		&mcp.ServerOptions{Logger: slog.New(slog.NewTextHandler(probe, nil))})
	r.Install(s)

	if probe.writes == 0 {
		t.Fatal("the server logged nothing during Install, so the lock was never probed")
	}
	if probe.blocked != 0 {
		t.Fatalf("the registry lock was held during %d of %d calls into the server", probe.blocked, probe.writes)
	}
}

// A seal in front of a handler that returns something else than the SDK's
// result types must not let it through: a listing of an unexpected type is an
// error, and a call whose request has no params is refused.
func TestSealFailsClosedOnUnexpectedTypes(t *testing.T) {
	t.Parallel()
	// newSeal returns the sealed handler and a flag that tells whether the
	// handler behind it ran.
	newSeal := func() (mcp.MethodHandler, *bool) {
		ran := new(bool)
		next := func(context.Context, string, mcp.Request) (mcp.Result, error) {
			*ran = true
			return &mcp.CallToolResult{}, nil
		}
		return seal(map[string]Class{"list_x": Read})(next), ran
	}

	for name, req := range map[string]mcp.Request{
		"nil params":   &mcp.CallToolRequest{},
		"nil request":  (*mcp.CallToolRequest)(nil),
		"other type":   &mcp.ListToolsRequest{},
		"no interface": nil,
	} {
		t.Run("call with "+name, func(t *testing.T) {
			t.Parallel()
			h, ran := newSeal()
			res, err := h(t.Context(), methodCallTool, req)
			if err == nil || res != nil || *ran {
				t.Errorf("call = %v, %v (handler ran: %v), want a refusal", res, err, *ran)
			}
		})
	}

	t.Run("list of an unexpected type", func(t *testing.T) {
		t.Parallel()
		h, _ := newSeal()
		res, err := h(t.Context(), methodListTools, &mcp.ListToolsRequest{})
		if err == nil || res != nil {
			t.Errorf("list = %v, %v, want an error", res, err)
		}
	})
}

// The hook layer must not hand a hook a result that is not a tool result, and
// must not turn one into an empty success.
func TestCallHooksFailClosedOnUnexpectedTypes(t *testing.T) {
	t.Parallel()
	exposed := map[string]Class{"list_x": Read}
	var hookRan bool
	hook := func(ctx context.Context, req *mcp.CallToolRequest, _ CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
		hookRan = true
		return next(ctx, req)
	}
	next := func(context.Context, string, mcp.Request) (mcp.Result, error) {
		return &mcp.ListToolsResult{}, nil
	}
	h := callHooks(exposed, []CallHook{hook})(next)
	req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "list_x"}}
	res, err := h(t.Context(), methodCallTool, req)
	if !hookRan {
		t.Fatal("the hook did not run")
	}
	if err == nil || res != nil {
		t.Errorf("call = %v, %v, want an error and no result", res, err)
	}
}

// A result a hook builds with no Content must not reach the fence with a nil
// list, which would marshal as null, unless it asks the client for input. A
// result that comes with an error is left as it is.
func TestHookOutcomeNormalizesContent(t *testing.T) {
	t.Parallel()
	exposed := map[string]Class{"list_x": Read}
	// answer runs one call through a hook layer whose only hook returns res and
	// err without calling next.
	answer := func(tb testing.TB, res *mcp.CallToolResult, err error) (mcp.Result, error) {
		tb.Helper()
		hook := func(context.Context, *mcp.CallToolRequest, CallInfo, mcp.ToolHandler) (*mcp.CallToolResult, error) {
			return res, err
		}
		next := func(context.Context, string, mcp.Request) (mcp.Result, error) { return &mcp.CallToolResult{}, nil }
		req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "list_x"}}
		return callHooks(exposed, []CallHook{hook})(next)(tb.Context(), methodCallTool, req)
	}

	t.Run("nil Content becomes an empty list in a copy", func(t *testing.T) {
		t.Parallel()
		own := &mcp.CallToolResult{}
		got, err := answer(t, own, nil)
		ctr, ok := got.(*mcp.CallToolResult)
		if err != nil || !ok || ctr.Content == nil || len(ctr.Content) != 0 {
			t.Errorf("got %+v, %v, want an empty non-nil Content and no error", got, err)
		}
		if own.Content != nil {
			t.Error("the hook's own result was changed")
		}
	})
	t.Run("a result that asks for input keeps nil Content", func(t *testing.T) {
		t.Parallel()
		for name, own := range map[string]*mcp.CallToolResult{
			"input requests": {InputRequests: mcp.InputRequestMap{"a": &mcp.ElicitParams{}}},
			"request state":  {RequestState: "s"},
		} {
			got, err := answer(t, own, nil)
			if err != nil || got != mcp.Result(own) || own.Content != nil {
				t.Errorf("%s: got %+v, %v, want the same result with nil Content", name, got, err)
			}
		}
	})
	t.Run("a result that comes with an error is returned as it is", func(t *testing.T) {
		t.Parallel()
		own := &mcp.CallToolResult{}
		failure := errors.New("hook failed")
		got, err := answer(t, own, failure)
		if !errors.Is(err, failure) || got != mcp.Result(own) || own.Content != nil {
			t.Errorf("got %v, %v, want the hook's own result and its error", got, err)
		}
	})
}
