package fence

import (
	"iter"
	"reflect"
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

// assign sets *target to the first error in err's chain that target can hold,
// or that an As method sets it to, as errors.As does, and reports whether it
// found one. An As method that sets a nil pointer or nil interface does not
// count. As for errors.As, target must be a non-nil pointer.
func assign(err error, target any) bool {
	dst := reflect.ValueOf(target).Elem()
	for e := range chain(err) {
		if reflect.TypeOf(e).AssignableTo(dst.Type()) {
			dst.Set(reflect.ValueOf(e))
			return true
		}
		if x, ok := e.(interface{ As(any) bool }); ok && x.As(target) {
			if k := dst.Kind(); (k != reflect.Pointer && k != reflect.Interface) || !dst.IsNil() {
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
