package policy_test

import (
	"slices"
	"testing"

	"github.com/tphakala/ruori/policy"
)

func TestParseClass(t *testing.T) {
	t.Parallel()
	operate := policy.Custom("operate", policy.Write)
	apply := policy.Custom("apply", policy.Write)

	ok := []struct {
		in     string
		custom []policy.Class
		want   policy.Class
	}{
		{"read", nil, policy.Read},
		{"READ", nil, policy.Read},
		{" Write ", nil, policy.Write},
		{"delete", nil, policy.Delete},
		{"operate", []policy.Class{operate, apply}, operate},
		{" Apply", []policy.Class{operate, apply}, apply},
	}
	for _, tc := range ok {
		got, err := policy.ParseClass(tc.in, tc.custom...)
		if err != nil || got != tc.want {
			t.Errorf("ParseClass(%q) = %v, %v; want %v", tc.in, got, err, tc.want)
		}
	}

	for _, in := range []string{"", "  ", "admin", "operate"} {
		if got, err := policy.ParseClass(in); err == nil {
			t.Errorf("ParseClass(%q) = %v, want an error", in, got)
		}
	}
	if got, err := policy.ParseClass("admin", operate); err == nil {
		t.Errorf("ParseClass(admin, operate) = %v, want an error", got)
	}
	// A nil entry among the custom classes is skipped, not dereferenced.
	if got, err := policy.ParseClass("operate", nil, operate); err != nil || got != operate {
		t.Errorf("ParseClass with a nil custom class = %v, %v", got, err)
	}

	for _, c := range []policy.Class{policy.Read, policy.Write, policy.Delete, operate} {
		got, err := policy.ParseClass(c.Name(), operate)
		if err != nil || got != c {
			t.Errorf("ParseClass(%q) = %v, %v; want round trip", c.Name(), got, err)
		}
	}
}

func TestParseAccess(t *testing.T) {
	t.Parallel()
	ok := []struct {
		in   string
		want policy.Access
	}{
		{"read", policy.AccessRead},
		{"write", policy.AccessWrite},
		{"full", policy.AccessFull},
		{"READ", policy.AccessRead},
		{" Full ", policy.AccessFull},
	}
	for _, tc := range ok {
		got, err := policy.ParseAccess(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ParseAccess(%q) = %v, %v; want %v", tc.in, got, err, tc.want)
		}
		if back, err := policy.ParseAccess(got.String()); err != nil || back != got {
			t.Errorf("String round trip of %v = %v, %v", got, back, err)
		}
	}
	for _, in := range []string{"", " ", "admin", "readwrite", "delete"} {
		if got, err := policy.ParseAccess(in); err == nil {
			t.Errorf("ParseAccess(%q) = %v, want an error", in, got)
		}
	}
	if got := policy.Access(0).String(); got != "access(0)" {
		t.Errorf("Access(0).String() = %q", got)
	}
	if got := policy.Access(invalidAccess).String(); got != "access(9)" {
		t.Errorf("Access(9).String() = %q", got)
	}
}

func TestAccessClasses(t *testing.T) {
	t.Parallel()
	cases := []struct {
		level policy.Access
		want  []policy.Class
	}{
		{policy.AccessRead, []policy.Class{policy.Read}},
		{policy.AccessWrite, []policy.Class{policy.Read, policy.Write}},
		{policy.AccessFull, []policy.Class{policy.Read, policy.Write, policy.Delete}},
		{policy.Access(0), nil},
		{policy.Access(invalidAccess), nil},
	}
	for _, tc := range cases {
		got := tc.level.Classes()
		if !slices.Equal(got, tc.want) {
			t.Errorf("%v.Classes() = %v, want %v", tc.level, got, tc.want)
		}
		if tc.want == nil && got != nil {
			t.Errorf("%v.Classes() = %#v, want nil", tc.level, got)
		}
	}

	first := policy.AccessFull.Classes()
	first[0] = policy.Delete
	if got := policy.AccessFull.Classes(); !slices.Equal(got, []policy.Class{policy.Read, policy.Write, policy.Delete}) {
		t.Errorf("a changed result leaked into the next call: %v", got)
	}
}

func TestResolveAccess(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		level    policy.Access
		readOnly *bool
		def      policy.Access
		want     policy.Access
		wantErr  bool
	}{
		{"nothing set gives the default", 0, nil, policy.AccessFull, policy.AccessFull, false},
		{"read-only true gives read", 0, new(true), policy.AccessFull, policy.AccessRead, false},
		{"level read agrees with read-only true", policy.AccessRead, new(true), policy.AccessFull, policy.AccessRead, false},
		{"level full conflicts with read-only true", policy.AccessFull, new(true), policy.AccessFull, 0, true},
		{"level write conflicts with read-only true", policy.AccessWrite, new(true), policy.AccessFull, 0, true},
		{"level read conflicts with read-only false", policy.AccessRead, new(false), policy.AccessFull, 0, true},
		{"level write agrees with read-only false", policy.AccessWrite, new(false), policy.AccessFull, policy.AccessWrite, false},
		{"read-only false keeps a write default", 0, new(false), policy.AccessFull, policy.AccessFull, false},
		{"read-only false conflicts with a read default", 0, new(false), policy.AccessRead, 0, true},
		{"level alone", policy.AccessWrite, nil, policy.AccessFull, policy.AccessWrite, false},
		{"invalid default, unset", 0, nil, 0, 0, true},
		{"invalid default, out of range", 0, nil, policy.Access(invalidAccess), 0, true},
		{"invalid default is an error even when level is set", policy.AccessWrite, nil, 0, 0, true},
		{"invalid level", policy.Access(invalidAccess), nil, policy.AccessFull, 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := policy.ResolveAccess(tc.level, tc.readOnly, tc.def)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ResolveAccess error = %v, want error %v", err, tc.wantErr)
			}
			if err == nil && got != tc.want {
				t.Errorf("ResolveAccess = %v, want %v", got, tc.want)
			}
		})
	}
}
