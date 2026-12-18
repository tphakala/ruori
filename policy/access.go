package policy

import (
	"fmt"
	"strconv"
	"strings"
)

// Access is a named level over the built-in classes. The zero value is
// invalid, which lets [ResolveAccess] tell an unset level from a set one.
type Access uint8

// The access levels, each a superset of the one before.
const (
	// AccessRead enables [Read].
	AccessRead Access = iota + 1
	// AccessWrite enables [Read] and [Write].
	AccessWrite
	// AccessFull enables [Read], [Write] and [Delete].
	AccessFull
)

var accessLevels = [...]Access{AccessRead, AccessWrite, AccessFull}

func (a Access) valid() bool { return a >= AccessRead && a <= AccessFull }

// String returns "read", "write" or "full", and "access(N)" for an invalid
// value.
func (a Access) String() string {
	switch a {
	case AccessRead:
		return "read"
	case AccessWrite:
		return "write"
	case AccessFull:
		return "full"
	default:
		return "access(" + strconv.Itoa(int(a)) + ")"
	}
}

// ParseAccess returns the level named s, ignoring case and surrounding space.
func ParseAccess(s string) (Access, error) {
	name := strings.ToLower(strings.TrimSpace(s))
	for _, a := range accessLevels {
		if name == a.String() {
			return a, nil
		}
	}
	return 0, fmt.Errorf("policy: unknown access level %q, want read, write or full", s)
}

// Classes returns the built-in classes the level enables, in a new slice on
// every call, or nil for an invalid level. A custom class is never part of a
// level, so adding one changes what no level enables.
func (a Access) Classes() []Class {
	if !a.valid() {
		return nil
	}
	classes := make([]Class, 0, len(builtins))
	for _, b := range builtins[:a] {
		classes = append(classes, b)
	}
	return classes
}

// ResolveAccess maps a server's access setting and its legacy read-only flag
// onto one level. The result is level when it is set (the zero value means
// unset), else [AccessRead] when *readOnly is true, else def. A non-nil
// readOnly must agree with the result, that is *readOnly must equal
// (result == AccessRead), otherwise the two settings conflict and the result
// is an error. An invalid level or def is an error whether or not it would be
// the result, so a programmer error does not depend on the environment.
//
// def is the level of an environment that sets neither setting. A new server
// passes [AccessRead], so an unset environment exposes no write or delete tool;
// a server that already ran with every tool passes [AccessFull] to keep its
// deployments working, and logs the policy at startup so that default is
// visible.
func ResolveAccess(level Access, readOnly *bool, def Access) (Access, error) {
	if level != 0 && !level.valid() {
		return 0, fmt.Errorf("policy: invalid access level %s", level)
	}
	if !def.valid() {
		return 0, fmt.Errorf("policy: invalid default access level %s", def)
	}
	result := def
	switch {
	case level != 0:
		result = level
	case readOnly != nil && *readOnly:
		result = AccessRead
	}
	if readOnly != nil && *readOnly != (result == AccessRead) {
		return 0, fmt.Errorf("policy: access %s conflicts with read-only %t", result, *readOnly)
	}
	return result, nil
}
