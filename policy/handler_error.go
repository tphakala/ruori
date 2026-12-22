package policy

import (
	"context"
	"reflect"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/fence"
)

// HandlerError marks an error result as the handler's own: [AddTool] records
// one, with SetError, on every error result that comes from the handler it was
// given. That is an error the handler returned, and an error result it built
// itself, with or without SetError. A [CallHook] finds it in the result of a
// next that returned no error, with
//
//	failed, ok := errors.AsType[*policy.HandlerError](res.GetError())
//
// It also marks a call that [Policy].Confirm ended after the handler had run: the
// tool asked for input itself, and when the answer came the server no longer knew
// the call, got other arguments with it, or the tool was busy.
//
// An argument the SDK refused and a call the user did not confirm
// ([ErrNotConfirmed]) are error results without one; [CallHook] says what else
// can be. A bare non-nil *jsonrpc.Error the handler returns is not marked: it is
// a protocol error and arrives as the error of next.
//
// [errors.Is] and [errors.As] see the handler's error through it, and so does
// the fence, so a fence.Refuse error stays a refusal. What the client sees is
// the same as without the mark; docs/design/policy.md lists the corner cases
// of a recorded error that holds a nil pointer.
type HandlerError struct{ err error }

// Error returns the text of the handler's error, which can hold upstream text:
// log it, and let the fence or a fence.Refuse error answer the client. For an
// error result that recorded no error it is a fixed text, and for a nil
// receiver "<nil>".
func (e *HandlerError) Error() string {
	switch {
	case e == nil:
		return nilText
	case e.err == nil:
		return "policy: the handler returned an error result that records no error"
	}
	return e.err.Error()
}

// Unwrap returns [fence.Inspectable] of the error the handler returned or
// recorded, and nil when the handler built an error result without one.
func (e *HandlerError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

// markFailures returns h with every failure of its own marked as a
// [HandlerError]; see [AddTool]. The wrapper holds no state, so every server
// Install adds the tool to shares it.
func markFailures[In, Out any](h mcp.ToolHandlerFor[In, Out]) mcp.ToolHandlerFor[In, Out] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		res, out, err := h(ctx, req, in)
		if err != nil {
			return res, out, markError(err)
		}
		if res != nil && res.IsError {
			res = markResult(res)
		}
		return res, out, nil
	}
}

// markError returns [fence.Inspectable] of err in a [HandlerError]. A bare
// *jsonrpc.Error stays bare: go-sdk sends it as a protocol error only when the
// error has exactly that type (go-sdk v1.9.1 mcp/server.go:450). A nil one is a
// *fence.MarshalError by then.
func markError(err error) error {
	err = fence.Inspectable(err)
	if reflect.TypeOf(err) == reflect.TypeFor[*jsonrpc.Error]() {
		return err
	}
	return &HandlerError{err: err}
}

// markResult returns a copy of the error result res that records its error in a
// [HandlerError]. The content stays the handler's own, empty content
// included. The exception is a recorded error that holds a nil pointer: the
// copy records its [fence.Inspectable] replacement, and the replacement's text
// is the whole content, as the fence middleware does for such an error.
func markResult(res *mcp.CallToolResult) *mcp.CallToolResult {
	mark := &HandlerError{err: res.GetError()}
	content := res.Content
	// Inspectable returns mark itself unless the recorded error holds a nil
	// pointer, and its replacement is never a *HandlerError.
	if reflect.TypeOf(fence.Inspectable(mark)) != reflect.TypeFor[*HandlerError]() {
		mark = &HandlerError{err: fence.Inspectable(mark.err)}
		content = []mcp.Content{&mcp.TextContent{Text: mark.Error()}}
	}
	out := *res
	// SetError reads the error's text and writes it as content when there is
	// none (go-sdk v1.9.1 mcp/protocol.go:409-414). The placeholder prevents
	// both: empty content stays empty, and a text method that panics is not run.
	out.Content = []mcp.Content{&mcp.TextContent{}}
	out.SetError(mark)
	out.Content = content
	return &out
}
