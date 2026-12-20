package fence

import "errors"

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
// returned from a handler reaches the client unfenced. [Fence.Middleware] also
// builds one for a handler error that is a nil pointer, without calling its
// Error method, and for one whose Error method panicked when it is the first to
// read the text: go-sdk reads a typed handler's error text itself, before the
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
// own error. Log it; never return its text to a client.
func (e *MarshalError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

// Is reports whether target is [ErrMarshal].
func (*MarshalError) Is(target error) bool { return target == ErrMarshal }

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
