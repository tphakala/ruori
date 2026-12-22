package policy

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Policy says which tools are exposed, and which of them ask the user before they
// run. See the package documentation and docs/design/policy.md for the decision
// order.
type Policy struct {
	// Classes are the enabled classes. A class is enabled by identity: a
	// custom class is enabled only when it is listed. Required.
	Classes []Class
	// Toolsets selects toolsets by name. Empty selects every toolset. Tools
	// registered on the root registrar belong to no toolset and are always
	// selected.
	Toolsets []string
	// Allow, when not empty, exposes only the named tools.
	Allow []string
	// Deny hides the named tools. It applies after Allow.
	Deny []string
	// Confirm lists the classes whose tools run only after the user has agreed
	// to the call in a form the client shows. A built-in class covers every
	// [Custom] class on it too, so Delete covers Custom("purge", Delete); a
	// custom class covers itself. A class that is not in Classes is no error.
	// Empty asks about no call. A client that cannot show a form cannot run
	// these tools; see [ErrNotConfirmed].
	Confirm []Class
}

// Validate reports every problem in the policy, joined: a nil policy, no
// classes, a nil, invalid or foreign class (see [Check]), an empty entry in a
// list, a name in both Allow and Deny, and a class name used with two different
// definitions (base or required hints), in Classes, in Confirm or across the
// two. A policy that exposes no tools is valid, and so is an empty Confirm.
func (p *Policy) Validate() error {
	if p == nil {
		return errors.New("policy: nil policy")
	}
	errs := validateClasses(p.Classes, p.Confirm)
	for _, l := range []struct {
		name  string
		items []string
	}{{"toolsets", p.Toolsets}, {"allow", p.Allow}, {"deny", p.Deny}} {
		if slices.Contains(l.items, "") {
			errs = append(errs, fmt.Errorf("policy: empty entry in %s", l.name))
		}
	}
	denied := setOf(p.Deny)
	for _, name := range p.Allow {
		if denied[name] {
			errs = append(errs, fmt.Errorf("policy: %q is in both allow and deny", name))
			delete(denied, name)
		}
	}
	return errors.Join(errs...)
}

func validateClasses(classes, confirm []Class) []error {
	var errs []error
	if len(classes) == 0 {
		errs = append(errs, errors.New("policy: no classes"))
	}
	defined := make(map[string]Class, len(classes)+len(confirm))
	for _, c := range slices.Concat(classes, confirm) {
		if err := checkClass(c); err != nil {
			errs = append(errs, err)
			continue
		}
		if prev, ok := defined[c.Name()]; ok && prev != c {
			errs = append(errs, fmt.Errorf("policy: class %s has two definitions: %s, and %s", c.Name(), definition(prev), definition(c)))
		}
		defined[c.Name()] = c
	}
	return errs
}

// String describes the policy for a startup log, for example
// "classes=read,write toolsets=all allow=all deny=x confirm=none". A nil policy
// is "<nil>".
func (p *Policy) String() string {
	if p == nil {
		return nilText
	}
	return "classes=" + listOr(classNames(p.Classes), "none") +
		" toolsets=" + listOr(p.Toolsets, "all") +
		" allow=" + listOr(p.Allow, "all") +
		" deny=" + listOr(p.Deny, "none") +
		" confirm=" + listOr(classNames(p.Confirm), "none")
}

// classNames returns the names of the classes for [Policy.String], which also
// prints a policy that is not valid.
func classNames(classes []Class) []string {
	names := make([]string, len(classes))
	for i, c := range classes {
		switch c.(type) {
		case nil:
			names[i] = nilText
		case Base, customClass:
			names[i] = c.Name()
		default:
			names[i] = fmt.Sprintf("<%T>", c)
		}
	}
	return names
}

func listOr(items []string, empty string) string {
	if len(items) == 0 {
		return empty
	}
	return strings.Join(items, ",")
}

// setOf returns the set of the items.
func setOf[T comparable](items []T) map[T]bool {
	set := make(map[T]bool, len(items))
	for _, item := range items {
		set[item] = true
	}
	return set
}

// nilText is how a nil value prints.
const nilText = "<nil>"
