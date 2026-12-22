package fence

import (
	"errors"
	"fmt"
)

var (
	// ErrInvalidSource is returned by [New] for a source name that is empty or
	// holds anything but ASCII letters, digits and hyphens.
	ErrInvalidSource = errors.New("fence: invalid source")
	// ErrInvalidNote is returned by [New] for a note that is not one line of
	// valid, tag-free text.
	ErrInvalidNote = errors.New("fence: invalid note")
	// ErrMarshal matches every [*MarshalError] under [errors.Is].
	ErrMarshal = errors.New("fence: cannot marshal")
)

// MarshalError reports a value that could not be fenced: one that json.Marshal
// rejected, or an error value whose Error method panicked. Its Error text names
// only the Go type, never the value or the cause, because the cause can quote
// the rejected value (a json.Number holding text, for one), and an error
// returned from a handler reaches the client unfenced. [Inspectable] builds
// one for an error that is a nil pointer, without a cause, and for an error
// that holds a nil pointer and has no part whose text can be read, with the
// error [Inspectable] made as the cause. [Fence.Middleware] also builds one
// for an error whose Error method panicked, when it is the first to read the
// text: go-sdk reads a typed handler's error text itself, before the
// middleware runs. It records one too, joined to the handler's error, when the
// detail of a [RefuseWith] error cannot be marshaled. Unwrap returns the
// underlying error for server-side logging only.
type MarshalError struct {
	// Type is the Go type of the value, as printed by %T.
	Type string
	err  error
}

// Error returns "fence: cannot marshal <Type>", or "<nil>" for a nil receiver.
func (e *MarshalError) Error() string {
	if e == nil {
		return "<nil>"
	}
	return "fence: cannot marshal " + e.Type
}

// Unwrap returns the underlying error: the json.Marshal error, the panic marker
// for an Error method that panicked, or, from [Fence.Middleware], the handler's
// own error. It is nil for a handler error that was itself a nil pointer. For
// an error that held one, it is the error [Inspectable] made, which has no
// Unwrap of its own, never the handler's own error. Log it; never return its
// text to a client.
func (e *MarshalError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

// Is reports whether target is [ErrMarshal].
func (*MarshalError) Is(target error) bool { return target == ErrMarshal }

// Inspectable returns err when no error in its tree is a nil pointer, which is
// every error a handler returns in normal use; it is then the same error value.
// A nil pointer in the tree is a typed nil, such as an errors.Join with a nil
// *jsonrpc.Error, whose methods can dereference their receiver, and go-sdk reads
// a typed tool handler's error text, and an outer middleware calls errors.Is,
// without a recover. For an error with one, Inspectable returns an error that is
// safe to read and to inspect, and that never calls a method of a nil pointer:
//
//   - An err that is itself a nil pointer becomes a [*MarshalError] for its type
//     with no cause.
//   - Otherwise its text is the Error text of the parts of the tree that hold no
//     nil pointer, joined with line breaks in order, so a wrapper above a nil
//     pointer is not read. [errors.Is] and [errors.As] match what the original
//     matches, skipping nil pointers, so a [*RefusalError] in it is still found.
//     It has no Unwrap method: [errors.Unwrap] does not reach the original.
//   - When no part of the tree can be read, the result is a [*MarshalError] for
//     the type of err, and the error of the previous rule is its cause.
//
// The result holds no nil pointer, so Inspectable of it is the same error.
//
// Limits. Inspectable assumes an acyclic tree, as [errors.Is] does. A struct
// value that embeds a nil pointer is not a nil pointer, so its promoted
// methods can still reach nil. An Unwrap method that panics, including one
// promoted from an embedded nil pointer, is called without a recover. A
// non-nil node's own Is or As method runs before the node is unwrapped, so it
// can reach a nil pointer even in a child it exposes through Unwrap.
//
// policy.AddTool applies Inspectable to the error of every typed tool handler,
// and to the error such a handler recorded on an error result it returns.
// [Fence.Middleware] applies it to every error it reads or records, and
// [Fence.JSON] reads an error value the same way. A typed tool
// handler added with mcp.AddTool outside the registrar should return
// Inspectable(err) as its error: go-sdk reads the error text in SetError
// (go-sdk v1.9.1 mcp/server.go:455, mcp/protocol.go:409-412), before any
// middleware runs, and recovers nothing there.
func Inspectable(err error) error {
	if r := replacement(err); r != nil {
		return r
	}
	return err
}

// replacement returns the error [Inspectable] returns for err when that is not
// err itself, and nil when err is nil or holds no nil pointer. The callers
// test the result against nil, not the two errors against each other:
// comparing error values with == panics when the dynamic type is not
// comparable.
func replacement(err error) error {
	hasNil, parts := nilFreeParts(err)
	switch {
	case !hasNil:
		return nil
	case isNilPointer(err):
		return &MarshalError{Type: fmt.Sprintf("%T", err)}
	}
	text, read := readParts(parts)
	ie := &inspectableError{tree: tree{err}, text: text}
	if !read {
		return &MarshalError{Type: fmt.Sprintf("%T", err), err: ie}
	}
	return ie
}

// inspectableError is the error [Inspectable] returns for an error that holds a
// nil pointer and has a readable part: the text is read once from the parts
// without a nil pointer, and Is and As answer for the original, skipping nil
// pointers (see tree). It has no Unwrap method, so no caller walks the
// original and reaches a nil pointer. It is not a *fencedError: requestError
// sends one of those as finished client text, and the text of this one is the
// handler's own and not yet fenced.
type inspectableError struct {
	tree

	text string
}

func (e *inspectableError) Error() string { return e.text }

// RefusalError is the server's own message to the client: a refusal, a bad
// argument, an unreachable upstream. [Fence.Middleware] passes its reason to
// the client unfenced, so it must be text the server wrote; a detail built with
// [RefuseWith] is fenced. Build it with [Refuse] or [RefuseWith].
type RefusalError struct {
	msg    string
	detail any
}

// Refuse returns a [*RefusalError] with msg. msg must be text the server wrote:
// never pass upstream text or an upstream error's Error text, because the
// middleware does not fence it. The error can be wrapped; the client sees only
// the refusal's own message, and the wrapper text stays on the server. To add
// upstream detail to the message, use [RefuseWith].
func Refuse(msg string) error { return &RefusalError{msg: msg} }

// RefuseWith returns a [*RefusalError] with a reason and upstream detail. The
// reason follows the rules of [Refuse]: text the server wrote, never upstream
// text. The detail is upstream data, such as the field errors an API response
// carried, and follows the rules of [Fence.ErrorResult]: do not pass a
// transport error, because a *url.Error prints the request URL.
//
// [Fence.Middleware] renders the error after the handler returns: the reason
// unfenced, followed by the detail inside the middleware's own fence, as
// [Fence.JSON] writes it. On tools/call that is two text items; on every other
// method it is one message, the reason, a line break and the fenced detail. The
// detail is always fenced, including a string that already looks like a fence.
// Because it is marshaled then, the detail must not change after RefuseWith
// returns, and must marshal the same way each time.
//
// A nil detail is the same as [Refuse]; a typed nil pointer is not nil here and
// is fenced as null. If the detail cannot be marshaled, the
// client gets the reason alone, and the middleware joins the [*MarshalError]
// into the error it records for server-side logging. The error's Error method
// returns the reason only, so a server without the middleware sends no detail.
// The error can be wrapped, as one from Refuse can.
func RefuseWith(reason string, detail any) error {
	return &RefusalError{msg: reason, detail: detail}
}

// Error returns the reason given to [Refuse] or [RefuseWith], never the detail,
// or "<nil>" for a nil receiver.
func (e *RefusalError) Error() string {
	if e == nil {
		return "<nil>"
	}
	return e.msg
}
