package policy_test

import (
	"strings"
	"testing"

	"github.com/tphakala/ruori/policy"
)

func TestPolicyValidate(t *testing.T) {
	t.Parallel()
	operate := policy.Custom("operate", policy.Write)
	read := []policy.Class{policy.Read}
	cases := []struct {
		name    string
		p       policy.Policy
		wantErr string // empty means valid
	}{
		{"read only", policy.Policy{Classes: read}, ""},
		{"custom class", policy.Policy{Classes: []policy.Class{policy.Read, operate}}, ""},
		{"same custom class twice", policy.Policy{Classes: []policy.Class{operate, operate}}, ""},
		{"every list set", policy.Policy{Classes: read, Toolsets: []string{"a"}, Allow: []string{"x"}, Deny: []string{"y"}}, ""},
		{"no classes", policy.Policy{}, "no classes"},
		{"empty classes", policy.Policy{Classes: []policy.Class{}}, "no classes"},
		{"nil class", policy.Policy{Classes: []policy.Class{policy.Read, nil}}, "nil class"},
		{"invalid base", policy.Policy{Classes: []policy.Class{policy.Base(invalidBase)}}, "invalid class"},
		{"empty toolset", policy.Policy{Classes: read, Toolsets: []string{"a", ""}}, "toolsets"},
		{"empty allow", policy.Policy{Classes: read, Allow: []string{""}}, "allow"},
		{"empty deny", policy.Policy{Classes: read, Deny: []string{""}}, "deny"},
		{"in allow and deny", policy.Policy{Classes: read, Allow: []string{"a", "x"}, Deny: []string{"x"}}, `"x"`},
		{"one name with two bases", policy.Policy{Classes: []policy.Class{operate, policy.Custom("operate", policy.Delete)}}, "operate"},
		{"confirm a class that is not enabled", policy.Policy{Classes: read, Confirm: []policy.Class{policy.Delete}}, ""},
		{"nil class in confirm", policy.Policy{Classes: read, Confirm: []policy.Class{nil}}, "nil class"},
		{"one name with two bases across classes and confirm", policy.Policy{
			Classes: []policy.Class{operate}, Confirm: []policy.Class{policy.Custom("operate", policy.Delete)},
		}, "class operate has two definitions"},
		{
			"one name with two sets of hints",
			policy.Policy{Classes: []policy.Class{policy.Custom("operate", policy.Write, policy.NonDestructive), operate}},
			"policy: class operate has two definitions: base write with DestructiveHint false, and base write",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.p.Validate()
			switch {
			case tc.wantErr == "" && err != nil:
				t.Errorf("Validate = %v, want nil", err)
			case tc.wantErr != "" && err == nil:
				t.Errorf("Validate = nil, want an error containing %q", tc.wantErr)
			case tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr):
				t.Errorf("Validate = %q, want it to contain %q", err, tc.wantErr)
			}
		})
	}

	t.Run("nil policy", func(t *testing.T) {
		t.Parallel()
		if err := (*policy.Policy)(nil).Validate(); err == nil {
			t.Error("Validate on a nil policy = nil")
		}
	})

	t.Run("every problem is reported", func(t *testing.T) {
		t.Parallel()
		p := policy.Policy{Allow: []string{"a", ""}, Deny: []string{"a"}}
		err := p.Validate()
		if err == nil {
			t.Fatal("Validate = nil")
		}
		for _, want := range []string{"no classes", "allow", `"a"`} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("Validate = %q, missing %q", err, want)
			}
		}
	})
}

func TestPolicyString(t *testing.T) {
	t.Parallel()
	operate := policy.Custom("operate", policy.Write)
	cases := []struct {
		p    policy.Policy
		want string
	}{
		{
			policy.Policy{Classes: []policy.Class{policy.Read, policy.Write}, Deny: []string{"x"}, Confirm: []policy.Class{policy.Delete, operate}},
			"classes=read,write toolsets=all allow=all deny=x confirm=delete,operate",
		},
		{
			policy.Policy{Classes: []policy.Class{policy.Read, operate}, Toolsets: []string{"ipam", "dns"}, Allow: []string{"a", "b"}},
			"classes=read,operate toolsets=ipam,dns allow=a,b deny=none confirm=none",
		},
		{policy.Policy{}, "classes=none toolsets=all allow=all deny=none confirm=none"},
		{policy.Policy{Classes: []policy.Class{nil}}, "classes=<nil> toolsets=all allow=all deny=none confirm=none"},
	}
	for _, tc := range cases {
		if got := tc.p.String(); got != tc.want {
			t.Errorf("String() = %q, want %q", got, tc.want)
		}
	}
	if got := (*policy.Policy)(nil).String(); got != "<nil>" {
		t.Errorf("String() on a nil policy = %q", got)
	}
}
