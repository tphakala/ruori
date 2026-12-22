package policy

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Policy says which tools are exposed. See the package documentation and
// docs/design/policy.md for the decision order.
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
}

// Validate reports every problem in the policy, joined: a nil policy, no
// classes, a nil, invalid or foreign class (see [Check]), an empty entry in a
// list, a name in both Allow and Deny, and a class name used with two different
// definitions (base or required hints). A policy that exposes no tools is
// valid.
func (p *Policy) Validate() error {
	if p == nil {
		return errors.New("policy: nil policy")
	}
	var errs []error
	errs = append(errs, validateClasses(p.Classes)...)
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

func validateClasses(classes []Class) []error {
	if len(classes) == 0 {
		return []error{errors.New("policy: no classes")}
	}
	var errs []error
	defined := make(map[string]Class, len(classes))
	for _, c := range classes {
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
// "classes=read,write toolsets=all allow=all deny=x". A nil policy is "<nil>".
func (p *Policy) String() string {
	if p == nil {
		return nilText
	}
	names := make([]string, len(p.Classes))
	for i, c := range p.Classes {
		switch c.(type) {
		case nil:
			names[i] = nilText
		case Base, customClass:
			names[i] = c.Name()
		default:
			names[i] = fmt.Sprintf("<%T>", c)
		}
	}
	return "classes=" + listOr(names, "none") +
		" toolsets=" + listOr(p.Toolsets, "all") +
		" allow=" + listOr(p.Allow, "all") +
		" deny=" + listOr(p.Deny, "none")
}

func listOr(items []string, empty string) string {
	if len(items) == 0 {
		return empty
	}
	return strings.Join(items, ",")
}

// setOf returns the set of the items.
func setOf(items []string) map[string]bool {
	set := make(map[string]bool, len(items))
	for _, s := range items {
		set[s] = true
	}
	return set
}

// nilText is how a nil value prints.
const nilText = "<nil>"
