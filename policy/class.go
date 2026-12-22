package policy

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Base is a built-in class. It fixes the annotation predicate that [Check]
// applies, and it is the base of every class made by [Custom].
type Base uint8

// The built-in classes. The zero Base is invalid.
const (
	// Read is for tools that do not change anything: ReadOnlyHint true and
	// DestructiveHint unset or false.
	Read Base = iota + 1
	// Write is for tools that change something: ReadOnlyHint false.
	Write
	// Delete is for tools that destroy something: ReadOnlyHint false and
	// DestructiveHint true.
	Delete
)

// builtins lists the built-in classes in access order.
var builtins = [...]Base{Read, Write, Delete}

// Name returns "read", "write" or "delete", and "base(N)" for an invalid
// value.
func (b Base) Name() string {
	switch b {
	case Read:
		return "read"
	case Write:
		return "write"
	case Delete:
		return "delete"
	default:
		return "base(" + strconv.Itoa(int(b)) + ")"
	}
}

// Base returns b, so a Base is its own class.
func (b Base) Base() Base { return b }

// String returns [Base.Name].
func (b Base) String() string { return b.Name() }

func (Base) isClass() {}

func (b Base) valid() bool { return b >= Read && b <= Delete }

// Class is a tool class: a built-in [Base] or a class made by [Custom]. The
// unexported method keeps other packages from implementing it, and a type that
// embeds Class to get around that is rejected by [Check] and [Policy.Validate]
// and skipped by [ParseClass].
//
// Two classes are equal when they compare equal with ==: the same built-in, or
// two custom classes with the same name, base and required hints.
type Class interface {
	// Name returns the class name used in policies and messages.
	Name() string
	// Base returns the built-in class whose annotation predicate applies.
	Base() Base
	isClass()
}

type customClass struct {
	name  string
	base  Base
	needs hintSet
}

func (c customClass) Name() string   { return c.name }
func (c customClass) Base() Base     { return c.base }
func (c customClass) String() string { return c.name }
func (customClass) isClass()         {}

// Custom returns a class named name that uses base's annotation predicate, for
// a scope that is not read, write or delete in itself (an "operate" class on
// [Write], for one). Each [Hint] in needs is one more thing [Check] requires of
// a tool in the class: for tools that write a file to a configured directory,
//
//	policy.Custom("local_file", policy.Write, policy.NonDestructive)
//
// refuses a tool that does not state DestructiveHint false. The order of needs
// does not matter.
//
// A policy enables the class only when the class itself is in
// [Policy.Classes]; no [Access] level does. Define a class once and use that
// value everywhere: one with the same name and another base or other needs is
// another class. [Policy.Validate] reports a mix within the policy, and
// [Registrar.Finish] one between a tool's class and the policy's.
// [Policy].Confirm is wider: a built-in class there covers the custom classes on
// it.
//
// Custom panics on a name outside [a-z][a-z0-9_-]*, on a built-in name, on an
// invalid base or hint, and on needs no annotations can meet: both values of one
// hint, [Destructive] on [Read], or [NonDestructive] on [Delete].
func Custom(name string, base Base, needs ...Hint) Class {
	if !validIdent(name) {
		panic(fmt.Sprintf("policy: Custom: invalid class name %q, want [a-z][a-z0-9_-]*", name))
	}
	for _, b := range builtins {
		if name == b.Name() {
			panic(fmt.Sprintf("policy: Custom: %q is a built-in class name", name))
		}
	}
	if !base.valid() {
		panic(fmt.Sprintf("policy: Custom: invalid base %s", base))
	}
	set, err := hintSetOf(base, needs)
	if err != nil {
		panic(fmt.Sprintf("policy: Custom: class %s: %v", name, err))
	}
	return customClass{name: name, base: base, needs: set}
}

// validIdent reports whether name matches [a-z][a-z0-9_-]*, the form of a class
// name and of a toolset name.
func validIdent(name string) bool {
	if name == "" || name[0] < 'a' || name[0] > 'z' {
		return false
	}
	for i := 1; i < len(name); i++ {
		ch := name[i]
		if (ch < 'a' || ch > 'z') && (ch < '0' || ch > '9') && ch != '_' && ch != '-' {
			return false
		}
	}
	return true
}

// checkClass reports why c is not a usable class: it is nil, it is neither a
// [Base] nor a class made by [Custom], or its base is invalid. It looks at the
// dynamic type first and prints only the type, because a type that embeds
// [Class] can hold a nil one.
func checkClass(c Class) error {
	switch c.(type) {
	case nil:
		return errors.New("policy: nil class")
	case Base, customClass:
	default:
		return fmt.Errorf("policy: class of type %T is not a built-in or Custom class", c)
	}
	if !c.Base().valid() {
		return fmt.Errorf("policy: invalid class %s", c.Name())
	}
	return nil
}

// ParseClass returns the class named s, ignoring case and surrounding space.
// It looks among the built-in classes and then among custom, which is the
// server's own vocabulary; nil and unusable entries (see [Check]) are skipped.
func ParseClass(s string, custom ...Class) (Class, error) {
	name := strings.ToLower(strings.TrimSpace(s))
	for _, b := range builtins {
		if name == b.Name() {
			return b, nil
		}
	}
	for _, c := range custom {
		if checkClass(c) == nil && name == c.Name() {
			return c, nil
		}
	}
	return nil, fmt.Errorf("policy: unknown class %q", s)
}

// Check reports whether annotations a fit class c's base:
//
//   - Read: ReadOnlyHint true, DestructiveHint unset or false.
//   - Write: ReadOnlyHint false, DestructiveHint any.
//   - Delete: ReadOnlyHint false, DestructiveHint set to true.
//
// A class made by [Custom] can require more hints, which are checked after its
// base.
//
// A nil class, a class that is neither a [Base] nor made by [Custom], an
// invalid base and nil annotations are errors. The class is
// declared by the caller, not inferred from the annotations, so one preset can
// fit more than one class: [AnnotateUpdate] and [AnnotateNonIdempotentUpdate]
// fit both Write and Delete. Write accepts DestructiveHint false, so a
// destructive tool declared as Write passes the check: the class declaration
// decides, and a consumer pins its naming rules (every "delete_" tool is a
// Delete tool) with [Registrar.ClassOf].
func Check(c Class, a *mcp.ToolAnnotations) error {
	if err := checkClass(c); err != nil {
		return err
	}
	if a == nil {
		return fmt.Errorf("policy: class %s: annotations are nil", c.Name())
	}
	destructive := isSet(a.DestructiveHint, true)
	switch c.Base() {
	case Read:
		if !a.ReadOnlyHint {
			return fmt.Errorf("policy: class %s needs ReadOnlyHint true", c.Name())
		}
		if destructive {
			return fmt.Errorf("policy: class %s needs DestructiveHint unset or false", c.Name())
		}
	case Write:
		if a.ReadOnlyHint {
			return fmt.Errorf("policy: class %s needs ReadOnlyHint false", c.Name())
		}
	case Delete:
		if a.ReadOnlyHint {
			return fmt.Errorf("policy: class %s needs ReadOnlyHint false", c.Name())
		}
		if !destructive {
			return fmt.Errorf("policy: class %s needs DestructiveHint true", c.Name())
		}
	}
	if cc, ok := c.(customClass); ok {
		for _, h := range cc.needs.all() {
			if !hintRules[h].met(a) {
				return fmt.Errorf("policy: class %s needs %s", c.Name(), h)
			}
		}
	}
	return nil
}
