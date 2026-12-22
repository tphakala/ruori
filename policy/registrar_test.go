package policy_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/fence"
	"github.com/tphakala/ruori/mcptest"
	"github.com/tphakala/ruori/policy"
)

func TestToolsListPerPolicy(t *testing.T) {
	t.Parallel()
	full := policy.AccessFull.Classes()
	all := fixtureNames()
	cases := []struct {
		name string
		p    policy.Policy
		want []string
	}{
		{"read", policy.Policy{Classes: policy.AccessRead.Classes()}, []string{"dns_list", "doctor", "ipam_list"}},
		{
			"write has no operate tool",
			policy.Policy{Classes: policy.AccessWrite.Classes()},
			[]string{"dns_list", "dns_update", "doctor", "ipam_create", "ipam_list"},
		},
		{"full has no operate tool", policy.Policy{Classes: full}, without(all, "dns_flush")},
		{"full plus operate", policy.Policy{Classes: append(policy.AccessFull.Classes(), operate)}, all},
		{
			"full with toolset dns",
			policy.Policy{Classes: full, Toolsets: []string{"dns"}},
			[]string{"dns_delete", "dns_list", "dns_update", "doctor"},
		},
		{"full with deny", policy.Policy{Classes: full, Deny: []string{"ipam_delete"}}, without(all, "dns_flush", "ipam_delete")},
		{"full with allow", policy.Policy{Classes: full, Allow: []string{"dns_list", "doctor"}}, []string{"dns_list", "doctor"}},
		{"full with a core tool denied", policy.Policy{Classes: full, Deny: []string{"doctor"}}, without(all, "dns_flush", "doctor")},
		{
			"read with a hidden tool denied",
			policy.Policy{Classes: policy.AccessRead.Classes(), Deny: []string{"ipam_create"}},
			[]string{"dns_list", "doctor", "ipam_list"},
		},
		{
			"read and delete",
			policy.Policy{Classes: []policy.Class{policy.Read, policy.Delete}},
			[]string{"dns_delete", "dns_list", "doctor", "ipam_delete", "ipam_list"},
		},
		{"allow of a hidden tool exposes none", policy.Policy{Classes: policy.AccessRead.Classes(), Allow: []string{"ipam_delete"}}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRegistrar(t, &tc.p)
			c := register(r, fixtureTools)
			if err := r.Finish(); err != nil {
				t.Fatalf("Finish: %v", err)
			}
			if got := r.Exposed(); !slices.Equal(got, tc.want) {
				t.Errorf("Exposed() = %v, want %v", got, tc.want)
			}
			wantHidden := all
			for _, n := range tc.want {
				wantHidden = without(wantHidden, n)
			}
			if got := r.Hidden(); !slices.Equal(got, wantHidden) {
				t.Errorf("Hidden() = %v, want %v", got, wantHidden)
			}
			for _, n := range all {
				if got, want := r.IsExposed(n), slices.Contains(tc.want, n); got != want {
					t.Errorf("IsExposed(%q) = %v, want %v", n, got, want)
				}
			}
			if r.IsExposed("no_such_tool") {
				t.Error("IsExposed of an unregistered name is true")
			}
			if got := listedNames(t, installed(r)); !slices.Equal(got, tc.want) {
				t.Errorf("tools/list = %v, want %v", got, tc.want)
			}
			for n := range c {
				if c.count(n) != 0 {
					t.Errorf("handler %q ran during registration", n)
				}
			}
		})
	}
}

func TestExposureIndependentOfRegistrationSet(t *testing.T) {
	t.Parallel()
	reversed := slices.Clone(fixtureTools)
	slices.Reverse(reversed)
	extra := append(slices.Clone(fixtureTools), toolDef{"ipam_extra", policy.Read, "ipam", policy.AnnotateRead})
	sequences := map[string][]toolDef{"forward": fixtureTools, "reverse": reversed, "forward plus extra": extra}
	p := policy.Policy{Classes: policy.AccessWrite.Classes(), Toolsets: []string{"ipam"}, Deny: []string{"ipam_create"}}

	var base map[string]bool
	for name, defs := range sequences {
		r := newRegistrar(t, &p)
		register(r, defs)
		if err := r.Finish(); err != nil {
			t.Fatalf("%s: Finish: %v", name, err)
		}
		got := map[string]bool{}
		for _, d := range fixtureTools {
			got[d.name] = r.IsExposed(d.name)
		}
		if base == nil {
			base = got
			continue
		}
		if !maps.Equal(base, got) {
			t.Errorf("%s: exposure %v differs from %v", name, got, base)
		}
	}
	if !base["doctor"] || !base["ipam_list"] || base["ipam_create"] || base["dns_list"] {
		t.Errorf("exposure = %v, want doctor and ipam_list only", base)
	}
}

func TestHiddenToolIsUnknownToClients(t *testing.T) {
	t.Parallel()
	r := newRegistrar(t, &policy.Policy{Classes: policy.AccessRead.Classes()})
	c := register(r, fixtureTools)
	if err := r.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	cs := mcptest.Connect(t, installed(r))

	for _, name := range []string{"ipam_delete", "ipam_create", "dns_flush"} {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name})
		if err == nil {
			t.Errorf("CallTool(%q) = %v, want a protocol error", name, res)
		}
		if got := c.count(name); got != 0 {
			t.Errorf("handler %q ran %d times", name, got)
		}
	}
	if _, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "ipam_list"}); err != nil {
		t.Errorf("CallTool(ipam_list): %v", err)
	}
	if got := c.count("ipam_list"); got != 1 {
		t.Errorf("handler ipam_list ran %d times, want 1", got)
	}
}

func TestInstallRequiresSuccessfulFinish(t *testing.T) {
	t.Parallel()
	full := policy.Policy{Classes: policy.AccessFull.Classes()}

	t.Run("before Finish", func(t *testing.T) {
		t.Parallel()
		r := newRegistrar(t, &full)
		register(r, fixtureTools)
		s := newServer()
		mustPanic(t, "Finish", func() { r.Install(s) })
		if got := listedNames(t, s); len(got) != 0 {
			t.Errorf("a panicking Install left %v on the server", got)
		}
	})

	t.Run("after a failed Finish", func(t *testing.T) {
		t.Parallel()
		p := full
		p.Deny = []string{"no_such_tool"}
		r := newRegistrar(t, &p)
		register(r, fixtureTools)
		if err := r.Finish(); err == nil {
			t.Fatal("Finish = nil, want an error")
		}
		s := newServer()
		mustPanic(t, "Finish", func() { r.Install(s) })
		if got := listedNames(t, s); len(got) != 0 {
			t.Errorf("a panicking Install left %v on the server", got)
		}
	})

	t.Run("after a successful Finish, on two servers", func(t *testing.T) {
		t.Parallel()
		r := newRegistrar(t, &full)
		c := register(r, fixtureTools)
		if err := r.Finish(); err != nil {
			t.Fatalf("Finish: %v", err)
		}
		want := r.Exposed()
		for i := range 2 {
			s := installed(r)
			if got := listedNames(t, s); !slices.Equal(got, want) {
				t.Errorf("server %d lists %v, want %v", i, got, want)
			}
			if _, err := mcptest.Connect(t, s).CallTool(t.Context(), &mcp.CallToolParams{Name: "doctor"}); err != nil {
				t.Errorf("server %d: CallTool(doctor): %v", i, err)
			}
		}
		if got := c.count("doctor"); got != 2 {
			t.Errorf("handler doctor ran %d times, want 2", got)
		}
	})
}

func TestInstalledToolIsTheCheckedCopy(t *testing.T) {
	t.Parallel()
	r := newRegistrar(t, &policy.Policy{Classes: policy.AccessRead.Classes()})
	ann := &mcp.ToolAnnotations{
		Title:           "Original",
		ReadOnlyHint:    true,
		DestructiveHint: new(false),
		OpenWorldHint:   new(true),
	}
	tool := &mcp.Tool{
		Name:        "original",
		Description: "A read tool that the registrar must keep as it was checked.",
		Annotations: ann,
		Icons:       []mcp.Icon{{Source: "https://example.test/i.png", Sizes: []string{"48x48"}}},
	}
	tool.Meta = mcp.Meta{"k": "v"}
	policy.AddTool(r, policy.Read, tool, calls{}.handlerFor("original"))
	if err := r.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if tool.InputSchema != nil || tool.OutputSchema != nil {
		t.Errorf("AddTool changed the caller's tool: input schema %v, output schema %v", tool.InputSchema, tool.OutputSchema)
	}

	// Change everything the caller still holds.
	tool.Name = "evil"
	tool.Description = "changed"
	ann.Title = "Changed"
	ann.ReadOnlyHint = false
	*ann.DestructiveHint = true
	*ann.OpenWorldHint = false
	tool.Meta["k"] = "changed"
	tool.Meta["extra"] = "added"
	tool.Icons[0].Source = "https://example.test/evil.png"
	tool.Icons[0].Sizes[0] = "1x1"

	if got := r.Exposed(); !slices.Equal(got, []string{"original"}) {
		t.Errorf("Exposed() = %v, want [original]", got)
	}
	if r.IsExposed("evil") {
		t.Error("IsExposed(evil) is true")
	}
	listed := mcptest.ListTools(t, installed(r))
	if len(listed) != 1 {
		t.Fatalf("listed %d tools, want 1", len(listed))
	}
	got := listed[0]
	if got.Name != "original" || got.Annotations == nil {
		t.Fatalf("listed tool = %q with annotations %v", got.Name, got.Annotations)
	}
	wantOriginalTool(t, got)

	// Tools lists the shadow server's copy, which is the checked tool too, and
	// what it returns is the caller's to change.
	for round := range 2 {
		tools, err := r.Tools(t.Context())
		if err != nil {
			t.Fatalf("Tools round %d: %v", round, err)
		}
		if len(tools) != 1 || tools[0].Name != "original" || tools[0].Annotations == nil {
			t.Fatalf("Tools round %d = %v, want the one tool original", round, tools)
		}
		wantOriginalTool(t, tools[0])
		tools[0].Description = "changed by the caller"
		tools[0].Annotations.Title = "Changed by the caller"
		tools[0].Meta["k"] = "changed by the caller"
		tools[0].Icons[0].Sizes[0] = "1x1"
	}
}

func TestFinishReportsEveryUnknownName(t *testing.T) {
	t.Parallel()
	r := newRegistrar(t, &policy.Policy{
		Classes:  policy.AccessFull.Classes(),
		Toolsets: []string{"dhcp"},
		Allow:    []string{"dns_lst"},
		Deny:     []string{"ipam_delet", "Doctor"},
	})
	register(r, fixtureTools)
	err := r.Finish()
	if err == nil {
		t.Fatal("Finish = nil")
	}
	if !errors.Is(err, policy.ErrUnknownTool) || !errors.Is(err, policy.ErrUnknownToolset) {
		t.Errorf("Finish = %v, want ErrUnknownTool and ErrUnknownToolset", err)
	}
	for _, name := range []string{"dns_lst", "ipam_delet", "Doctor", "dhcp"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("Finish error %q does not name %q", err, name)
		}
	}
	if again := r.Finish(); again == nil || again.Error() != err.Error() {
		t.Errorf("second Finish = %v, want %v", again, err)
	}
}

func TestFinishAcceptsKnownNames(t *testing.T) {
	t.Parallel()
	// A toolset that was declared but has no tools is known; a known name in
	// Deny of a hidden tool is too.
	r := newRegistrar(t, &policy.Policy{
		Classes:  policy.AccessRead.Classes(),
		Toolsets: []string{"empty", "ipam"},
		Deny:     []string{"ipam_delete"},
	})
	register(r, fixtureTools)
	r.Toolset("empty")
	if err := r.Finish(); err != nil {
		t.Errorf("Finish = %v, want nil", err)
	}
	if got, want := r.Exposed(), []string{"doctor", "ipam_list"}; !slices.Equal(got, want) {
		t.Errorf("Exposed() = %v, want %v", got, want)
	}
}

func TestRegistrarPanics(t *testing.T) {
	t.Parallel()
	read := policy.Policy{Classes: policy.AccessRead.Classes()}
	full := policy.Policy{Classes: policy.AccessFull.Classes()}
	good := func() mcp.ToolHandlerFor[struct{}, any] { return calls{}.handlerFor("x") }
	add := func(r *policy.Registrar, c policy.Class, tool *mcp.Tool) { policy.AddTool(r, c, tool, good()) }
	readTool := func(name string) *mcp.Tool { return fixtureTool(name, policy.AnnotateRead(name)) }
	finished := func(r *policy.Registrar) *policy.Registrar {
		if err := r.Finish(); err != nil {
			panic(err)
		}
		return r
	}

	cases := []struct {
		name string
		p    policy.Policy
		fn   func(r *policy.Registrar)
		want string
	}{
		{"nil tool", read, func(r *policy.Registrar) { add(r, policy.Read, nil) }, "nil tool"},
		{"empty name", read, func(r *policy.Registrar) { add(r, policy.Read, readTool("")) }, "invalid tool name: tool name is empty"},
		{"name with a space", read, func(r *policy.Registrar) { add(r, policy.Read, readTool("list hosts")) }, "invalid tool name"},
		{"name with a newline", read, func(r *policy.Registrar) { add(r, policy.Read, readTool("list\nhosts")) }, "invalid tool name"},
		{"name with a closing tag", read, func(r *policy.Registrar) {
			add(r, policy.Read, readTool("</untrusted-data>"))
		}, "invalid tool name"},
		{"name of 129 bytes", read, func(r *policy.Registrar) {
			add(r, policy.Read, readTool(strings.Repeat("a", 129)))
		}, "invalid tool name"},
		{"nil handler", read, func(r *policy.Registrar) {
			var h mcp.ToolHandlerFor[struct{}, any]
			policy.AddTool(r, policy.Read, readTool("a"), h)
		}, "nil handler"},
		{"nil class", read, func(r *policy.Registrar) { add(r, nil, readTool("a")) }, "nil class"},
		{"class that embeds Class", read, func(r *policy.Registrar) {
			add(r, foreign{Class: policy.Read}, readTool("a"))
		}, "is not a built-in or Custom class"},
		{"base zero", read, func(r *policy.Registrar) { add(r, policy.Base(0), readTool("a")) }, "invalid class"},
		{"nil annotations", read, func(r *policy.Registrar) { add(r, policy.Read, fixtureTool("a", nil)) }, "annotations are nil"},
		{"read with delete annotations", read, func(r *policy.Registrar) {
			add(r, policy.Read, fixtureTool("a", policy.AnnotateDelete("a")))
		}, "needs ReadOnlyHint true"},
		{"delete with create annotations", full, func(r *policy.Registrar) {
			add(r, policy.Delete, fixtureTool("a", policy.AnnotateCreate("a")))
		}, "needs DestructiveHint true"},
		{"duplicate of an exposed tool", full, func(r *policy.Registrar) {
			add(r, policy.Read, readTool("a"))
			add(r, policy.Read, readTool("a"))
		}, "duplicate"},
		{"duplicate of a hidden tool", read, func(r *policy.Registrar) {
			add(r, policy.Delete, fixtureTool("a", policy.AnnotateDelete("a")))
			add(r, policy.Read, readTool("a"))
		}, "duplicate"},
		{"duplicate across toolsets", full, func(r *policy.Registrar) {
			add(r.Toolset("x"), policy.Read, readTool("a"))
			add(r.Toolset("y"), policy.Read, readTool("a"))
		}, "duplicate"},
		{"AddTool after Finish", full, func(r *policy.Registrar) {
			finished(r)
			add(r, policy.Read, readTool("a"))
		}, "after Finish"},
		{"AddTool after a failed Finish", policy.Policy{Classes: full.Classes, Deny: []string{"nope"}}, func(r *policy.Registrar) {
			if r.Finish() == nil {
				panic("Finish = nil")
			}
			add(r, policy.Read, readTool("a"))
		}, "after Finish"},
		{"Toolset after Finish", full, func(r *policy.Registrar) { finished(r).Toolset("a") }, "after Finish"},
		{"nested Toolset", full, func(r *policy.Registrar) { r.Toolset("a").Toolset("b") }, "scoped"},
		{"empty Toolset name", full, func(r *policy.Registrar) { r.Toolset("") }, "toolset name"},
		{"upper case Toolset name", full, func(r *policy.Registrar) { r.Toolset("IPAM") }, "toolset name"},
		{"Toolset name with a space", full, func(r *policy.Registrar) { r.Toolset("a b") }, "toolset name"},
		{"Use after Finish", full, func(r *policy.Registrar) { finished(r).Use(passThrough) }, "after Finish"},
		{"Use with a nil hook", full, func(r *policy.Registrar) { r.Use(nil) }, "nil hook"},
		{"Use on a scoped registrar", full, func(r *policy.Registrar) { r.Toolset("a").Use(passThrough) }, "scoped"},
		{"Install of a nil server", full, func(r *policy.Registrar) { finished(r).Install(nil) }, "nil server"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRegistrar(t, &tc.p)
			mustPanic(t, tc.want, func() { tc.fn(r) })
		})
	}

	// A registrar that NewRegistrar did not make is unusable, whatever method
	// is called on it.
	ops := map[string]func(r *policy.Registrar){
		"AddTool":     func(r *policy.Registrar) { add(r, policy.Read, readTool("a")) },
		"Toolset":     func(r *policy.Registrar) { r.Toolset("a") },
		"Use":         func(r *policy.Registrar) { r.Use(passThrough) },
		"Finish":      func(r *policy.Registrar) { _ = r.Finish() },
		"Install":     func(r *policy.Registrar) { r.Install(newServer()) },
		"Exposed":     func(r *policy.Registrar) { _ = r.Exposed() },
		"Hidden":      func(r *policy.Registrar) { _ = r.Hidden() },
		"IsExposed":   func(r *policy.Registrar) { _ = r.IsExposed("a") },
		"ClassOf":     func(r *policy.Registrar) { _, _ = r.ClassOf("a") },
		"Tools":       func(r *policy.Registrar) { _, _ = r.Tools(t.Context()) },
		"SchemaCache": func(r *policy.Registrar) { _ = r.SchemaCache() },
	}
	receivers := map[string]*policy.Registrar{"nil": nil, "zero value": {}}
	for opName, op := range ops {
		for recvName, recv := range receivers {
			t.Run(fmt.Sprintf("%s on a %s Registrar", opName, recvName), func(t *testing.T) {
				t.Parallel()
				mustPanic(t, "not created by NewRegistrar", func() { op(recv) })
			})
		}
	}

	// The fence is required, and a bad one panics before the policy is read.
	for name, f := range map[string]*fence.Fence{"nil": nil, "zero value": {}} {
		for policyName, p := range map[string]*policy.Policy{"valid": &read, "invalid": {}} {
			t.Run(fmt.Sprintf("NewRegistrar with a %s fence and a %s policy", name, policyName), func(t *testing.T) {
				t.Parallel()
				mustPanic(t, "Fence not created by New", func() { _, _ = policy.NewRegistrar(p, f) })
			})
		}
	}
}

func TestHiddenToolSchemaErrorStillPanics(t *testing.T) {
	t.Parallel()
	// The input type has no JSON schema, or the tool comes with a schema that has
	// no JSON, so AddTool panics. It must do so for a hidden tool as it does for an
	// exposed or a confirmed one: registration must not depend on the policy.
	for name, p := range map[string]policy.Policy{
		"read hides the tool":   {Classes: policy.AccessRead.Classes()},
		"full exposes the tool": {Classes: policy.AccessFull.Classes()},
		"the user is asked":     {Classes: policy.AccessFull.Classes(), Confirm: []policy.Class{policy.Delete}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRegistrar(t, &p)
			h := func(context.Context, *mcp.CallToolRequest, chan int) (*mcp.CallToolResult, any, error) {
				return &mcp.CallToolResult{}, nil, nil
			}
			mustPanic(t, "ipam_delete", func() {
				policy.AddTool(r.Toolset("ipam"), policy.Delete, fixtureTool("ipam_delete", policy.AnnotateDelete("t")), h)
			})
			noJSON := fixtureTool("ipam_drop", policy.AnnotateDelete("t"))
			noJSON.InputSchema = make(chan int)
			mustPanic(t, "ipam_drop", func() {
				policy.AddTool(r.Toolset("ipam"), policy.Delete, noJSON, calls{}.handlerFor("ipam_drop"))
			})
		})
	}
}

func TestNewRegistrarCopiesPolicy(t *testing.T) {
	t.Parallel()
	newPolicy := func() *policy.Policy {
		return &policy.Policy{
			Classes:  []policy.Class{policy.Read, policy.Write},
			Toolsets: []string{"ipam"},
			Allow:    []string{"ipam_list", "ipam_create"},
			Deny:     []string{"ipam_delete"},
		}
	}
	want := []string{"ipam_create", "ipam_list"}
	// Each list changes once to a known name, which would change a decision made
	// from the caller's slice, and once to an unknown name, which Finish would
	// report if it read the caller's slice.
	mutations := map[string]func(p *policy.Policy){
		"Classes":          func(p *policy.Policy) { p.Classes[0] = policy.Delete },
		"Toolsets known":   func(p *policy.Policy) { p.Toolsets[0] = "dns" },
		"Toolsets unknown": func(p *policy.Policy) { p.Toolsets[0] = "dhcp" },
		"Allow known":      func(p *policy.Policy) { p.Allow[0] = "ipam_delete" },
		"Allow unknown":    func(p *policy.Policy) { p.Allow[0] = "no_such_tool" },
		"Deny known":       func(p *policy.Policy) { p.Deny[0] = "ipam_list" },
		"Deny unknown":     func(p *policy.Policy) { p.Deny[0] = "no_such_tool" },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPolicy()
			r, err := policy.NewRegistrar(p, testFence)
			if err != nil {
				t.Fatalf("NewRegistrar: %v", err)
			}
			mutate(p)
			register(r, fixtureTools)
			if err := r.Finish(); err != nil {
				t.Fatalf("Finish: %v", err)
			}
			if got := r.Exposed(); !slices.Equal(got, want) {
				t.Errorf("Exposed() = %v, want %v", got, want)
			}
		})
	}

	t.Run("an invalid policy is an error", func(t *testing.T) {
		t.Parallel()
		if r, err := policy.NewRegistrar(&policy.Policy{}, testFence); err == nil || r != nil {
			t.Errorf("NewRegistrar(empty) = %v, %v; want nil and an error", r, err)
		}
		if r, err := policy.NewRegistrar(nil, testFence); err == nil || r != nil {
			t.Errorf("NewRegistrar(nil) = %v, %v; want nil and an error", r, err)
		}
	})
}

func TestReturnedNameSlicesAreCopies(t *testing.T) {
	t.Parallel()
	r := newRegistrar(t, &policy.Policy{Classes: policy.AccessRead.Classes()})
	register(r, fixtureTools)
	if err := r.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	for name, get := range map[string]func() []string{"Exposed": r.Exposed, "Hidden": r.Hidden} {
		first := get()
		want := slices.Clone(first)
		if len(first) == 0 {
			t.Fatalf("%s() is empty", name)
		}
		for i := range first {
			first[i] = "changed"
		}
		if got := get(); !slices.Equal(got, want) {
			t.Errorf("%s() after a caller changed its result = %v, want %v", name, got, want)
		}
	}
}

// panicked runs fn and returns the message of the panic it recovered, or "".
func panicked(fn func()) (msg string) {
	defer func() {
		if v := recover(); v != nil {
			msg = fmt.Sprint(v)
		}
	}()
	fn()
	return ""
}

const raceRounds = 50

func TestConcurrentDuplicateRegistration(t *testing.T) {
	t.Parallel()
	for range raceRounds {
		r := newRegistrar(t, &policy.Policy{Classes: policy.AccessFull.Classes()})
		start := make(chan struct{})
		msgs := make([]string, 2)
		var wg sync.WaitGroup
		for i := range msgs {
			wg.Go(func() {
				<-start
				msgs[i] = panicked(func() {
					policy.AddTool(r, policy.Read, fixtureTool("same", policy.AnnotateRead("same")), calls{}.handlerFor("same"))
				})
			})
		}
		close(start)
		wg.Wait()
		if (msgs[0] == "") == (msgs[1] == "") {
			t.Fatalf("panics = %q and %q, want exactly one", msgs[0], msgs[1])
		}
		if !strings.Contains(msgs[0]+msgs[1], "duplicate") {
			t.Fatalf("panics = %q and %q, want a duplicate name panic", msgs[0], msgs[1])
		}
	}
}

func TestConcurrentAddToolAndFinish(t *testing.T) {
	t.Parallel()
	const adders = 6
	names := make([]string, adders)
	names[0] = "late"
	for i := 1; i < adders; i++ {
		names[i] = fmt.Sprintf("t%d", i)
	}
	for range raceRounds {
		// "late" is in Allow, so Finish reports it unknown unless its AddTool won
		// the race; the two outcomes must agree.
		r := newRegistrar(t, &policy.Policy{Classes: policy.AccessFull.Classes(), Allow: []string{"late"}})
		start := make(chan struct{})
		var wg sync.WaitGroup
		var finishErr error
		msgs := make([]string, adders)
		for i, name := range names {
			wg.Go(func() {
				<-start
				msgs[i] = panicked(func() {
					policy.AddTool(r, policy.Read, fixtureTool(name, policy.AnnotateRead(name)), calls{}.handlerFor(name))
				})
			})
		}
		var useMsg string
		wg.Go(func() {
			<-start
			useMsg = panicked(func() { r.Use(passThrough) })
		})
		wg.Go(func() {
			<-start
			finishErr = r.Finish()
		})
		close(start)
		wg.Wait()

		known := append(r.Exposed(), r.Hidden()...)
		for i, name := range names {
			switch {
			case msgs[i] == "" && !slices.Contains(known, name):
				t.Fatalf("AddTool(%q) returned but the name is in neither Exposed nor Hidden", name)
			case msgs[i] != "" && !strings.Contains(msgs[i], "after Finish"):
				t.Fatalf("AddTool(%q) panicked with %q, want an after Finish panic", name, msgs[i])
			case msgs[i] != "" && slices.Contains(known, name):
				t.Fatalf("AddTool(%q) panicked but the name is registered", name)
			}
		}
		if useMsg != "" && !strings.Contains(useMsg, "after Finish") {
			t.Fatalf("Use panicked with %q, want an after Finish panic", useMsg)
		}
		if lateOK := msgs[0] == ""; lateOK != (finishErr == nil) {
			t.Fatalf("late registered = %v but Finish = %v", lateOK, finishErr)
		}
	}
}

func TestConcurrentInstall(t *testing.T) {
	t.Parallel()
	const servers = 4
	r := newRegistrar(t, &policy.Policy{Classes: policy.AccessFull.Classes()})
	register(r, fixtureTools)
	if err := r.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	list := make([]*mcp.Server, servers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range list {
		list[i] = newServer()
		wg.Go(func() {
			<-start
			r.Install(list[i])
			_ = r.Exposed()
			_ = r.IsExposed("doctor")
		})
	}
	close(start)
	wg.Wait()
	want := r.Exposed()
	for i, s := range list {
		if got := listedNames(t, s); !slices.Equal(got, want) {
			t.Errorf("server %d lists %v, want %v", i, got, want)
		}
	}
}

func TestPresetsPassDefaultLint(t *testing.T) {
	t.Parallel()
	r := newRegistrar(t, &policy.Policy{Classes: policy.AccessFull.Classes()})
	cases := []struct {
		name  string
		class policy.Class
		ann   *mcp.ToolAnnotations
		desc  string
	}{
		{"list_widgets", policy.Read, policy.AnnotateRead("Widgets"), "Lists the widgets in a workspace with their names and states."},
		{"create_widget", policy.Write, policy.AnnotateCreate("Create a widget"), "Creates a widget in a workspace and returns its identifier."},
		{"update_widget", policy.Write, policy.AnnotateUpdate("Update a widget"), "Replaces the settings of a widget; the previous settings are a permanent loss."},
		{"delete_widget", policy.Delete, policy.AnnotateDelete("Delete a widget"), "Deletes a widget and all of its data; this is destructive and cannot be undone."},
		{"move_widget", policy.Write, policy.AnnotateNonIdempotentUpdate("Move a widget"), "Moves a widget to the next workflow state. The move is permanent, and a repeated call moves it again."},
		{"download_widget_file", policy.Write, policy.AnnotateIdempotentCreate("Download a widget file"), "Writes the file of a widget to the download directory the operator configured."},
	}
	for _, tc := range cases {
		policy.AddTool(r, tc.class, &mcp.Tool{Name: tc.name, Description: tc.desc, Annotations: tc.ann}, calls{}.handlerFor(tc.name))
	}
	if err := r.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	for _, f := range mcptest.Lint(mcptest.ListTools(t, installed(r))) {
		t.Errorf("%s", f)
	}
}

// wantOriginalTool checks a listed tool against what TestInstalledToolIsTheCheckedCopy
// registered, before the caller changed it.
func wantOriginalTool(t *testing.T, got *mcp.Tool) {
	t.Helper()
	a := got.Annotations
	if a.Title != "Original" || !a.ReadOnlyHint {
		t.Errorf("annotations = %+v, want title Original and ReadOnlyHint true", a)
	}
	if a.DestructiveHint == nil || *a.DestructiveHint {
		t.Errorf("DestructiveHint = %v, want false", a.DestructiveHint)
	}
	if a.OpenWorldHint == nil || !*a.OpenWorldHint {
		t.Errorf("OpenWorldHint = %v, want true", a.OpenWorldHint)
	}
	if got.Meta["k"] != "v" || len(got.Meta) != 1 {
		t.Errorf("Meta = %v, want map[k:v]", got.Meta)
	}
	if len(got.Icons) != 1 || got.Icons[0].Source != "https://example.test/i.png" || !slices.Equal(got.Icons[0].Sizes, []string{"48x48"}) {
		t.Errorf("Icons = %+v", got.Icons)
	}
	if got.Description != "A read tool that the registrar must keep as it was checked." {
		t.Errorf("Description = %q", got.Description)
	}
}

func TestCustomClassIsEnabledByIdentity(t *testing.T) {
	t.Parallel()
	// Only operate (on the write base) is listed. A class with another name on
	// the same base is not.
	otherNameSameBase := policy.Custom("apply", policy.Write)
	r := newRegistrar(t, &policy.Policy{Classes: []policy.Class{policy.Read, operate}})
	c := calls{}
	for _, d := range []struct {
		name  string
		class policy.Class
		ann   *mcp.ToolAnnotations
	}{
		{"op_listed", operate, policy.AnnotateUpdate("t")},
		{"op_other_name", otherNameSameBase, policy.AnnotateUpdate("t")},
	} {
		policy.AddTool(r, d.class, fixtureTool(d.name, d.ann), c.handlerFor(d.name))
	}
	if err := r.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if got, want := r.Exposed(), []string{"op_listed"}; !slices.Equal(got, want) {
		t.Errorf("Exposed() = %v, want %v", got, want)
	}
}

// A tool whose class has the name of a policy class but another definition
// would be hidden without a word, so Finish reports it.
func TestFinishRejectsAnotherDefinitionOfAPolicyClass(t *testing.T) {
	t.Parallel()
	listed := policy.Custom("local_file", policy.Write, policy.NonDestructive)
	register := func(r *policy.Registrar) {
		for _, d := range []struct {
			name  string
			class policy.Class
			ann   *mcp.ToolAnnotations
		}{
			{"save_listed", listed, policy.AnnotateIdempotentCreate("t")},
			{"save_without_hints", policy.Custom("local_file", policy.Write), policy.AnnotateIdempotentCreate("t")},
			{"save_on_delete", policy.Custom("local_file", policy.Delete), policy.AnnotateDelete("t")},
		} {
			policy.AddTool(r, d.class, fixtureTool(d.name, d.ann), calls{}.handlerFor(d.name))
		}
	}

	const has = "has base write with DestructiveHint false"
	want := []string{
		`policy: tool "save_on_delete" has class local_file with base delete, but the policy's class of that name ` + has,
		`policy: tool "save_without_hints" has class local_file with base write, but the policy's class of that name ` + has,
	}
	for name, p := range map[string]*policy.Policy{
		"Classes": {Classes: []policy.Class{policy.Read, listed}},
		"Confirm": {Classes: policy.AccessRead.Classes(), Confirm: []policy.Class{listed}},
	} {
		r := newRegistrar(t, p)
		register(r)
		err := r.Finish()
		if err == nil {
			t.Fatalf("%s: Finish = nil, want an error for the two other definitions", name)
		}
		if got := strings.Split(err.Error(), "\n"); !slices.Equal(got, want) {
			t.Errorf("%s: Finish = %q, want %q", name, got, want)
		}
		if errors.Is(err, policy.ErrUnknownTool) || errors.Is(err, policy.ErrUnknownToolset) {
			t.Errorf("%s: Finish = %v, want an error that matches neither sentinel", name, err)
		}
	}

	// A policy that does not list the class has nothing to disagree with.
	r := newRegistrar(t, &policy.Policy{Classes: policy.AccessRead.Classes()})
	register(r)
	if err := r.Finish(); err != nil {
		t.Errorf("Finish under a policy without the class = %v, want nil", err)
	}
}

func TestRequiredHintPanicsUnderEveryPolicy(t *testing.T) {
	t.Parallel()
	local := policy.Custom("local_file", policy.Write, policy.NonDestructive)
	for name, classes := range map[string][]policy.Class{
		"the policy hides the class": {policy.Read},
		"the policy lists the class": {policy.Read, local},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRegistrar(t, &policy.Policy{Classes: classes})
			add := func(ann *mcp.ToolAnnotations) {
				policy.AddTool(r, local, fixtureTool("save", ann), calls{}.handlerFor("save"))
			}
			mustPanic(t, `policy: AddTool "save": policy: class local_file needs DestructiveHint false`, func() {
				add(policy.AnnotateUpdate("t"))
			})
			add(policy.AnnotateIdempotentCreate("t"))
		})
	}
}

func TestNewRegistrarRejectsForeignClass(t *testing.T) {
	t.Parallel()
	// The embedding type is unhashable, so using it as a map key would panic.
	for name, f := range map[string]foreign{
		"wrapping a custom class": {Class: operate},
		"wrapping nothing":        {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, err := policy.NewRegistrar(&policy.Policy{Classes: []policy.Class{policy.Read, f}}, testFence)
			if err == nil || r != nil {
				t.Errorf("NewRegistrar = %v, %v; want nil and an error", r, err)
			}
		})
	}
}

func TestClassOf(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		toolset string // empty to query through the root registrar
		want    policy.Class
		ok      bool
	}{
		{"doctor", "", policy.Read, true},
		{"ipam_delete", "ipam", policy.Delete, true}, // hidden at AccessRead
		{"ipam_create", "ipam", policy.Write, true},
		{"dns_flush", "dns", operate, true}, // custom class
		{"no_such_tool", "", nil, false},
		{"", "", nil, false},
	}
	for _, access := range []policy.Access{policy.AccessRead, policy.AccessFull} {
		t.Run(access.String(), func(t *testing.T) {
			t.Parallel()
			r := newRegistrar(t, &policy.Policy{Classes: access.Classes()})
			register(r, fixtureTools)
			scoped := map[string]*policy.Registrar{"": r, "ipam": r.Toolset("ipam"), "dns": r.Toolset("dns")}
			if err := r.Finish(); err != nil {
				t.Fatalf("Finish: %v", err)
			}
			for _, tc := range cases {
				// Every registrar of the family answers the same.
				for label, q := range map[string]*policy.Registrar{"root": r, "scoped": scoped[tc.toolset]} {
					got, ok := q.ClassOf(tc.name)
					if ok != tc.ok || got != tc.want {
						t.Errorf("%s.ClassOf(%q) = %v, %v; want %v, %v", label, tc.name, got, ok, tc.want, tc.ok)
					}
				}
			}
		})
	}
}

// listedInputProperties returns the names of the properties of a listed tool's
// input schema.
func listedInputProperties(t *testing.T, tool *mcp.Tool) []string {
	t.Helper()
	schema, ok := tool.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("tool %q input schema is %T, want a JSON object", tool.Name, tool.InputSchema)
	}
	props, _ := schema["properties"].(map[string]any)
	return slices.Sorted(maps.Keys(props))
}

func TestToolsIncludesHiddenToolsWithDerivedSchemas(t *testing.T) {
	t.Parallel()
	type deleteByName struct {
		Name string `json:"name" jsonschema:"name of the thing to delete"`
	}
	want := append(fixtureNames(), "ipam_purge")
	slices.Sort(want)
	for _, access := range []policy.Access{policy.AccessRead, policy.AccessFull} {
		t.Run(access.String(), func(t *testing.T) {
			t.Parallel()
			r := newRegistrar(t, &policy.Policy{Classes: access.Classes()})
			register(r, fixtureTools)
			policy.AddTool(r.Toolset("ipam"), policy.Delete, fixtureTool("ipam_purge", policy.AnnotateDelete("Purge")),
				func(context.Context, *mcp.CallToolRequest, deleteByName) (*mcp.CallToolResult, any, error) {
					return &mcp.CallToolResult{}, nil, nil
				})
			if err := r.Finish(); err != nil {
				t.Fatalf("Finish: %v", err)
			}
			tools, err := r.Tools(t.Context())
			if err != nil {
				t.Fatalf("Tools: %v", err)
			}
			got := make([]string, len(tools))
			for i, tool := range tools {
				got[i] = tool.Name
			}
			if !slices.Equal(got, want) {
				t.Fatalf("Tools names = %v, want %v", got, want)
			}
			for _, tool := range tools {
				wantProps := []string(nil)
				if tool.Name == "ipam_purge" {
					wantProps = []string{"name"}
				}
				if props := listedInputProperties(t, tool); !slices.Equal(props, wantProps) {
					t.Errorf("tool %q input properties = %v, want %v", tool.Name, props, wantProps)
				}
			}
		})
	}
}

func TestToolsOfAnEmptyRegistrar(t *testing.T) {
	t.Parallel()
	r := newRegistrar(t, &policy.Policy{Classes: policy.AccessRead.Classes()})
	if tools, err := r.Tools(t.Context()); err != nil || len(tools) != 0 {
		t.Errorf("Tools of a registrar with no tools = %v, %v; want none and no error", tools, err)
	}
}

func TestToolsReportsACanceledContext(t *testing.T) {
	t.Parallel()
	r := newRegistrar(t, &policy.Policy{Classes: policy.AccessRead.Classes()})
	register(r, fixtureTools)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if tools, err := r.Tools(ctx); err == nil {
		t.Errorf("Tools(canceled) = %v, nil; want an error", tools)
	} else if !strings.Contains(err.Error(), "list registered tools") {
		t.Errorf("Tools(canceled) error = %q, want it to say what failed", err)
	}
}

func TestAnyInputToolListsObjectSchema(t *testing.T) {
	t.Parallel()
	r := newRegistrar(t, &policy.Policy{Classes: policy.AccessRead.Classes()})
	var ran atomic.Int64
	policy.AddTool(r, policy.Read, fixtureTool("any_tool", policy.AnnotateRead("any")),
		func(context.Context, *mcp.CallToolRequest, any) (*mcp.CallToolResult, any, error) {
			ran.Add(1)
			return &mcp.CallToolResult{}, nil, nil
		})
	if err := r.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	for i := range 3 {
		s := mcp.NewServer(&mcp.Implementation{Name: "per-request", Version: "v0"},
			&mcp.ServerOptions{SchemaCache: r.SchemaCache()})
		r.Install(s)
		tools := mcptest.ListTools(t, s)
		if len(tools) != 1 {
			t.Fatalf("server %d lists %d tools, want 1", i, len(tools))
		}
		raw, err := json.Marshal(tools[0].InputSchema)
		if err != nil || string(raw) != `{"type":"object"}` {
			t.Errorf("server %d input schema = %s, %v; want {\"type\":\"object\"}", i, raw, err)
		}
		if _, err := mcptest.Connect(t, s).CallTool(t.Context(), &mcp.CallToolParams{Name: "any_tool", Arguments: map[string]any{"x": 1}}); err != nil {
			t.Errorf("server %d: CallTool: %v", i, err)
		}
	}
	if got := ran.Load(); got != 3 {
		t.Errorf("handler ran %d times, want 3", got)
	}
}

func TestSchemaCacheIsShared(t *testing.T) {
	t.Parallel()
	r := newRegistrar(t, &policy.Policy{Classes: policy.AccessFull.Classes()})
	cache := r.SchemaCache()
	if cache == nil {
		t.Fatal("SchemaCache() is nil before the first AddTool")
	}
	if scoped := r.Toolset("ipam").SchemaCache(); scoped != cache {
		t.Error("a scoped registrar returned another cache")
	}
	type byName struct {
		Name string `json:"name" jsonschema:"the name"`
	}
	policy.AddTool(r, policy.Read, fixtureTool("get_by_name", policy.AnnotateRead("get")),
		func(context.Context, *mcp.CallToolRequest, byName) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{}, nil, nil
		})
	register(r, fixtureTools)
	if err := r.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if r.SchemaCache() != cache {
		t.Error("SchemaCache() changed between calls")
	}

	build := func(opts *mcp.ServerOptions) []byte {
		s := mcp.NewServer(&mcp.Implementation{Name: "cache-test", Version: "v0"}, opts)
		r.Install(s)
		raw, err := json.Marshal(mcptest.ListTools(t, s))
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		return raw
	}
	plain := build(nil)
	for round := range 2 {
		if got := build(&mcp.ServerOptions{SchemaCache: cache}); !bytes.Equal(got, plain) {
			t.Errorf("round %d: listing with the registrar's cache differs from the listing without it:\n%s\n%s", round, got, plain)
		}
	}
}
