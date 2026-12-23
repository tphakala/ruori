package fence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/internal/escape"
)

const (
	// methodCallTool is the tool call method. The SDK keeps it unexported
	// (go-sdk v1.9.1 mcp/protocol.go:2412).
	methodCallTool = "tools/call"

	openPrefix = `<untrusted-data source="`
	openSuffix = `">`

	// fenceLines is the line count of a fenced text: note, opening tag, body and
	// closing tag.
	fenceLines = 4
)

// fencedError is the error [Fence.Middleware] returns for a failed request that
// is not a tools/call. Its text is what the client sees. Under errors.Is and
// errors.As it matches what the inspected handler error matches (see
// [Inspectable]), skipping nil pointers in its chain (see chain), so go-sdk
// takes the wire code from the first non-nil *jsonrpc.Error and outer
// middleware still sees the chain. It has no Unwrap method: go-sdk walks the
// returned error with errors.Is and errors.As (go-sdk v1.9.1
// internal/jsonrpc2/conn.go:724, messages.go:145-155), and *jsonrpc.Error's Is
// and Error dereference their receiver (go-sdk v1.9.1
// internal/jsonrpc2/wire.go:85-95), so a plain Unwrap would let go-sdk reach a
// nil one.
type fencedError struct {
	tree

	text string
}

func (e *fencedError) Error() string { return e.text }

// Middleware returns receiving middleware that keeps upstream text out of a
// client's view unfenced. Add it with (*mcp.Server).AddReceivingMiddleware;
// adding it twice gives the same output as once, except for a truncation marker
// that a transform changes. It panics on a nil or zero-value Fence.
//
// For tools/call:
//
//   - An error that is itself a *jsonrpc.Error, not wrapped, is returned as that
//     protocol error. One found only through Unwrap is fenced like any other
//     error: go-sdk's client wraps an upstream server's protocol error that way,
//     and its message is upstream text.
//   - An error that holds a [*RefusalError] or a [*MarshalError] becomes an
//     error result with that error's own text, unfenced; wrapper text is
//     dropped. A [*RefusalError] built with [RefuseWith] gives two text items:
//     the reason, unfenced, and the detail fenced with f, whatever it
//     holds. A detail that cannot be marshaled leaves the reason
//     alone and is recorded, see the last paragraph. The search skips a nil
//     pointer in the chain, with what it wraps, so a typed nil does not hide a
//     real one.
//   - Any other error becomes an error result with its text fenced. Fencing
//     does not make an error safe to return: its text still reaches the client
//     and its model provider, so a transport error that holds a URL with a key
//     is logged and answered with [Refuse] and a message the handler wrote.
//   - An error that holds a nil pointer is read and recorded as [Inspectable]
//     gives it: a nil pointer becomes a [*MarshalError] for its type, and
//     otherwise the text comes only from the parts of the tree that hold no nil
//     pointer, so a wrapper above one is not read. The middleware calls no
//     method of a nil pointer and no Error method above one. For a typed
//     handler, go-sdk reads the error's text before the middleware runs, unless
//     it is a bare *jsonrpc.Error (see the next item), so this holds there only
//     for a handler registered with policy.AddTool or one that returns
//     Inspectable(err): a typed handler that returns a join holding a nil
//     *jsonrpc.Error otherwise crashes go-sdk first (go-sdk v1.9.1
//     internal/jsonrpc2/wire.go:85-87).
//   - An error whose Error method panics becomes a [*MarshalError] for its
//     type, when the middleware is the first to read the text. go-sdk reads the
//     text of a typed handler's error itself, except a bare *jsonrpc.Error
//     (go-sdk v1.9.1 mcp/server.go:450-452), in SetError (go-sdk v1.9.1
//     mcp/protocol.go:409-415), before the middleware runs, and recovers
//     nothing there (no recover in go-sdk v1.9.1 mcp/ or internal/jsonrpc2/), so
//     a typed handler must not return such an error, whatever the reason its
//     Error method panics for. [Inspectable] covers the nil pointers in a chain,
//     not an Error method that panics on a value it holds.
//   - An error result keeps a [*RefusalError] or [*MarshalError] recorded with
//     SetError as the only text (the reason and the fenced detail for a
//     [RefuseWith] error), and otherwise has each text block that is not a
//     fence made by this package fenced, a block over f's body limit included.
//     A block that is one keeps its note and tags, and its body goes through
//     the transform of f (see [Fence.WithTransform]).
//     Other content types are left as they are. When the recorded error holds a
//     nil pointer, the whole content is replaced as for a returned error: the
//     client text comes from [Inspectable] of it, and the handler's own
//     content, text and other blocks alike, is dropped.
//   - A result with a fenced text block loses its structuredContent and the
//     unfenced text block the SDK adds as a copy of it, so the data reaches the
//     client once. An error result with no fenced block keeps the copy as text,
//     fenced like any other.
//   - Any other result passes unchanged. A result the handler returned is never
//     modified; the middleware copies it first.
//
// For every other method a failed request gets the same error rules: a bare
// *jsonrpc.Error passes, and any other error becomes an error that reads as
// the refusal's own text or as the fenced error text. Under errors.Is and
// errors.As that error matches what the inspected original matches (see
// [Inspectable]), skipping nil pointers in its chain, so the wire code is the
// one the SDK takes from the first non-nil *jsonrpc.Error there. Its text is
// built without calling Error on a node above a nil pointer. It has no Unwrap
// method. For a [RefuseWith] error the message is the reason, a line break and
// the fenced detail. A successful result passes unchanged.
//
// The error recorded with SetError on a result, and the error a failed request
// matches, are the handler's error for middleware added later, unless it holds
// a nil pointer: then they are the [Inspectable] replacement, and
// [errors.Unwrap] does not reach the handler's own error. For a tool added with
// policy.AddTool the recorded error is a *policy.HandlerError around either.
// When the detail of a [RefuseWith] error cannot be marshaled, the recorded
// error is joined to the [*MarshalError]. Adding it twice is meant for one
// fence: with two different fences, the outer one renders the detail of a
// tools/call error with its own fence, and a failed request keeps the message
// the inner one made.
func (f *Fence) Middleware() mcp.Middleware {
	f.mustInit()
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			if method == methodCallTool {
				return f.toolOutcome(res, err)
			}
			if err != nil {
				return nil, f.requestError(err)
			}
			return res, nil
		}
	}
}

// toolOutcome applies the tools/call rules to what the next handler returned.
func (f *Fence) toolOutcome(res mcp.Result, err error) (mcp.Result, error) {
	if err != nil {
		if w, ok := bareWireError(err); ok {
			return nil, w
		}
		texts, kept := f.clientText(err)
		out := &mcp.CallToolResult{Content: textContents(texts)}
		out.SetError(kept)
		return out, nil
	}
	ctr, ok := res.(*mcp.CallToolResult)
	switch {
	case !ok || ctr == nil:
		return res, nil
	case ctr.IsError:
		return f.errorResult(ctr), nil
	case ctr.StructuredContent != nil:
		return f.withoutCopy(ctr), nil
	}
	return res, nil
}

// requestError applies the rules for a failed request that is not a tools/call.
func (f *Fence) requestError(err error) error {
	if w, ok := bareWireError(err); ok {
		return w
	}
	if done, ok := find[*fencedError](err); ok {
		return done
	}
	texts, kept := f.clientText(err)
	return &fencedError{text: strings.Join(texts, "\n"), tree: tree{kept}}
}

// bareWireError returns err when it is itself a non-nil *jsonrpc.Error, with no
// wrapper. go-sdk treats only that as a protocol error to send as it is: it
// checks the dynamic type exactly (go-sdk v1.9.1 mcp/server.go:450 and
// internal/jsonrpc2/messages.go:145). One found only through
// Unwrap is not trusted: go-sdk's client wraps an upstream server's error that
// way (a handler that proxies it returns the wrapped error), so its message can
// be upstream text.
func bareWireError(err error) (*jsonrpc.Error, bool) {
	if reflect.TypeOf(err) != reflect.TypeFor[*jsonrpc.Error]() {
		return nil, false
	}
	w, ok := errors.AsType[*jsonrpc.Error](err)
	return w, ok && w != nil
}

// ownTexts returns the texts a client sees for the [*RefusalError] or
// [*MarshalError] found in err's chain, and the error to record for server-side
// logging; texts is nil when err holds neither. err must already be inspected
// (see [Inspectable]), so it holds no nil pointer. The search skips a nil
// pointer in the chain with what it wraps anyway. The texts are the own text of
// the error found. For a [*RefusalError] with a detail they are its reason
// followed by the detail fenced with f, which is always fenced, whatever the
// detail holds. A detail that cannot be marshaled is left out, and its
// [*MarshalError] is joined into the recorded error unless that error already
// holds a [*MarshalError], so a second pass over a recorded error leaves it as
// it is.
func (f *Fence) ownTexts(err error) (texts []string, kept error) {
	if err == nil {
		return nil, nil
	}
	if e, ok := find[*RefusalError](err); ok {
		return f.refusalTexts(e, err)
	}
	if e, ok := find[*MarshalError](err); ok {
		return []string{e.Error()}, err
	}
	return nil, nil
}

// refusalTexts returns the texts and the recorded error for e, which was found
// in err's chain; see [Fence.ownTexts].
func (f *Fence) refusalTexts(e *RefusalError, err error) (texts []string, kept error) {
	if e.detail == nil {
		return []string{e.msg}, err
	}
	fenced, merr := f.JSON(e.detail)
	if merr == nil {
		return []string{e.msg, fenced}, err
	}
	if _, ok := find[*MarshalError](err); !ok {
		err = errors.Join(err, merr)
	}
	return []string{e.msg}, err
}

// clientText returns the texts a client may see for err, and the error to
// record for server-side logging: [Inspectable] of err, or a [*MarshalError]
// around that when its Error method panics, or that error joined to the
// [*MarshalError] of a refusal detail (see ownTexts). The texts are the own
// texts of a refusal or marshal error found in err, and the fenced Error text
// otherwise.
func (f *Fence) clientText(err error) (texts []string, kept error) {
	return f.inspectedText(Inspectable(err))
}

// inspectedText is clientText for an err that is already inspected.
func (f *Fence) inspectedText(err error) (texts []string, kept error) {
	if own, recorded := f.ownTexts(err); own != nil {
		return own, recorded
	}
	s, ok := errorString(err)
	if !ok {
		return unreadable(err)
	}
	return []string{f.Text(s)}, err
}

// unreadable returns the text of a [*MarshalError] for the type of err, whose
// Error method panicked, and that error as the one to record. err holds no nil
// pointer, so the cause is safe to inspect.
func unreadable(err error) (texts []string, kept error) {
	me := &MarshalError{Type: fmt.Sprintf("%T", err), err: err}
	return []string{me.Error()}, me
}

// textContents returns one text block per text.
func textContents(texts []string) []mcp.Content {
	out := make([]mcp.Content, len(texts))
	for i, t := range texts {
		out[i] = &mcp.TextContent{Text: t}
	}
	return out
}

// errorResult returns a copy of the error result res with only fenced or own
// text left, and no structuredContent. When the recorded error holds a nil
// pointer, the text is the client text of its [Inspectable] replacement, which
// is also the error the copy records.
func (f *Fence) errorResult(res *mcp.CallToolResult) *mcp.CallToolResult {
	out := *res
	out.StructuredContent = nil
	rec := res.GetError()
	if r := replacement(rec); r != nil {
		// The client text of an error that holds a nil pointer comes from the
		// replacement even when the result has content of its own, as a recorded
		// refusal replaces the content. For a typed handler that content is the
		// error's own text, which reads the wrappers above the nil pointer
		// (go-sdk v1.9.1 mcp/protocol.go:409-412).
		texts, kept := f.inspectedText(r)
		out.Content = textContents(texts)
		out.SetError(kept)
		return &out
	}
	if texts, kept := f.ownTexts(rec); texts != nil {
		out.Content = textContents(texts)
		out.SetError(kept)
		return &out
	}
	// The SDK's copy of the structured value is dropped only when a fenced block
	// remains to carry the data; otherwise it is fenced like any other text.
	copyText := ""
	if slices.ContainsFunc(res.Content, f.isFencedBlock) {
		copyText = structuredText(res.StructuredContent)
	}
	out.Content = make([]mcp.Content, 0, len(res.Content))
	for _, c := range res.Content {
		tc, ok := c.(*mcp.TextContent)
		switch {
		case !ok || tc == nil:
			out.Content = append(out.Content, c)
		case copyText != "" && tc.Text == copyText:
		default:
			fenced := *tc
			fenced.Text = f.fencedText(tc.Text)
			out.Content = append(out.Content, &fenced)
		}
	}
	return &out
}

// fencedText returns s inside the fence. A text that is a fence already keeps
// its note and tags, and its body goes through the transform of f: another fence,
// or upstream text that imitates one, can hold what the transform replaces.
// Fencing such a text again would not do, because the transform would then see
// the body with its JSON escapes.
func (f *Fence) fencedText(s string) string {
	if !f.isFenced(s) {
		return f.Text(s)
	}
	lines := strings.Split(s, "\n")
	lines[2] = string(f.limit(f.finish([]byte(lines[2]))))
	return strings.Join(lines, "\n")
}

// withoutCopy returns res, or when it holds a fenced text block, a copy of it
// without structuredContent and without the unfenced text block that repeats
// it.
func (f *Fence) withoutCopy(res *mcp.CallToolResult) *mcp.CallToolResult {
	if !slices.ContainsFunc(res.Content, f.isFencedBlock) {
		return res
	}
	out := *res
	out.StructuredContent = nil
	copyText := structuredText(res.StructuredContent)
	out.Content = slices.DeleteFunc(slices.Clone(res.Content), func(c mcp.Content) bool {
		tc, ok := c.(*mcp.TextContent)
		return ok && tc != nil && tc.Text == copyText
	})
	return &out
}

// structuredText returns the JSON text of v, which is the text block the SDK
// adds next to structuredContent, or "" when v is nil or cannot be marshaled.
func structuredText(v any) string {
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func (f *Fence) isFencedBlock(c mcp.Content) bool {
	tc, ok := c.(*mcp.TextContent)
	return ok && tc != nil && f.isFenced(tc.Text)
}

// isFenced reports whether s is a fence this package could have written: four
// lines, a note and an opening tag that are f's own or the default note for the
// source the tag names, a body that is valid JSON without a raw "<", line
// break, or rune the fence escapes, no longer than f's body limit, and the
// closing tag.
//
// Any one-line note is not enough: the note sits outside the tags, so accepting
// one would let upstream text that imitates a fence put an instruction above a
// harmless body.
func (f *Fence) isFenced(s string) bool {
	lines := strings.Split(s, "\n")
	if len(lines) != fenceLines || lines[3] != closeTag {
		return false
	}
	if f.maxBytes != 0 && len(lines[2]) > f.maxBytes {
		return false
	}
	return f.ownHeader(lines[0], lines[1]) && cleanBody(lines[2])
}

// ownHeader reports whether note and open are the note and opening tag of f, or
// of a fence for another valid source with the default note.
func (f *Fence) ownHeader(note, open string) bool {
	if note == f.note && open == f.open {
		return true
	}
	source, ok := strings.CutPrefix(open, openPrefix)
	if !ok {
		return false
	}
	source, ok = strings.CutSuffix(source, openSuffix)
	return ok && validSource(source) && note == defaultNote(source)
}

// cleanBody reports whether b is valid JSON on one line that holds no "<" and
// no rune [escape.JSON] rewrites.
func cleanBody(b string) bool {
	if !utf8.ValidString(b) || !json.Valid([]byte(b)) {
		return false
	}
	return !strings.ContainsFunc(b, func(r rune) bool { return r == '<' || escape.Needed(r) })
}
