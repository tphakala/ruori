package redact

import (
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"

	"github.com/tphakala/ruori/internal/jsonstr"
)

// ReplaceAttr redacts the key and the value of a log attribute. It is made for
// the ReplaceAttr field of [slog.HandlerOptions]. The handlers of log/slog call
// it for every attribute that is not a group, the message included, before they
// encode it, so what they write keeps its format.
//
// Numbers, a [slog.Level] among them, bools, times, durations, nil and nil
// pointers come back as they are, a *slog.Source as a redacted one, and a byte
// slice that is no error and has no method for JSON or text as itself or as
// redacted bytes. Every other value that is no string or group comes back in a
// wrapper, which writes what the value would, redacted, when the handler asks for
// it. A server with a ReplaceAttr of its own therefore calls this one last:
//
//	ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
//		// what the server does with a
//		return secrets.ReplaceAttr(groups, a)
//	}
//
// The name of a group does not reach it: the key of a [slog.Group] or of a value
// that resolves to a group, and the name given to [slog.Logger.WithGroup]. So a
// group name has to be fixed text.
func (r *Redactor) ReplaceAttr(_ []string, a slog.Attr) slog.Attr {
	v := a.Value.Resolve() // a caller other than a handler can pass a LogValuer
	switch v.Kind() {
	case slog.KindString:
		v = slog.StringValue(r.Redact(v.String()))
	case slog.KindAny:
		v = r.replaceAny(v)
	default: // a number, a bool, a time or a duration, or a group, whose members the handler passes one by one
	}
	return slog.Attr{Key: r.Redact(a.Key), Value: v}
}

func (r *Redactor) replaceAny(v slog.Value) slog.Value {
	x := v.Any()
	rv := reflect.ValueOf(x)
	if x == nil || rv.Kind() == reflect.Pointer && rv.IsNil() {
		return v
	}
	switch x := x.(type) {
	case slog.Level: // a number with a fixed name, on every record
		return v
	case *slog.Source: // the handlers know it by its type
		return slog.AnyValue(&slog.Source{Function: r.Redact(x.Function), File: r.Redact(x.File), Line: x.Line})
	case error, json.Marshaler, encoding.TextMarshaler, encoding.TextAppender:
	default:
		if b, ok := byteSlice(x); ok {
			// TextHandler writes the bytes as text and JSONHandler in base64.
			if clean := r.Redact(string(b)); clean != string(b) {
				return slog.AnyValue([]byte(clean))
			}
			return v // as it is, so that a nil slice stays one
		}
	}
	return slog.AnyValue(written{r, func() any { return x }})
}

// byteSlice returns the bytes of x when x is a slice of bytes, named or not.
func byteSlice(x any) ([]byte, bool) {
	rv := reflect.ValueOf(x)
	if rv.Kind() != reflect.Slice || rv.Type().Elem().Kind() != reflect.Uint8 {
		return nil, false
	}
	return rv.Bytes(), true
}

// written is a value that writes itself redacted, as JSONHandler and TextHandler
// write it. The value is behind a function, so that printing a written does not
// show it.
type written struct {
	r     *Redactor
	value func() any
}

// encoding/json writes a backspace and a form feed as \b and \f, and JSONHandler,
// in a string of its own, as \u0008 and \u000c (appendEscapedJSONString,
// log/slog/json_handler.go:185, Go 1.27.5). asJSONHandler turns the first into
// the second.
var asJSONHandler = strings.NewReplacer(`\\`, `\\`, `\b`, `\u0008`, `\f`, `\u000c`)

// MarshalJSON returns what JSONHandler writes for the value, with every string
// in it redacted: the text of an error that is no json.Marshaler, and the JSON
// of any other value (log/slog/json_handler.go:128, Go 1.27.5).
func (w written) MarshalJSON() ([]byte, error) {
	var b []byte
	text := w.guard(func() string {
		v := w.value()
		err, isError := v.(error)
		if _, isJSON := v.(json.Marshaler); isError && !isJSON {
			return err.Error()
		}
		out, encodeErr := encode(v, false)
		if encodeErr != nil {
			// The text JSONHandler writes. Returned as an error it would get the
			// name of the wrapper in front.
			return fmt.Sprintf("!ERROR:%v", encodeErr)
		}
		b = out
		return ""
	})
	if b == nil {
		quoted, err := encode(text, false)
		return []byte(asJSONHandler.Replace(string(quoted))), err
	}
	return jsonstr.Map(b, w.r.Redact), nil
}

// MarshalText returns what TextHandler writes for the value, redacted: what
// AppendText or MarshalText gives, the bytes of a byte slice, and otherwise the
// value printed with %+v (log/slog/text_handler.go:102, Go 1.27.5).
func (w written) MarshalText() ([]byte, error) {
	failed := false
	text := w.guard(func() string {
		var b []byte
		var err error
		switch v := w.value().(type) {
		case encoding.TextAppender:
			b, err = v.AppendText(nil)
		case encoding.TextMarshaler:
			b, err = v.MarshalText()
		default:
			if raw, ok := byteSlice(v); ok {
				return string(raw)
			}
			return fmt.Sprintf("%+v", v)
		}
		if err != nil {
			failed = true
			return fmt.Sprint(err)
		}
		return string(b)
	})
	if failed {
		return nil, errors.New(text)
	}
	return []byte(text), nil
}

// guard returns the redacted text of fn. When fn panics it is the text the
// handlers of log/slog write then, because they would write the panic as it is.
func (w written) guard(fn func() string) (text string) {
	defer func() {
		if p := recover(); p != nil {
			text = w.r.Redact(fmt.Sprintf("!PANIC: %v", p))
		}
	}()
	return w.r.Redact(fn())
}
