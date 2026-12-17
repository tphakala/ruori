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

// MarshalError reports a value that json.Marshal rejected. Its Error text names
// only the Go type, never the value or the cause, because the cause can quote
// the rejected value (a json.Number holding text, for one), and an error
// returned from a tool handler reaches the client unfenced. Unwrap returns the
// underlying error for server-side logging only.
type MarshalError struct {
	// Type is the Go type of the value, as printed by %T.
	Type string
	err  error
}

// Error returns "fence: cannot marshal <Type>".
func (e *MarshalError) Error() string { return "fence: cannot marshal " + e.Type }

// Unwrap returns the underlying json.Marshal error. Log it; never return its
// text to a client.
func (e *MarshalError) Unwrap() error { return e.err }

// Is reports whether target is [ErrMarshal].
func (*MarshalError) Is(target error) bool { return target == ErrMarshal }
