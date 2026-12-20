package fence

import (
	"iter"
	"reflect"
	"strings"
)

// chain yields err and the errors in its tree, depth first and pre-order: the
// order errors.Is and errors.As visit them (errors/wrap.go, Go 1.27.5). It
// leaves out a nil error and a nil pointer, together with everything the
// pointer would unwrap to: a nil pointer is no error to match, and its methods
// may dereference it.
func chain(err error) iter.Seq[error] {
	return func(yield func(error) bool) { walk(err, yield) }
}

// walk yields err and its tree for chain; it returns false once yield does.
func walk(err error, yield func(error) bool) bool {
	for err != nil && !isNilPointer(err) {
		if !yield(err) {
			return false
		}
		if u, ok := err.(interface{ Unwrap() error }); ok {
			err = u.Unwrap()
			continue
		}
		if u, ok := err.(interface{ Unwrap() []error }); ok {
			for _, e := range u.Unwrap() {
				if !walk(e, yield) {
					return false
				}
			}
		}
		return true
	}
	return true
}

// isNilPointer reports whether v holds a nil pointer.
func isNilPointer(v any) bool {
	rv := reflect.ValueOf(v)
	return rv.Kind() == reflect.Pointer && rv.IsNil()
}

// isNilTarget reports whether dst, the value an As method set, is a nil pointer
// or interface, or an interface that holds a nil pointer: the caller would call
// a method of it.
func isNilTarget(dst reflect.Value) bool {
	switch dst.Kind() {
	case reflect.Pointer:
		return dst.IsNil()
	case reflect.Interface:
		return dst.IsNil() || isNilPointer(dst.Interface())
	default:
		return false
	}
}

// assign sets *target to the first error in err's chain that target can hold,
// or that an As method sets it to, as errors.As does, and reports whether it
// found one. An As method that sets a nil pointer, a nil interface or an
// interface that holds a nil pointer does not count. As for errors.As, target
// must be a non-nil pointer.
func assign(err error, target any) bool {
	dst := reflect.ValueOf(target).Elem()
	for e := range chain(err) {
		if reflect.TypeOf(e).AssignableTo(dst.Type()) {
			dst.Set(reflect.ValueOf(e))
			return true
		}
		if x, ok := e.(interface{ As(any) bool }); ok && x.As(target) {
			if !isNilTarget(dst) {
				return true
			}
			dst.SetZero()
		}
	}
	return false
}

// find returns the first error in err's chain that is a T, skipping nil
// pointers; see assign.
func find[T error](err error) (T, bool) {
	var t T
	ok := assign(err, &t)
	return t, ok
}

// tree is an error tree that answers errors.Is and errors.As for an error
// that has no Unwrap method of its own. Both skip nil pointers, as chain does,
// and call no method of one. The Is and As methods are the only place the
// comparison of two errors is allowed, so it lives here and not in a function.
type tree struct{ err error }

// Is reports whether target equals a non-nil error in the tree, or one of them
// says it matches target, as errors.Is does. errors.Is does not call Is with a
// nil target.
func (t tree) Is(target error) bool {
	canEqual := reflect.TypeOf(target).Comparable()
	for x := range chain(t.err) {
		if canEqual && x == target {
			return true
		}
		if m, ok := x.(interface{ Is(error) bool }); ok && m.Is(target) {
			return true
		}
	}
	return false
}

// As finds the first error in the tree that target can hold; see assign.
func (t tree) As(target any) bool { return assign(t.err, target) }

// nilFreeParts walks err's tree once, in the order walk does (Unwrap() error,
// or Unwrap() []error only without it), calling Unwrap once per node and no
// other method of a nil pointer. It reports whether the tree holds a nil
// pointer. When it does, parts are the maximal subtrees without one, in order:
// the errors whose own text is safe to read. When it does not, parts is nil and
// nothing was allocated beyond the walk. A nil error is not a part, and a nil
// interface in a list is no nil pointer.
func nilFreeParts(err error) (hasNil bool, parts []error) {
	switch {
	case err == nil:
		return false, nil
	case isNilPointer(err):
		return true, nil
	}
	if u, ok := err.(interface{ Unwrap() error }); ok {
		return nilFreeParts(u.Unwrap())
	}
	u, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return false, nil
	}
	kids := u.Unwrap()
	for i, kid := range kids {
		h, p := nilFreeParts(kid)
		if !h {
			continue
		}
		// The first nil pointer: the nil-free children before it become parts
		// now, and every later child is added as the loop reaches it.
		for _, before := range kids[:i] {
			if before != nil {
				parts = append(parts, before)
			}
		}
		parts = append(parts, p...)
		for _, after := range kids[i+1:] {
			h, p := nilFreeParts(after)
			switch {
			case h:
				parts = append(parts, p...)
			case after != nil:
				parts = append(parts, after)
			}
		}
		return true, parts
	}
	return false, nil
}

// readParts returns the Error text of each part, which holds no nil pointer,
// joined with a line break in order as errors.Join does, and whether it read
// any. A part whose Error method panics counts as not read, and a part with
// empty text counts as read.
func readParts(parts []error) (text string, read bool) {
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		if t, ok := errorString(part); ok {
			texts = append(texts, t)
		}
	}
	return strings.Join(texts, "\n"), len(texts) > 0
}
