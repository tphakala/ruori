package policy

import (
	"context"
	"fmt"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// CallInfo describes the exposed tool a call is for.
type CallInfo struct {
	Name  string // the tool name the client called
	Class Class  // the class the tool was registered with
}

// CallHook runs around a call to an exposed tool. It is added with
// [Registrar.Use].
//
// A hook runs for every tools/call whose name the policy exposes, on every
// server [Registrar.Install] saw, after the seal and inside the fence
// middleware of [NewRegistrar]; a call to any other name never reaches a hook.
// A tool added to a server directly under an exposed name runs the hooks too,
// with the class of the registered tool. Hooks run in the order [Registrar.Use]
// added them, the first outermost, once per call however many times Install ran
// on the server (see the last paragraph for the one exception). They are shared by every server the registrar installs on, so
// they must be safe for concurrent use.
//
// next runs the remaining hooks and then the tool; a hook may skip it to answer
// the call itself. next accepts only the request for the tool info names (a
// modified copy is fine): any other request, a nil one included, gets an error
// from next, so a hook cannot reach a tool the policy hides or call another
// exposed tool under this call's info. Pass next the hook's own ctx.
//
// What next returns: an error a typed handler returns arrives as an error
// result whose GetError returns it (a fence.Refuse error included), or, for a
// handler registered with [AddTool], [fence.Inspectable] of it when it holds a
// nil pointer, with its text not yet fenced; an error a handler records on a result it returns with SetError
// arrives as the handler set it; an error from a handler added with
// [mcp.Server.AddTool] arrives as err with no result (go-sdk v1.9.1
// mcp/server.go:1074-1088); an argument a typed handler's SDK wrapper rejects
// arrives as an error result, and the handler did not run. The error is
// non-nil for a bare non-nil *jsonrpc.Error from the handler or the SDK (from a
// typed handler registered with [AddTool] a nil one arrives as an error result
// recording a [*fence.MarshalError]; a handler AddTool does not wrap passes it
// on as returned, go-sdk v1.9.1 mcp/server.go:450-452, :1074-1088), and for a
// failure the SDK returns as an error, such as an output that does not match
// the tool's output schema. A success result is the one the SDK built, with
// structuredContent and its JSON text copy when the tool has an output type.
// The result is never nil when the error is nil.
//
// What the client sees of a hook's return follows the fence rules for a
// handler's: a fence.Refuse error is the server's own text, unfenced, and a
// fence.RefuseWith error is its reason, unfenced, followed by its detail,
// fenced; any other error, and an error result that does not record a
// refusal, is fenced. A text item added to a successful result is left as
// written, and so is the text of an error result a hook turns into a success
// by clearing IsError. A nil result with a nil error becomes an empty result.
// A text item added to an error result that records a refusal with SetError,
// as the SDK does for a typed handler's error, is lost: the refusal's own
// texts replace the whole content (see errorResult in fence/middleware.go).
//
// The result next returns can be the handler's own value, so copy it before
// changing it, as the fence does. A shallow copy keeps the error the result
// recorded with SetError, and the fence decides an error result's text from
// that error: a copy of a refused result keeps only the refusal's text. To
// replace an error result's text, build a new result or return an error.
//
// A result with InputRequests or RequestState set asks the client for input
// (multi round-trip); leave it unchanged. When the client supports multi
// round-trip, the call that asks and the retry that answers are two calls to
// the hooks; otherwise the SDK answers the input request inside the hooks and
// they see one call (the SDK adds its multi round-trip middleware in
// [mcp.NewServer], before any middleware Install adds, and middleware added
// later wraps the earlier: go-sdk v1.9.1 mcp/server.go:293, mcp/shared.go:130-133).
//
// A hook can recover a handler's panic: the handler runs on the hook's
// goroutine. Nothing else on the path recovers it.
//
// A hook that passes next a context without the hook's values, such as
// [context.Background], loses the mark that makes the stack of an earlier
// Install of the same registrar on one server pass the call through, so on a
// server installed twice the hooks then run a second time.
type CallHook func(ctx context.Context, req *mcp.CallToolRequest, info CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error)

// Use adds h to the hooks that run around every call to an exposed tool; see
// [CallHook]. The first hook added is the outermost. It may be called before or
// after [AddTool], on the root registrar only.
//
// Use panics on a nil hook, on a registrar made by [Registrar.Toolset] (a hook
// applies to every exposed tool, so a scoped call would mislead), and after
// [Registrar.Finish].
func (r *Registrar) Use(h CallHook) {
	reg := r.registry()
	reg.mu.Lock()
	defer reg.mu.Unlock()
	switch {
	case r.toolset != "":
		panic("policy: Use on a scoped registrar")
	case reg.finished:
		panic("policy: Use after Finish")
	case h == nil:
		panic("policy: Use: nil hook")
	}
	reg.hooks = append(reg.hooks, h)
}

// callHooks returns middleware that runs hooks around every tools/call for a
// name in exposed. It reads exposed and hooks without a lock and never changes
// them. Every other request passes to the next handler unchanged.
func callHooks(exposed map[string]Class, hooks []CallHook) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			call, ok := exposedCall(exposed, method, req)
			if !ok {
				return next(ctx, method, req)
			}
			info := CallInfo{Name: call.Params.Name, Class: exposed[call.Params.Name]}
			return hookOutcome(runHooks(ctx, hooks, exposed, info, call, innermost(next)))
		}
	}
}

// exposedCall returns the request when it is a tools/call with params for a
// name in exposed. The seal already refused any other call, so this is a second
// check, not the only one.
func exposedCall(exposed map[string]Class, method string, req mcp.Request) (*mcp.CallToolRequest, bool) {
	call, ok := req.(*mcp.CallToolRequest)
	if method != methodCallTool || !ok || call == nil || call.Params == nil {
		return nil, false
	}
	_, ok = exposed[call.Params.Name]
	return call, ok
}

// runHooks calls the chain of hooks, the first one outermost, down to inner,
// with req.
func runHooks(ctx context.Context, hooks []CallHook, exposed map[string]Class, info CallInfo, req *mcp.CallToolRequest, inner mcp.ToolHandler) (*mcp.CallToolResult, error) {
	h := inner
	for _, hook := range slices.Backward(hooks) {
		rest := guard(exposed, info, h)
		h = func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return hook(ctx, req, info, rest)
		}
	}
	return h(ctx, req)
}

// guard returns a handler that passes a request on only when it is a call to
// the tool info names. A request for another name, exposed or not, and a nil
// request, are errors, so no later hook and no tool sees a call that info does
// not describe.
func guard(exposed map[string]Class, info CallInfo, next mcp.ToolHandler) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := checkCall(exposed, req); err != nil {
			return nil, err
		}
		if req.Params.Name != info.Name {
			return nil, fmt.Errorf("policy: a call hook passed a request for %q to the hooks of %q", req.Params.Name, info.Name)
		}
		return next(ctx, req)
	}
}

// innermost returns the handler at the end of the hook chain: the rest of the
// server's middleware and the tool. A result of another type is an error, so
// a hook never sees one, and a nil result without an error becomes an empty
// result. go-sdk replaces the nil result of a tool that returns no error
// with an empty one (go-sdk v1.9.1 mcp/server.go:1076-1078), but middleware
// between the hooks and the tool can still return nil.
func innermost(next mcp.MethodHandler) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res, err := next(ctx, methodCallTool, req)
		ctr, ok := res.(*mcp.CallToolResult)
		switch {
		case err != nil:
			return ctr, err
		case ok && ctr != nil:
			return ctr, nil
		case res == nil || ok:
			return emptyResult(), nil
		}
		return nil, fmt.Errorf("policy: call hooks: unexpected %T result for %s", res, methodCallTool)
	}
}

// hookOutcome turns what the hooks returned into what the fence middleware
// sees: an error with no result is a nil result interface, not a typed nil, a
// nil result is an empty one, and a result with nil Content and no error, which
// would marshal as null, gets an empty list unless it asks for input, which
// go-sdk decides by InputRequests or RequestState being set (go-sdk v1.9.1
// mcp/mrtr.go:43-45).
func hookOutcome(res *mcp.CallToolResult, err error) (mcp.Result, error) {
	switch {
	case res == nil && err != nil:
		return nil, err
	case res == nil:
		return emptyResult(), nil
	case err == nil && res.Content == nil && res.InputRequests == nil && res.RequestState == "":
		out := *res
		out.Content = []mcp.Content{}
		return &out, nil
	}
	return res, err
}

func emptyResult() *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{}}
}
