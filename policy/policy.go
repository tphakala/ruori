package policy

import (
	"errors"
	"fmt"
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

// Validate reports every problem in the policy, joined, and an error for a nil
// policy: no classes, a nil or
// invalid class, an empty entry in a list, a name in both Allow and Deny, and
// a class name used with two different bases. A policy that exposes no tools
// is valid.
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
		if slicesContainEmpty(l.items) {
			errs = append(errs, fmt.Errorf("policy: empty entry in %s", l.name))
		}
	}
	denied := make(map[string]bool, len(p.Deny))
	for _, name := range p.Deny {
		denied[name] = true
	}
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
	bases := make(map[string]Base, len(classes))
	for _, c := range classes {
		switch {
		case c == nil:
			errs = append(errs, errors.New("policy: nil class"))
		case !c.Base().valid():
			errs = append(errs, fmt.Errorf("policy: invalid class %s", c.Name()))
		default:
			if prev, ok := bases[c.Name()]; ok && prev != c.Base() {
				errs = append(errs, fmt.Errorf("policy: class %s used with bases %s and %s", c.Name(), prev, c.Base()))
			}
			bases[c.Name()] = c.Base()
		}
	}
	return errs
}

func slicesContainEmpty(items []string) bool {
	for _, s := range items {
		if s == "" {
			return true
		}
	}
	return false
}

// String describes the policy for a startup log, for example
// "classes=read,write toolsets=all allow=all deny=x". A nil policy is "<nil>".
func (p *Policy) String() string {
	if p == nil {
		return "<nil>"
	}
	names := make([]string, len(p.Classes))
	for i, c := range p.Classes {
		if c == nil {
			names[i] = "<nil>"
			continue
		}
		names[i] = c.Name()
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
