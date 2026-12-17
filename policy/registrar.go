package policy

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var (
	// ErrUnknownTool is wrapped by the [Registrar.Finish] error for a name in
	// Allow or Deny that no registered tool has.
	ErrUnknownTool = errors.New("policy: unknown tool")
	// ErrUnknownToolset is wrapped by the [Registrar.Finish] error for a name
	// in Toolsets that no [Registrar.Toolset] call declared.
	ErrUnknownToolset = errors.New("policy: unknown toolset")
)

const notCreated = "policy: Registrar not created by NewRegistrar"

// Registrar collects tools under a [Policy], validates the policy against
// them, and installs the allowed ones on any number of servers. It holds no
// server, so a server's instructions can be built from [Registrar.Exposed]
// before the server exists, and one registrar serves a server built per
// request.
//
// The sequence is [NewRegistrar], [AddTool] for every tool,
// [Registrar.Finish], then [Registrar.Install] for each server. Every tool a
// server offers must go through [AddTool]: a tool added straight to an
// [mcp.Server] bypasses the policy. A zero Registrar is not usable. All
// methods are safe for concurrent use.
type Registrar struct {
	reg     *registry
	toolset string // empty for the root registrar, whose tools are core tools
}

// registry is the state a root registrar and its scoped registrars share. The
// mutex is held for the whole of every method that touches it, except that
// Install releases it before it adds tools to a server.
type registry struct {
	mu sync.RWMutex

	// The frozen policy: copies of the caller's slices.
	classes  map[Class]bool
	toolsets map[string]bool // nil selects every toolset
	allow    map[string]bool
	deny     map[string]bool

	declared   map[string]bool // toolsets named by Toolset
	tools      map[string]bool // registered name to exposed
	installers []func(*mcp.Server)
	shadow     *mcp.Server // created on first use
	finished   bool
	finishErr  error
}

// NewRegistrar returns a registrar for p. It returns the [Policy.Validate]
// error for an invalid policy, and copies p, so changing p afterwards changes
// nothing.
func NewRegistrar(p *Policy) (*Registrar, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	reg := &registry{
		classes:  make(map[Class]bool, len(p.Classes)),
		allow:    setOf(p.Allow),
		deny:     setOf(p.Deny),
		declared: map[string]bool{},
		tools:    map[string]bool{},
	}
	for _, c := range p.Classes {
		reg.classes[c] = true
	}
	if len(p.Toolsets) > 0 {
		reg.toolsets = setOf(p.Toolsets)
	}
	return &Registrar{reg: reg}, nil
}

// registry returns the shared state, and panics for a registrar that
// NewRegistrar did not make.
func (r *Registrar) registry() *registry {
	if r == nil || r.reg == nil {
		panic(notCreated)
	}
	return r.reg
}

// Toolset returns a registrar that adds tools to the named toolset and shares
// its state with r. A tool added through r itself belongs to no toolset: it
// is a core tool and toolset selection never hides it. The name must match
// [a-z][a-z0-9_-]*. Toolset panics on a scoped registrar, after
// [Registrar.Finish], and for an invalid name.
func (r *Registrar) Toolset(name string) *Registrar {
	reg := r.registry()
	reg.mu.Lock()
	defer reg.mu.Unlock()
	switch {
	case r.toolset != "":
		panic(fmt.Sprintf("policy: Toolset(%q) on a scoped registrar", name))
	case reg.finished:
		panic(fmt.Sprintf("policy: Toolset(%q) after Finish", name))
	case !validIdent(name):
		panic(fmt.Sprintf("policy: invalid toolset name %q, want [a-z][a-z0-9_-]*", name))
	}
	reg.declared[name] = true
	return &Registrar{reg: reg, toolset: name}
}

// AddTool checks a tool, decides whether the policy exposes it, and keeps what
// [Registrar.Install] needs to add it to a server. It takes the arguments of
// [mcp.AddTool] plus the class, and it derives the tool's schemas the same
// way, on a private server, whether or not the tool is exposed: a schema the
// SDK rejects panics here under every policy.
//
// AddTool keeps a copy of t (name, annotations with their pointer hints,
// Meta and Icons), so changing t afterwards changes nothing. Schemas in t are
// shared, so do not change them after the call. The copy of Meta is one level
// deep.
//
// AddTool panics on a nil or nameless tool, a nil handler, a nil or invalid
// class, nil annotations or annotations that do not fit the class (see
// [Check]), a name that is already registered (exposed or hidden), and a call
// after [Registrar.Finish].
func AddTool[In, Out any](r *Registrar, c Class, t *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	reg := r.registry()
	reg.mu.Lock()
	defer reg.mu.Unlock()
	switch {
	case reg.finished:
		panic("policy: AddTool after Finish")
	case t == nil:
		panic("policy: AddTool: nil tool")
	case t.Name == "":
		panic("policy: AddTool: tool has no name")
	case h == nil:
		panic(fmt.Sprintf("policy: AddTool %q: nil handler", t.Name))
	}
	if err := Check(c, t.Annotations); err != nil {
		panic(fmt.Sprintf("policy: AddTool %q: %v", t.Name, err))
	}
	if _, dup := reg.tools[t.Name]; dup {
		panic(fmt.Sprintf("policy: AddTool %q: duplicate tool name", t.Name))
	}

	checkSchemas(reg, t, h)
	exposed := reg.decide(c, r.toolset, t.Name)
	reg.tools[t.Name] = exposed
	if exposed {
		tt := copyTool(t)
		reg.installers = append(reg.installers, func(s *mcp.Server) { mcp.AddTool(s, &tt, h) })
	}
}

// checkSchemas adds tool to the shadow server and removes it again, which
// panics when the SDK cannot derive the tool's schemas. The SDK copies the tool
// before it derives (go-sdk v1.8.0 mcp/server.go:366), so the caller's tool is
// not changed.
func checkSchemas[In, Out any](reg *registry, tool *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	if reg.shadow == nil {
		reg.shadow = mcp.NewServer(&mcp.Implementation{Name: "ruori-policy-check", Version: "v0"}, nil)
	}
	mcp.AddTool(reg.shadow, tool, h)
	reg.shadow.RemoveTools(tool.Name)
}

// decide reports whether the policy exposes a tool, from the tool's own class,
// toolset and name only: never from what else is registered.
func (reg *registry) decide(c Class, toolset, name string) bool {
	switch {
	case !reg.classes[c]:
		return false
	case toolset != "" && reg.toolsets != nil && !reg.toolsets[toolset]:
		return false
	case len(reg.allow) > 0 && !reg.allow[name]:
		return false
	default:
		return !reg.deny[name]
	}
}

// copyTool returns a copy of t whose name, annotations (with their pointer
// hints), Meta and Icons the caller cannot reach. Schemas are shared.
func copyTool(t *mcp.Tool) mcp.Tool {
	tt := *t
	if t.Annotations != nil {
		a := *t.Annotations
		if a.DestructiveHint != nil {
			a.DestructiveHint = new(*a.DestructiveHint)
		}
		if a.OpenWorldHint != nil {
			a.OpenWorldHint = new(*a.OpenWorldHint)
		}
		tt.Annotations = &a
	}
	tt.Meta = maps.Clone(t.Meta)
	tt.Icons = slices.Clone(t.Icons)
	for i := range tt.Icons {
		tt.Icons[i].Sizes = slices.Clone(tt.Icons[i].Sizes)
	}
	return tt
}

// Finish validates the policy's Allow, Deny and Toolsets against everything
// that was registered, and freezes the registrar: [AddTool] and
// [Registrar.Toolset] panic afterwards. The error joins every Allow or Deny
// name that no tool has ([ErrUnknownTool]) and every toolset that no
// [Registrar.Toolset] call declared ([ErrUnknownToolset]), so one run shows
// every typo. Later calls return the same result. A policy that exposes no
// tool is not an error.
func (r *Registrar) Finish() error {
	reg := r.registry()
	reg.mu.Lock()
	defer reg.mu.Unlock()
	if reg.finished {
		return reg.finishErr
	}
	var errs []error
	for _, l := range []struct {
		list  string
		names map[string]bool
	}{{"allow", reg.allow}, {"deny", reg.deny}} {
		for _, name := range slices.Sorted(maps.Keys(l.names)) {
			if _, ok := reg.tools[name]; !ok {
				errs = append(errs, fmt.Errorf("%w: %q in %s", ErrUnknownTool, name, l.list))
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(reg.toolsets)) {
		if !reg.declared[name] {
			errs = append(errs, fmt.Errorf("%w: %q in toolsets", ErrUnknownToolset, name))
		}
	}
	reg.finished = true
	reg.finishErr = errors.Join(errs...)
	return reg.finishErr
}

// Install adds every exposed tool to s. It panics, before it adds anything,
// when s is nil and unless [Registrar.Finish] has returned nil, so no tool
// reaches a server before the policy is validated, and a failed or missing
// Finish leaves nothing on a server. It can be called for any number of
// servers, concurrently. A tool that is not exposed is on no server, so a
// client that calls it gets the SDK's unknown-tool error. Install does not
// hold the registrar's lock while it adds tools to s, so code the server runs
// meanwhile (its logger, for one) may call Finish, Install and the queries
// without deadlocking.
func (r *Registrar) Install(s *mcp.Server) {
	for _, install := range r.finishedInstallers(s) {
		install(s)
	}
}

// finishedInstallers returns the installers once Finish has returned nil. The
// list cannot change after Finish (AddTool panics then), so the caller runs it
// without the lock.
func (r *Registrar) finishedInstallers(s *mcp.Server) []func(*mcp.Server) {
	reg := r.registry()
	reg.mu.RLock()
	defer reg.mu.RUnlock()
	if s == nil {
		panic("policy: Install of a nil server")
	}
	if !reg.finished || reg.finishErr != nil {
		panic("policy: Install before a successful Finish")
	}
	return reg.installers
}

// IsExposed reports whether a registered tool is exposed. The answer is final
// after [Registrar.Finish]. An unknown name is not exposed.
func (r *Registrar) IsExposed(name string) bool {
	reg := r.registry()
	reg.mu.RLock()
	defer reg.mu.RUnlock()
	return reg.tools[name]
}

// Exposed returns the sorted names of the exposed tools, in a new slice. Use
// it to build server instructions and prompt lists before the server exists.
func (r *Registrar) Exposed() []string { return r.names(true) }

// Hidden returns the sorted names of the registered tools the policy does not
// expose, in a new slice, for the startup log.
func (r *Registrar) Hidden() []string { return r.names(false) }

func (r *Registrar) names(exposed bool) []string {
	reg := r.registry()
	reg.mu.RLock()
	defer reg.mu.RUnlock()
	var names []string
	for name, e := range reg.tools {
		if e == exposed {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}
