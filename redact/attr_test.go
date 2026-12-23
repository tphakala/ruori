package redact_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"net/url"
	"runtime"
	"testing"
	"time"

	"github.com/tphakala/ruori/redact"
)

const secret = "hunter2"

type (
	plain struct {
		Name   string
		hidden string
		Err    error
		List   []string
	}
	named         []byte
	jsonBytes     []byte
	bytesError    []byte
	textBytes     []byte
	appendBytes   []byte
	jsonError     struct{ s string }
	textError     struct{ s string }
	formatted     struct{ s string }
	badText       struct{ s string }
	badJSON       struct{ s string }
	panicking     struct{ s string }
	panickingText struct{ s string }
	appender      struct{ s string }
	bothError     struct{ jsonError }
	valuer        struct{ s string }
	wordValuer    struct{ s string }
	nilError      struct{ s string }
	counting      struct{ calls *int }
)

func (b jsonBytes) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{"body": string(b)})
}
func (bytesError) Error() string                 { return "status 401" }
func (b textBytes) MarshalText() ([]byte, error) { return []byte("text of " + string(b)), nil }
func (b appendBytes) AppendText(d []byte) ([]byte, error) {
	return append(d, "appended "+string(b)...), nil
}
func (e jsonError) Error() string                      { return "json " + e.s }
func (e jsonError) MarshalJSON() ([]byte, error)       { return json.Marshal(map[string]string{e.s: e.s}) }
func (e textError) Error() string                      { return "text " + e.s }
func (e textError) MarshalText() ([]byte, error)       { return []byte("marshaled " + e.s), nil }
func (e appender) AppendText(b []byte) ([]byte, error) { return append(b, "appended "+e.s...), nil }
func (e bothError) MarshalText() ([]byte, error)       { return []byte("marshaled " + e.s), nil }
func (e formatted) Error() string                      { return e.s }
func (e formatted) Format(f fmt.State, _ rune)         { _, _ = io.WriteString(f, "stack of "+e.s) }
func (e badText) MarshalText() ([]byte, error)         { return nil, errors.New("no text for " + e.s) }

func (e badJSON) MarshalJSON() ([]byte, error)       { return nil, errors.New("no JSON for " + e.s) }
func (e panicking) Error() string                    { panic("no error for " + e.s) }
func (e panickingText) MarshalText() ([]byte, error) { panic("no text for " + e.s) }
func (e valuer) LogValue() slog.Value {
	return slog.GroupValue(slog.String(e.s, e.s), slog.Any("err", errors.New(e.s)))
}
func (e wordValuer) LogValue() slog.Value { return slog.StringValue(e.s) }

func (e *nilError) Error() string {
	if e == nil {
		panic("nil receiver")
	}
	return e.s
}

func (c counting) String() string {
	*c.calls++
	return ""
}

func (c counting) MarshalText() ([]byte, error) {
	*c.calls++
	return nil, nil
}

// TestReplaceAttrKeepsTheFormat writes each value twice: with the secret through
// ReplaceAttr, and with the placeholder in its place without it.
func TestReplaceAttrKeepsTheFormat(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 23, 1, 2, 3, 0, time.UTC)
	values := map[string]func(s string) any{
		"string":              func(s string) any { return "<a> & " + s },
		"numbers":             func(string) any { return []any{1, 2.5, true} },
		"time":                func(string) any { return at },
		"pointer to a time":   func(string) any { return &at },
		"duration":            func(string) any { return time.Second },
		"address":             func(string) any { return netip.MustParseAddr("192.0.2.1") },
		"nil":                 func(string) any { return nil },
		"nil pointer":         func(string) any { return (*nilError)(nil) },
		"error":               func(s string) any { return fmt.Errorf("get <a> & b: %w", errors.New(s)) },
		"awkward error":       func(s string) any { return errors.New("\"\\\x00\b\f\n\x1f\x7f\u2028\ufffd\xff<&> " + s) },
		"error with a path":   func(s string) any { return errors.New(`C:\bin\foo ` + s) },
		"error with JSON":     func(s string) any { return jsonError{s} },
		"error with text":     func(s string) any { return textError{s} },
		"error with both":     func(s string) any { return bothError{jsonError{s}} },
		"AppendText":          func(s string) any { return appender{s} },
		"error with a Format": func(s string) any { return formatted{s} },
		"error that panics":   func(s string) any { return panicking{s} },
		"text that panics":    func(s string) any { return panickingText{s} },
		"text that fails":     func(s string) any { return badText{s} },
		"JSON that fails":     func(s string) any { return badJSON{s} },
		"no JSON":             func(string) any { return 1 + 2i },
		"struct":              func(s string) any { return plain{"<&>", s, errors.New(s), []string{s, "a b"}} },
		"pointer to a struct": func(s string) any { return &plain{Name: s, hidden: s} },
		"map":                 func(s string) any { return map[string]any{s: []any{s, 1}} },
		"bytes":               func(s string) any { return []byte("a " + s) },
		"named bytes":         func(s string) any { return named("a" + s) },
		"nil bytes":           func(string) any { return []byte(nil) },
		"bytes with text":     func(s string) any { return textBytes("a " + s) },
		"bytes with append":   func(s string) any { return appendBytes("a " + s) },
		"bytes with JSON":     func(s string) any { return jsonBytes("a " + s) },
		"bytes with an error": func(s string) any { return bytesError("a " + s) },
		"raw JSON":            func(s string) any { return json.RawMessage(`{"a":"` + s + `"}`) },
		"URL":                 func(s string) any { return &url.URL{Scheme: "https", Host: "example.com", Opaque: s} },
		"source":              func(s string) any { return &slog.Source{Function: s, File: s, Line: 3} },
		"LogValuer":           func(s string) any { return valuer{s} },
		"group":               func(s string) any { return slog.GroupValue(slog.Any("v", valuer{s}), slog.Group("empty")) },
	}
	write := func(h slog.Handler, s string, v any) {
		var pc [1]uintptr
		runtime.Callers(1, pc[:])
		rec := slog.NewRecord(at, slog.LevelInfo, "message "+s, pc[0])
		rec.AddAttrs(slog.String("key "+s, s), slog.Any("v", v), slog.Group("in", slog.Any("v", v)), slog.Attr{})
		for _, h := range []slog.Handler{h, h.WithAttrs([]slog.Attr{slog.Any("with", v)}).WithGroup("group")} {
			if err := h.Handle(t.Context(), rec); err != nil {
				t.Error(err)
			}
		}
	}
	handlers := map[string]func(io.Writer, *slog.HandlerOptions) slog.Handler{
		"JSON": func(w io.Writer, o *slog.HandlerOptions) slog.Handler { return slog.NewJSONHandler(w, o) },
		"text": func(w io.Writer, o *slog.HandlerOptions) slog.Handler { return slog.NewTextHandler(w, o) },
	}
	for name, build := range values {
		for kind, handler := range handlers {
			var got, want bytes.Buffer
			write(handler(&got, &slog.HandlerOptions{AddSource: true, ReplaceAttr: redact.New(secret).ReplaceAttr}), secret, build(secret))
			write(handler(&want, &slog.HandlerOptions{AddSource: true}), "[REDACTED]", build("[REDACTED]"))
			if got.String() != want.String() {
				t.Errorf("%s, %s handler:\n got %s\nwant %s", name, kind, &got, &want)
			}
		}
	}
}

// What a handler cannot see in its output: the values that come back as they
// are, a value that is not rendered before a handler asks, and a LogValuer that
// another function passes on.
func TestReplaceAttr(t *testing.T) {
	t.Parallel()
	r := redact.New("1", "true", "WARN", secret)
	for _, v := range []any{1, uint(1), 1.5, slog.LevelWarn, true, time.Date(2001, 1, 1, 1, 1, 1, 0, time.UTC), time.Second, nil, (*nilError)(nil)} {
		if got := r.ReplaceAttr(nil, slog.Any("k", v)).Value; !got.Equal(slog.AnyValue(v)) {
			t.Errorf("ReplaceAttr(%T) = %v", v, got)
		}
	}
	calls := 0
	r.ReplaceAttr(nil, slog.Any("k", counting{&calls}))
	if calls != 0 {
		t.Errorf("ReplaceAttr called a method of the value %d times", calls)
	}
	if got := r.ReplaceAttr(nil, slog.Any("k", wordValuer{secret})).Value.String(); got != "[REDACTED]" {
		t.Errorf("a LogValuer came back as %q", got)
	}
}
