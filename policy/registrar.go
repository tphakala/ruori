package policy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/fence"
	"github.com/tphakala/ruori/internal/toolname"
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
// The sequence is [NewRegistrar], [AddTool] for every tool and
// [Registrar.Use] for each call hook, [Registrar.Finish], then
// [Registrar.Install] for each server. Install seals each server: only the
// exposed tools are listed or callable on it, so a tool added to it some other
// way (with [mcp.AddTool] or [mcp.Server.AddTool]) under a name the policy does
// not expose is neither. Install also makes each server fence the errors it
// returns, with the fence given to [NewRegistrar], and runs the call hooks
// around every call to an exposed tool. A server that Install never saw has
// none of these. A zero Registrar is not usable. All methods are safe for
// concurrent use.
type Registrar struct {
	reg     *registry
	toolset string // empty for the root registrar, whose tools are core tools
}

// registry is the state a root registrar and its scoped registrars share. The
// mutex is held for the whole of every method that touches it, except that
// Install and Tools read what they need under it and release it before they
// work with a server.
type registry struct {
	mu sync.RWMutex

	// The frozen policy: copies of the caller's slices.
	classes  map[Class]bool
	toolsets map[string]bool // nil selects every toolset
	allow    map[string]bool
	deny     map[string]bool
	confirm  map[Class]bool

	declared   map[string]bool // toolsets named by Toolset
	tools      map[string]toolEntry
	installers []func(*mcp.Server)
	cache      *mcp.SchemaCache // used by the shadow server and by servers given SchemaCache
	fenceMW    mcp.Middleware   // from the fence NewRegistrar was given
	shadow     *mcp.Server      // holds every registered tool; created on first use
	finished   bool
	finishErr  error

	// questions holds what the users of every server are being asked. It has
	// its own lock.
	questions *questions

	// hooks holds the call hooks [Registrar.Use] added, in order. Use cannot
	// add after Finish, so nothing changes the slice then.
	hooks []CallHook

	// exposedSet holds the exposed names and their classes. Finish builds it
	// once, when it succeeds, and nothing changes it afterwards, so the seal
	// and the call hooks read it without the lock.
	exposedSet map[string]Class
}

// toolEntry is what the registry keeps per registered name.
type toolEntry struct {
	class   Class
	exposed bool
}

// NewRegistrar returns a registrar for p whose servers fence the errors
// they return with f. It returns the [Policy.Validate] error for an invalid policy,
// and copies p, so changing p afterwards changes nothing.
//
// [Registrar.Install] adds [fence.Fence.Middleware] of f to every server, so
// the text of an error a tool handler or a call hook returns, or the SDK
// returns for a tool call, reaches the client inside the fence, and so does the
// text of an error from any other request on that server, such as a resource
// read. The text of a
// [fence.RefusalError], a [fence.MarshalError] or a bare protocol error is the
// server's own and stays unfenced, so a handler does not build a protocol error
// from upstream text; it answers with [fence.Refuse] to say something in the
// server's own voice. A server that returns only local data
// passes a fence of its own name.
//
// NewRegistrar panics, before it looks at p, on a nil or zero-value f.
func NewRegistrar(p *Policy, f *fence.Fence) (*Registrar, error) {
	fenceMW := f.Middleware()
	if err := p.Validate(); err != nil {
		return nil, err
	}
	reg := &registry{
		classes:   setOf(p.Classes),
		allow:     setOf(p.Allow),
		deny:      setOf(p.Deny),
		confirm:   setOf(p.Confirm),
		declared:  map[string]bool{},
		tools:     map[string]toolEntry{},
		cache:     mcp.NewSchemaCache(),
		fenceMW:   fenceMW,
		questions: &questions{open: map[string]*question{}},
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
// way, on a private server that keeps the derived tool (for
// [Registrar.Tools]) and uses the registrar's schema cache (see
// [Registrar.SchemaCache]), whether or not the tool is exposed: a schema the
// SDK rejects panics here under every policy.
//
// AddTool keeps a copy of t (name, annotations with their pointer hints,
// Meta and Icons), so changing t afterwards changes nothing. Schemas in t are
// shared, so do not change them after the call. The copy of Meta is one level
// deep.
//
// The error the handler returns goes through [fence.Inspectable] before go-sdk
// reads it: go-sdk reads the text of a typed handler's error in SetError,
// before any middleware runs and with no recover (go-sdk v1.9.1
// mcp/server.go:450-455, mcp/protocol.go:409-412), so an error that holds a
// nil pointer, such as an errors.Join with a nil *jsonrpc.Error, would take the
// server down. Hooks and middleware see the inspected error.
//
// Every failure of the handler is then marked: a returned error, unless it is a
// bare non-nil *jsonrpc.Error, and an error result the handler builds record a
// [*HandlerError], so a hook can tell them from an argument the SDK refused.
// The handler's result is copied, not changed. An error it recorded with
// SetError goes through fence.Inspectable too.
//
// A tool of a class that [Policy].Confirm covers asks the user before the
// handler runs, once the SDK has accepted the arguments. The handler gets a copy
// of the request without the answer. The question shows the arguments as JSON,
// with the defaults of the tool's schema, and a call that takes more than 16 KiB
// to show is refused.
//
// AddTool panics on a nil tool, a name that is not a valid MCP tool name (1 to
// 128 bytes of ASCII letters, digits, "_", "-" and "."), a nil handler, a nil
// or invalid class, nil annotations or annotations that do not fit the class
// (see [Check]), an input schema that has no JSON, a name that is already
// registered (exposed or hidden), and a call after [Registrar.Finish].
func AddTool[In, Out any](r *Registrar, c Class, t *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	reg := r.registry()
	reg.mu.Lock()
	defer reg.mu.Unlock()
	switch {
	case reg.finished:
		panic("policy: AddTool after Finish")
	case t == nil:
		panic("policy: AddTool: nil tool")
	}
	if err := toolname.Check(t.Name); err != nil {
		panic(fmt.Sprintf("policy: AddTool %q: invalid tool name: %v", t.Name, err))
	}
	if h == nil {
		panic(fmt.Sprintf("policy: AddTool %q: nil handler", t.Name))
	}
	if err := Check(c, t.Annotations); err != nil {
		panic(fmt.Sprintf("policy: AddTool %q: %v", t.Name, err))
	}
	if _, dup := reg.tools[t.Name]; dup {
		panic(fmt.Sprintf("policy: AddTool %q: duplicate tool name", t.Name))
	}

	h = markFailures(h)

	tt := copyTool(t)
	schema, err := json.Marshal(tt.InputSchema)
	if err != nil {
		panic(fmt.Sprintf("policy: AddTool %q: input schema: %v", t.Name, err))
	}
	// The policy lists c itself, or the built-in class c is based on: a class
	// left out of Confirm by mistake would run its tools unasked.
	if reg.confirm[c] || reg.confirm[c.Base()] {
		h = confirmed(&tt, schema, reg.questions, h)
	}
	if reflect.TypeFor[In]() == reflect.TypeFor[any]() && tt.InputSchema == nil {
		// The SDK would put a new *jsonschema.Schema here on every call
		// (go-sdk v1.9.1 mcp/server.go:392-394), and a schema cache stores each
		// provided pointer (:599-603), so one entry would be added for every
		// server Install is called for. A map is remarshaled each time and
		// never stored (:582-586, :599-603), and it lists as the same
		// {"type":"object"}.
		tt.InputSchema = map[string]any{"type": "object"}
	}
	checkSchemas(reg, &tt, h)
	exposed := reg.decide(c, r.toolset, t.Name)
	reg.tools[t.Name] = toolEntry{class: c, exposed: exposed}
	if exposed {
		reg.installers = append(reg.installers, func(s *mcp.Server) { mcp.AddTool(s, &tt, h) })
	}
}

// checkSchemas adds tool to the shadow server, which panics when the SDK
// cannot derive the tool's schemas. The shadow server keeps the tool, so
// [Registrar.Tools] can list it. The SDK copies the tool before it derives
// (go-sdk v1.9.1 mcp/server.go:389), so the caller's tool is not changed.
func checkSchemas[In, Out any](reg *registry, tool *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	if reg.shadow == nil {
		reg.shadow = mcp.NewServer(&mcp.Implementation{Name: "ruori-policy-check", Version: "v0"},
			&mcp.ServerOptions{SchemaCache: reg.cache})
	}
	mcp.AddTool(reg.shadow, tool, h)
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
// that was registered, and freezes the registrar: [AddTool],
// [Registrar.Toolset] and [Registrar.Use] panic afterwards. The error joins
// every Allow or Deny name that no tool has ([ErrUnknownTool]), every toolset
// that no [Registrar.Toolset] call declared ([ErrUnknownToolset]), and every
// tool whose class has the name of a class in Classes or Confirm but another
// base or other required hints, which would otherwise be hidden, or run unasked,
// without a word, so one run shows every mistake. That last error matches neither
// sentinel. Later calls return the same result. A policy that exposes no tool is
// not an error.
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
	errs = append(errs, reg.classConflicts()...)
	reg.finished = true
	reg.finishErr = errors.Join(errs...)
	if reg.finishErr == nil {
		reg.exposedSet = map[string]Class{}
		for name, e := range reg.tools {
			if e.exposed {
				reg.exposedSet[name] = e.class
			}
		}
	}
	return reg.finishErr
}

// classConflicts returns an error for every registered tool whose class has the
// name of a class in the policy's Classes or Confirm but another definition.
func (reg *registry) classConflicts() []error {
	listed := make(map[string]Class, len(reg.classes)+len(reg.confirm))
	for _, classes := range []map[Class]bool{reg.classes, reg.confirm} {
		for c := range classes {
			listed[c.Name()] = c
		}
	}
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(reg.tools)) {
		c := reg.tools[name].class
		if p, ok := listed[c.Name()]; ok && p != c {
			errs = append(errs, fmt.Errorf("policy: tool %q has class %s with %s, but the policy's class of that name has %s",
				name, c.Name(), definition(c), definition(p)))
		}
	}
	return errs
}

// Install seals s, makes it fence its errors, runs the call hooks around every
// call to an exposed tool, and adds every exposed tool to it. It panics, before
// it touches s, when s is nil and unless [Registrar.Finish] has returned nil, so
// no tool reaches a server before the policy is validated, and a failed or
// missing Finish leaves nothing on a server.
//
// Install adds one receiving middleware that is the seal, then the fence
// middleware of [NewRegistrar] (see [fence.Fence.Middleware] for what it
// fences), then, when [Registrar.Use] added hooks, the hooks (see [CallHook]).
// The seal is the outer one and answers a hidden name before the fence sees the
// call, and the hooks run inside the fence, so what a hook returns is fenced
// like what a handler returns. When [Policy].Confirm lists a class, a last part
// inside the hooks makes a refusal of a question that the SDK could not put to a
// client of an older protocol. The seal's refusal is a bare protocol error, which
// the fence leaves as it is, so the order does not change what a client sees. The
// fence covers every request method: the error of a resource read or a prompt
// on s is fenced too, and so is the error of a tool added to s under an exposed
// name, which the seal lets through (see below).
//
// The seal is receiving middleware that lists only the exposed tools and
// refuses a call to any other name with the SDK's unknown-tool error, whatever
// put the tool on the server. A tool that is not exposed is also on no server
// through Install, so a call to it is refused either way. The seal checks
// names only: a tool added to s under an exposed name replaces the registered
// one, and the seal lets it through, without a question to the user whatever
// [Policy].Confirm says. It filters each page after the SDK has
// cut the page (go-sdk v1.9.1 mcp/server.go:1040-1046), so a server with a small
// [mcp.ServerOptions] PageSize can answer a page with fewer tools than the
// page size, or none, together with a cursor; a client that follows cursors
// sees the same set.
//
// Install can be called for any number of servers, concurrently, and more than
// once for one server: the tools are replaced, and the stack of the latest
// Install of this registrar handles each call while the stack of an earlier
// Install of it passes the call through, so a call is sealed, fenced and hooked
// once, unless a hook passes next a context without its values (see
// [CallHook]). For a server built per request, pass [Registrar.SchemaCache] in
// [mcp.ServerOptions] so the server finds the schemas the registrar derived,
// except a schema given as a map, such as the one an any-input tool gets, which
// each server resolves itself. Install does not hold the registrar's lock
// while it adds to s, so code the server runs meanwhile (its logger, for one)
// may call Finish, Install and the queries without deadlocking.
func (r *Registrar) Install(s *mcp.Server) {
	f := r.finishedState(s)
	s.AddReceivingMiddleware(f.stack)
	for _, install := range f.installers {
		install(s)
	}
}

// frozen is what Install needs from a finished registry. Nothing in it
// changes after Finish, so Install uses it without the lock.
type frozen struct {
	installers []func(*mcp.Server)
	stack      mcp.Middleware
}

// finishedState returns the frozen state once Finish has returned nil.
func (r *Registrar) finishedState(s *mcp.Server) frozen {
	reg := r.registry()
	reg.mu.RLock()
	defer reg.mu.RUnlock()
	if s == nil {
		panic("policy: Install of a nil server")
	}
	if !reg.finished || reg.finishErr != nil {
		panic("policy: Install before a successful Finish")
	}
	return frozen{
		installers: reg.installers,
		stack:      stack(stackKey{reg}, reg.exposedSet, reg.fenceMW, reg.hooks, len(reg.confirm) > 0),
	}
}

// stackKey marks a call's context once a registrar's stack has taken it, so
// the stack of an earlier Install of the same registrar on the same server
// passes the call through.
// The key holds the registry, so another registrar's stack on the same server
// is not skipped.
type stackKey struct{ reg *registry }

// stack returns the one receiving middleware [Registrar.Install] adds: the
// seal, then the fence middleware, then the call hooks when there are any, then
// [unanswered] when a tool may ask the user, the seal outermost. When the context
// already carries key, an outer copy of this stack is handling the call, and the
// call goes straight to next.
func stack(key stackKey, exposed map[string]Class, fenceMW mcp.Middleware, hooks []CallHook, asks bool) mcp.Middleware {
	layers := []mcp.Middleware{seal(exposed), fenceMW}
	if len(hooks) > 0 {
		layers = append(layers, callHooks(exposed, hooks))
	}
	if asks {
		layers = append(layers, unanswered)
	}
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		h := next
		for _, layer := range slices.Backward(layers) {
			h = layer(h)
		}
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if ctx.Value(key) != nil {
				return next(ctx, method, req)
			}
			return h(context.WithValue(ctx, key, true), method, req)
		}
	}
}

// The method names the seal acts on, from go-sdk v1.9.1 mcp/protocol.go:2412
// and :2426.
const (
	methodCallTool  = "tools/call"
	methodListTools = "tools/list"
)

// seal returns middleware that hides every tool outside exposed. It reads
// exposed without a lock and never changes it.
func seal(exposed map[string]Class) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			switch method {
			case methodCallTool:
				if err := checkCall(exposed, req); err != nil {
					return nil, err
				}
			case methodListTools:
				res, err := next(ctx, method, req)
				if err != nil {
					return res, err
				}
				return filterList(exposed, res)
			}
			return next(ctx, method, req)
		}
	}
}

// checkCall returns the SDK's unknown-tool error (go-sdk v1.9.1
// mcp/server.go:1068-1072) for a call to a name outside exposed. A request that
// is not a call with params has no exposed name, so it is refused the same way.
func checkCall(exposed map[string]Class, req mcp.Request) error {
	name := ""
	if call, ok := req.(*mcp.CallToolRequest); ok && call != nil && call.Params != nil {
		name = call.Params.Name
	}
	if _, ok := exposed[name]; ok {
		return nil
	}
	return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("unknown tool %q", name)}
}

// filterList returns a copy of a tools/list result that holds only the tools
// in exposed. The SDK's result is not changed. A result of another type is an
// error, so a listing is never passed through unfiltered.
func filterList(exposed map[string]Class, res mcp.Result) (mcp.Result, error) {
	list, ok := res.(*mcp.ListToolsResult)
	if !ok || list == nil {
		return nil, fmt.Errorf("policy: seal: unexpected %T result for %s", res, methodListTools)
	}
	out := *list
	out.Tools = make([]*mcp.Tool, 0, len(list.Tools))
	for _, tool := range list.Tools {
		if tool == nil {
			continue
		}
		if _, ok := exposed[tool.Name]; ok {
			out.Tools = append(out.Tools, tool)
		}
	}
	return &out, nil
}

// IsExposed reports whether a registered tool is exposed. The answer is final
// after [Registrar.Finish]. An unknown name is not exposed.
func (r *Registrar) IsExposed(name string) bool {
	reg := r.registry()
	reg.mu.RLock()
	defer reg.mu.RUnlock()
	return reg.tools[name].exposed
}

// ClassOf returns the class a registered tool was declared with, hidden tools
// included, and false for a name that is not registered. The answer does not
// depend on the policy. A server can pin its naming rules to it, for example
// that every tool whose name starts with "delete_" is a [Delete] tool, which
// [Check] does not do: a [Write] tool may have any DestructiveHint.
func (r *Registrar) ClassOf(name string) (Class, bool) {
	reg := r.registry()
	reg.mu.RLock()
	defer reg.mu.RUnlock()
	e, ok := reg.tools[name]
	return e.class, ok
}

// Tools returns every registered tool, hidden ones included, as a client would
// list it from a server that exposes all of them: with the schemas the SDK
// derived and the annotations as they were checked. The tools are sorted by
// name and are new values on every call, so a caller can change them. The set
// does not depend on the policy.
//
// Call it after [Registrar.Finish] for the final set. It is meant for tests,
// for example to lint the whole registered set with mcptest.Lint, because
// mcptest.ListTools on a server sees only the exposed tools. It lists over an
// in-memory session, so it returns an error when ctx ends or the listing fails.
func (r *Registrar) Tools(ctx context.Context) ([]*mcp.Tool, error) {
	reg := r.registry()
	reg.mu.RLock()
	shadow := reg.shadow
	reg.mu.RUnlock()
	if shadow == nil {
		return nil, nil
	}
	tools, err := listAll(ctx, shadow)
	if err != nil {
		return nil, fmt.Errorf("policy: list registered tools: %w", err)
	}
	slices.SortFunc(tools, func(a, b *mcp.Tool) int { return strings.Compare(a.Name, b.Name) })
	return tools, nil
}

// listAll lists every tool s offers over an in-memory session, following the
// pagination, and closes the session.
func listAll(ctx context.Context, s *mcp.Server) ([]*mcp.Tool, error) {
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, serverTransport, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = ss.Close() }()
	client := mcp.NewClient(&mcp.Implementation{Name: "ruori-policy-list", Version: "v0"}, nil)
	cs, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = cs.Close() }()
	var tools []*mcp.Tool
	for tool, err := range cs.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		tools = append(tools, tool)
	}
	return tools, nil
}

// SchemaCache returns the cache the registrar derived every tool's schemas
// with. Pass it as [mcp.ServerOptions].SchemaCache to a server that
// [Registrar.Install] fills, so the server finds the schemas already derived
// instead of deriving them again, except a schema given as a map: this matters
// for a server built per request. It is the same cache for every registrar that
// shares state with r, and it is never nil.
func (r *Registrar) SchemaCache() *mcp.SchemaCache { return r.registry().cache }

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
		if e.exposed == exposed {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}
