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
// builds one for a handler error whose Error method panicked, when it is the
// first to read the text: go-sdk reads a typed handler's error text itself,
// before the middleware runs. Unwrap returns the
// underlying error for server-side logging only.
type MarshalError struct {
	// Type is the Go type of the value, as printed by %T.
	Type string
	err  error
}

// Error returns "fence: cannot marshal <Type>".
func (e *MarshalError) Error() string { return "fence: cannot marshal " + e.Type }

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
// argument, an unreachable upstream. [Fence.Middleware] passes its text to the
// client unfenced, so it must be text the server wrote. Build it with [Refuse].
type RefusalError struct{ msg string }

// Refuse returns a [*RefusalError] with msg. msg must be text the server wrote:
// never pass upstream text or an upstream error's Error text, because the
// middleware does not fence it. The error can be wrapped; the client sees only
// the refusal's own message, and the wrapper text stays on the server.
func Refuse(msg string) error { return &RefusalError{msg: msg} }

// Error returns the message given to [Refuse].
func (e *RefusalError) Error() string { return e.msg }
