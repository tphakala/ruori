package policy_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/policy"
)

func TestCheck(t *testing.T) {
	t.Parallel()
	operate := policy.Custom("operate", policy.Write)
	cases := []struct {
		name    string
		class   policy.Class
		ann     *mcp.ToolAnnotations
		wantErr string // empty means the check passes
	}{
		// The preset by base matrix.
		{"read with AnnotateRead", policy.Read, policy.AnnotateRead("t"), ""},
		{"write with AnnotateRead", policy.Write, policy.AnnotateRead("t"), "ReadOnlyHint"},
		{"delete with AnnotateRead", policy.Delete, policy.AnnotateRead("t"), "ReadOnlyHint"},
		{"read with AnnotateCreate", policy.Read, policy.AnnotateCreate("t"), "ReadOnlyHint"},
		{"write with AnnotateCreate", policy.Write, policy.AnnotateCreate("t"), ""},
		{"delete with AnnotateCreate", policy.Delete, policy.AnnotateCreate("t"), "DestructiveHint"},
		{"read with AnnotateUpdate", policy.Read, policy.AnnotateUpdate("t"), "ReadOnlyHint"},
		{"write with AnnotateUpdate", policy.Write, policy.AnnotateUpdate("t"), ""},
		// A class is declared, not inferred: the update preset also fits delete.
		{"delete with AnnotateUpdate", policy.Delete, policy.AnnotateUpdate("t"), ""},
		{"read with AnnotateDelete", policy.Read, policy.AnnotateDelete("t"), "ReadOnlyHint"},
		{"write with AnnotateDelete", policy.Write, policy.AnnotateDelete("t"), ""},
		{"delete with AnnotateDelete", policy.Delete, policy.AnnotateDelete("t"), ""},
		{"read with AnnotateIdempotentCreate", policy.Read, policy.AnnotateIdempotentCreate("t"), "ReadOnlyHint"},
		{"write with AnnotateIdempotentCreate", policy.Write, policy.AnnotateIdempotentCreate("t"), ""},
		{"delete with AnnotateIdempotentCreate", policy.Delete, policy.AnnotateIdempotentCreate("t"), "DestructiveHint"},
		{"custom write with AnnotateIdempotentCreate", operate, policy.AnnotateIdempotentCreate("t"), ""},
		{"read with AnnotateNonIdempotentUpdate", policy.Read, policy.AnnotateNonIdempotentUpdate("t"), "ReadOnlyHint"},
		{"write with AnnotateNonIdempotentUpdate", policy.Write, policy.AnnotateNonIdempotentUpdate("t"), ""},
		{"delete with AnnotateNonIdempotentUpdate", policy.Delete, policy.AnnotateNonIdempotentUpdate("t"), ""},
		{"custom write with AnnotateNonIdempotentUpdate", operate, policy.AnnotateNonIdempotentUpdate("t"), ""},
		// Hand-written annotations.
		{"read with explicit false DestructiveHint", policy.Read, &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: new(false)}, ""},
		{"read with DestructiveHint true", policy.Read, &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: new(true)}, "DestructiveHint"},
		{"write with ReadOnlyHint true", policy.Write, &mcp.ToolAnnotations{ReadOnlyHint: true}, "ReadOnlyHint"},
		{"write with nil DestructiveHint", policy.Write, &mcp.ToolAnnotations{}, ""},
		{"delete with nil DestructiveHint", policy.Delete, &mcp.ToolAnnotations{}, "DestructiveHint"},
		{"delete with false DestructiveHint", policy.Delete, &mcp.ToolAnnotations{DestructiveHint: new(false)}, "DestructiveHint"},
		{"delete with ReadOnlyHint true", policy.Delete, &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: new(true)}, "ReadOnlyHint"},
		// A custom class applies its base's predicate.
		{"custom write with AnnotateUpdate", operate, policy.AnnotateUpdate("t"), ""},
		{"custom write with AnnotateRead", operate, policy.AnnotateRead("t"), "ReadOnlyHint"},
		// Programmer errors.
		{"read with nil annotations", policy.Read, nil, "annotations"},
		{"write with nil annotations", policy.Write, nil, "annotations"},
		{"delete with nil annotations", policy.Delete, nil, "annotations"},
		{"custom with nil annotations", operate, nil, "annotations"},
		{"nil class", nil, policy.AnnotateRead("t"), "class"},
		{"base zero", policy.Base(0), policy.AnnotateRead("t"), "class"},
		{"base out of range", policy.Base(invalidBase), policy.AnnotateRead("t"), "class"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := policy.Check(tc.class, tc.ann)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Errorf("Check = %v, want nil", err)
			case tc.wantErr != "" && err == nil:
				t.Errorf("Check = nil, want an error containing %q", tc.wantErr)
			case tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr):
				t.Errorf("Check = %q, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}

func TestCheckRequiredHints(t *testing.T) {
	t.Parallel()
	needs := func(hints ...policy.Hint) []policy.Hint { return hints }
	cases := []struct {
		name    string
		base    policy.Base
		needs   []policy.Hint
		ann     *mcp.ToolAnnotations
		wantErr string // empty means the check passes
	}{
		{"non-destructive", policy.Write, needs(policy.NonDestructive), &mcp.ToolAnnotations{DestructiveHint: new(false)}, ""},
		{"non-destructive, true", policy.Write, needs(policy.NonDestructive), &mcp.ToolAnnotations{DestructiveHint: new(true)}, "DestructiveHint false"},
		{"non-destructive, unset", policy.Write, needs(policy.NonDestructive), &mcp.ToolAnnotations{}, "DestructiveHint false"},
		{"destructive", policy.Write, needs(policy.Destructive), &mcp.ToolAnnotations{DestructiveHint: new(true)}, ""},
		{"destructive, false", policy.Write, needs(policy.Destructive), &mcp.ToolAnnotations{DestructiveHint: new(false)}, "DestructiveHint true"},
		{"destructive, unset", policy.Write, needs(policy.Destructive), &mcp.ToolAnnotations{}, "DestructiveHint true"},
		{"idempotent", policy.Write, needs(policy.Idempotent), &mcp.ToolAnnotations{IdempotentHint: true}, ""},
		{"idempotent, unset", policy.Write, needs(policy.Idempotent), &mcp.ToolAnnotations{}, "IdempotentHint true"},
		{"non-idempotent", policy.Write, needs(policy.NonIdempotent), &mcp.ToolAnnotations{}, ""},
		{"non-idempotent, true", policy.Write, needs(policy.NonIdempotent), &mcp.ToolAnnotations{IdempotentHint: true}, "IdempotentHint false"},
		{"open world", policy.Write, needs(policy.OpenWorld), &mcp.ToolAnnotations{OpenWorldHint: new(true)}, ""},
		{"open world, false", policy.Write, needs(policy.OpenWorld), &mcp.ToolAnnotations{OpenWorldHint: new(false)}, "OpenWorldHint true"},
		{"open world, unset", policy.Write, needs(policy.OpenWorld), &mcp.ToolAnnotations{}, "OpenWorldHint true"},
		{"closed world", policy.Write, needs(policy.ClosedWorld), &mcp.ToolAnnotations{OpenWorldHint: new(false)}, ""},
		{"closed world, true", policy.Write, needs(policy.ClosedWorld), &mcp.ToolAnnotations{OpenWorldHint: new(true)}, "OpenWorldHint false"},
		{"closed world, unset", policy.Write, needs(policy.ClosedWorld), &mcp.ToolAnnotations{}, "OpenWorldHint false"},
		{
			"every hint of the idempotent create preset", policy.Write,
			needs(policy.NonDestructive, policy.Idempotent, policy.OpenWorld), policy.AnnotateIdempotentCreate("t"), "",
		},
		{
			"the second of two hints unmet", policy.Write,
			needs(policy.NonDestructive, policy.ClosedWorld), policy.AnnotateIdempotentCreate("t"), "OpenWorldHint false",
		},
		{"the base fails first", policy.Write, needs(policy.NonDestructive), policy.AnnotateRead("t"), "ReadOnlyHint"},
		// Allowed, though one asks for more than the base does and the other
		// for what the base asks already.
		{"non-destructive on read", policy.Read, needs(policy.NonDestructive), &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: new(false)}, ""},
		{"destructive on delete", policy.Delete, needs(policy.Destructive), policy.AnnotateDelete("t"), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := policy.Check(policy.Custom("local_file", tc.base, tc.needs...), tc.ann)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Errorf("Check = %v, want nil", err)
			case tc.wantErr != "" && err == nil:
				t.Errorf("Check = nil, want an error containing %q", tc.wantErr)
			case tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr):
				t.Errorf("Check = %q, want it to contain %q", err, tc.wantErr)
			}
		})
	}

	err := policy.Check(policy.Custom("local_file", policy.Write, policy.NonDestructive), policy.AnnotateUpdate("t"))
	if want := "policy: class local_file needs DestructiveHint false"; err == nil || err.Error() != want {
		t.Errorf("Check = %v, want %q", err, want)
	}
}

func TestHintString(t *testing.T) {
	t.Parallel()
	for hint, want := range map[policy.Hint]string{
		policy.NonDestructive:    "DestructiveHint false",
		policy.Destructive:       "DestructiveHint true",
		policy.Idempotent:        "IdempotentHint true",
		policy.NonIdempotent:     "IdempotentHint false",
		policy.OpenWorld:         "OpenWorldHint true",
		policy.ClosedWorld:       "OpenWorldHint false",
		policy.Hint(0):           "hint(0)",
		policy.Hint(invalidHint): "hint(7)",
	} {
		if got := hint.String(); got != want {
			t.Errorf("Hint(%d).String() = %q, want %q", uint8(hint), got, want)
		}
	}
}

func TestBase(t *testing.T) {
	t.Parallel()
	cases := []struct {
		base policy.Base
		name string
	}{
		{policy.Read, "read"},
		{policy.Write, "write"},
		{policy.Delete, "delete"},
		{policy.Base(0), "base(0)"},
		{policy.Base(invalidBase), "base(9)"},
	}
	for _, tc := range cases {
		if got := tc.base.Name(); got != tc.name {
			t.Errorf("Base(%d).Name() = %q, want %q", tc.base, got, tc.name)
		}
		if got := tc.base.String(); got != tc.name {
			t.Errorf("Base(%d).String() = %q, want %q", tc.base, got, tc.name)
		}
		if got := tc.base.Base(); got != tc.base {
			t.Errorf("Base(%d).Base() = %d", tc.base, got)
		}
	}
}

func TestCustom(t *testing.T) {
	t.Parallel()
	operate := policy.Custom("operate", policy.Write)
	if operate.Name() != "operate" || operate.Base() != policy.Write {
		t.Errorf("Custom(operate, Write) = %q on base %v", operate.Name(), operate.Base())
	}
	if s, ok := operate.(fmt.Stringer); !ok || s.String() != "operate" {
		t.Errorf("operate does not print as its name: %v", operate)
	}
	if policy.Custom("operate", policy.Write) != operate {
		t.Error("two Custom(operate, Write) values are not equal")
	}
	for _, other := range []policy.Class{
		policy.Custom("operate", policy.Delete),
		policy.Custom("apply", policy.Write),
		policy.Write,
	} {
		if other == operate {
			t.Errorf("%v (base %v) equals operate", other.Name(), other.Base())
		}
	}
	// The required hints are part of the class, in any order and however often.
	local := policy.Custom("local_file", policy.Write, policy.NonDestructive, policy.ClosedWorld)
	reordered := policy.Custom("local_file", policy.Write, policy.ClosedWorld, policy.NonDestructive, policy.ClosedWorld)
	if reordered != local {
		t.Error("the same hints in another order make another class")
	}
	if !map[policy.Class]bool{local: true}[reordered] {
		t.Error("the same hints in another order are another map key")
	}
	for _, other := range []policy.Class{
		policy.Custom("local_file", policy.Write),
		policy.Custom("local_file", policy.Write, policy.NonDestructive),
		policy.Custom("local_file", policy.Write, policy.NonDestructive, policy.OpenWorld),
	} {
		if other == local {
			t.Errorf("%v with other hints equals local_file", other)
		}
	}
	if policy.Custom("a-b_c9", policy.Read).Name() != "a-b_c9" {
		t.Error("a name with digits, hyphen and underscore was rejected or changed")
	}

	panics := []struct {
		name string
		fn   func()
		want string
	}{
		{"empty name", func() { policy.Custom("", policy.Write) }, "name"},
		{"upper case", func() { policy.Custom("Operate", policy.Write) }, "name"},
		{"leading digit", func() { policy.Custom("9lives", policy.Write) }, "name"},
		{"leading hyphen", func() { policy.Custom("-x", policy.Write) }, "name"},
		{"space", func() { policy.Custom("a b", policy.Write) }, "name"},
		{"non ASCII", func() { policy.Custom("caf\u00e9", policy.Write) }, "name"},
		{"built-in read", func() { policy.Custom("read", policy.Write) }, "built-in"},
		{"built-in write", func() { policy.Custom("write", policy.Read) }, "built-in"},
		{"built-in delete", func() { policy.Custom("delete", policy.Delete) }, "built-in"},
		{"base zero", func() { policy.Custom("operate", policy.Base(0)) }, "base"},
		{"base out of range", func() { policy.Custom("operate", policy.Base(invalidBase)) }, "base"},
		{
			"both DestructiveHint values",
			func() { policy.Custom("x", policy.Write, policy.NonDestructive, policy.Destructive) },
			"requires both DestructiveHint false and DestructiveHint true",
		},
		{
			"both IdempotentHint values",
			func() { policy.Custom("x", policy.Write, policy.NonIdempotent, policy.Idempotent) },
			"requires both IdempotentHint true and IdempotentHint false",
		},
		{
			"both OpenWorldHint values",
			func() { policy.Custom("x", policy.Write, policy.OpenWorld, policy.ClosedWorld) },
			"requires both OpenWorldHint true and OpenWorldHint false",
		},
		{"destructive on read", func() { policy.Custom("x", policy.Read, policy.Destructive) }, "base read does not accept DestructiveHint true"},
		{"non-destructive on delete", func() { policy.Custom("x", policy.Delete, policy.NonDestructive) }, "base delete does not accept DestructiveHint false"},
		{"hint zero", func() { policy.Custom("x", policy.Write, policy.Hint(0)) }, "invalid hint hint(0)"},
		{"hint out of range", func() { policy.Custom("x", policy.Write, policy.Hint(invalidHint)) }, "invalid hint hint(7)"},
	}
	for _, tc := range panics {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mustPanic(t, tc.want, tc.fn)
		})
	}
}

func TestPresets(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		build       func(string) *mcp.ToolAnnotations
		readOnly    bool
		destructive *bool
		idempotent  bool
	}{
		{"read", policy.AnnotateRead, true, nil, false},
		{"create", policy.AnnotateCreate, false, new(false), false},
		{"update", policy.AnnotateUpdate, false, new(true), true},
		{"idempotent create", policy.AnnotateIdempotentCreate, false, new(false), true},
		{"non-idempotent update", policy.AnnotateNonIdempotentUpdate, false, new(true), false},
		{"delete", policy.AnnotateDelete, false, new(true), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := tc.build("A title")
			if a.Title != "A title" {
				t.Errorf("Title = %q", a.Title)
			}
			if a.ReadOnlyHint != tc.readOnly {
				t.Errorf("ReadOnlyHint = %v, want %v", a.ReadOnlyHint, tc.readOnly)
			}
			switch {
			case tc.destructive == nil && a.DestructiveHint != nil:
				t.Errorf("DestructiveHint = %v, want nil", *a.DestructiveHint)
			case tc.destructive != nil && (a.DestructiveHint == nil || *a.DestructiveHint != *tc.destructive):
				t.Errorf("DestructiveHint = %v, want %v", a.DestructiveHint, *tc.destructive)
			}
			if a.IdempotentHint != tc.idempotent {
				t.Errorf("IdempotentHint = %v, want %v", a.IdempotentHint, tc.idempotent)
			}
			if a.OpenWorldHint == nil || !*a.OpenWorldHint {
				t.Errorf("OpenWorldHint = %v, want true", a.OpenWorldHint)
			}
		})
	}
}

func TestPresetsReturnFreshValues(t *testing.T) {
	t.Parallel()
	for name, build := range map[string]func(string) *mcp.ToolAnnotations{
		"read":                  policy.AnnotateRead,
		"create":                policy.AnnotateCreate,
		"update":                policy.AnnotateUpdate,
		"delete":                policy.AnnotateDelete,
		"idempotent create":     policy.AnnotateIdempotentCreate,
		"non-idempotent update": policy.AnnotateNonIdempotentUpdate,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, b := build("A title"), build("A title")
			if a == b || a.OpenWorldHint == b.OpenWorldHint {
				t.Error("two calls share a pointer")
			}
			if a.DestructiveHint != nil && a.DestructiveHint == b.DestructiveHint {
				t.Error("two calls share the DestructiveHint pointer")
			}
		})
	}
}

// foreign satisfies policy.Class from outside the package by embedding it, and
// its slice field makes it unhashable.
type foreign struct {
	policy.Class

	Tags []string
}

func TestForeignClassIsRejected(t *testing.T) {
	t.Parallel()
	for name, f := range map[string]foreign{
		"wrapping a custom class": {Class: policy.Custom("operate", policy.Write)},
		"wrapping nothing":        {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if err := policy.Check(f, policy.AnnotateUpdate("t")); err == nil {
				t.Error("Check accepted a class that embeds policy.Class")
			}
			p := policy.Policy{Classes: []policy.Class{policy.Read, f}}
			if err := p.Validate(); err == nil {
				t.Error("Validate accepted a class that embeds policy.Class")
			}
			if got, err := policy.ParseClass("operate", f); err == nil {
				t.Errorf("ParseClass returned the foreign class %v", got)
			}
			if got := p.String(); !strings.Contains(got, "foreign") {
				t.Errorf("String() = %q, want the foreign type named", got)
			}
		})
	}
}
