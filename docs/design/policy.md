# policy

Design note for `github.com/tphakala/ruori/policy`. It is reviewed before the code is written; the tests pin the rules below. It covers the whole package: classes, presets and access levels (first), then the registrar.

## Purpose

A server that exposes tools to a model should expose only the tools its operator allows, and should say so before a client connects: in the startup log, in the server instructions and in the prompt list. The sibling servers solve this three ways (a read-only check inside each handler, a registrar that refuses at call time, registration code that skips write tools), and each has its own copy of the annotation helpers. `policy` is one design:

- every tool is registered with an explicit class, and its annotations are checked against the class when it is registered;
- a `Policy` (classes, toolsets, allow and deny lists) decides which tools are exposed;
- the allowed tools are installed on a server, and the others never reach it, so `tools/list` does not show them and a call to one is an unknown-tool error.

## Flow: collect, validate, install

The `Registrar` holds no server. `mcp.ServerOptions` is fixed when the server is created (go-sdk v1.8.0 `mcp/server.go:46`, the `opts` field), so a server's instructions must be known before `mcp.NewServer`, and a server that builds one `*mcp.Server` per HTTP request needs one registrar that serves many servers.

1. `NewRegistrar(p)` takes the policy by pointer, validates it and copies its slices. `Policy` is 96 bytes, above the 80 bytes the project's linter allows for a value parameter, so `Validate`, `String` and `NewRegistrar` take a `*Policy`, and a nil policy is an error.
2. `AddTool` (once per tool) runs ruori's checks, derives the tool's schemas through the SDK on a private shadow server and removes the tool from it again, decides whether the tool is exposed, and keeps a copy of the tool and an installer for it when it is.
3. `Finish` checks every name in `Allow`, `Deny` and `Toolsets` against the full set that was offered, and returns every unknown name in one error.
4. `Exposed`, `Hidden` and `IsExposed` report the decision, so the server can build its instructions and prompt list.
5. `Install(s)` adds every exposed tool to `s`. It can be called any number of times, concurrently, for different servers.

```go
r, err := policy.NewRegistrar(&policy.Policy{Classes: access.Classes()})
// handle err
policy.AddTool(r, policy.Read, listTool, listHandler)
policy.AddTool(r.Toolset("ipam"), policy.Delete, deleteTool, deleteHandler)
if err := r.Finish(); err != nil {
	// fail startup: a typo in a deny list must not expose a tool
}
instructions := buildInstructions(r.Exposed())
s := mcp.NewServer(impl, &mcp.ServerOptions{Instructions: instructions})
r.Install(s)
```

`Install` panics, before it adds anything, unless `Finish` returned nil, and when its server is nil. That is a programmer error (an ignored `Finish` error or a wrong call order), so it fails closed and loudly, and it never installs part of the set because of a missing or failed `Finish`. A failure midway is not expected either: each installer repeats a call that already succeeded on the shadow server with the same handler and a copy of the same tool, and `Install` does not catch a panic from the SDK.

### Why the shadow server

`mcp.AddTool` derives the input and output schema from the handler's types and panics when it cannot (go-sdk v1.8.0 `mcp/server.go:603-609`; the `panic` in `AddTool`). Every tool goes through it on the shadow server at `AddTool`, hidden or not. So a schema panic fires at the registration call site whatever the policy says, and an operator who widens access never meets a startup panic that a narrower policy hid. The shadow server is created on first use and each tool is removed from it at once. The shadow add does not change the caller's tool, because the SDK copies the tool before it derives (go-sdk v1.8.0 `mcp/server.go:366`).

### Why no call-time gate

An earlier draft refused hidden tools again at call time. With `Install` gated on `Finish`, hidden tools are on no server at all, and the SDK answers a call to one with an unknown-tool error. A gate in front of a handler that is never installed could not fire, so it is not there. There is no refuse-only mode in v0.1.0, where a tool stays listed and refuses at call time; it could be added later as a `Policy` field.

## Classes: open and sealed

```go
type Base uint8 // Read, Write, Delete
type Class interface { Name() string; Base() Base; isClass() }
func Custom(name string, base Base) Class
```

`Read`, `Write` and `Delete` are `Base` constants that implement `Class`, so the common call is `policy.AddTool(r, policy.Read, t, h)`. A server defines more classes on those three bases with `Custom`, for example `operate := policy.Custom("operate", policy.Write)`. A class carries a name and a base. The base fixes the annotation predicate. A policy enables a class by identity: `operate` is enabled only when `operate` is in `Policy.Classes`.

Why open instead of a closed enum:

- Domain-specific scopes stay out of ruori (`docs/plan.md`, "Not shared"). A closed enum would make ruori own every server's extra scope names and need a release for each.
- The interface is sealed (`isClass` is unexported), so ordinary implementations stay out, and `Check` and `Policy.Validate` reject a type that embeds `Class` to get around that, and `ParseClass` skips it, so only `Base` and `Custom` classes are ever used; there is no global registry: `ParseClass(s, custom...)` takes the server's own vocabulary as arguments.
- Changing a `uint8` enum into an interface later would break every variable of type `policy.Class`, even though call sites that use the constants would survive.

`Custom` panics on a name outside `[a-z][a-z0-9_-]*`, on a built-in name (`read`, `write`, `delete`) and on an invalid base. Two `Custom` values with the same name and base are equal. `Policy.Validate` rejects two classes with the same name and different bases. `Access` levels are defined over the three bases only, so adding a custom class never changes what an existing level enables.

## Annotation predicates

`Check(c, a)` reports whether the annotations fit the class's base. A class is declared, not inferred, so a preset can fit more than one class.

| Base | Required |
|---|---|
| `Read` | `ReadOnlyHint` true; `DestructiveHint` nil or false |
| `Write` | `ReadOnlyHint` false; `DestructiveHint` any |
| `Delete` | `ReadOnlyHint` false; `DestructiveHint` set and true |

A nil class, a class that is neither a `Base` nor made by `Custom`, an invalid base and nil annotations are errors. `AddTool` panics on the error.

## Presets

`AnnotateRead`, `AnnotateCreate`, `AnnotateUpdate` and `AnnotateDelete` take the title and return a fresh `*mcp.ToolAnnotations` on every call, with `OpenWorldHint` true: every sibling server talks to an external system, and the doc tells a local tool to set it to `new(false)`.

| Preset | ReadOnlyHint | DestructiveHint | IdempotentHint |
|---|---|---|---|
| `AnnotateRead` | true | nil | false |
| `AnnotateCreate` | false | false | false |
| `AnnotateUpdate` | false | true | true |
| `AnnotateDelete` | false | true | true |

`AnnotateUpdate` also passes the `Delete` predicate, because the predicate looks at the hints only. The class the caller declares is what the policy uses.

## Access levels

`Access` is `read`, `write` or `full`. `Classes()` returns a new slice: `read` gives `[Read]`, `write` gives `[Read, Write]`, `full` gives `[Read, Write, Delete]`. "Delete requires write" is a rule about a server's environment grammar and is left to the server.

`ResolveAccess(level, readOnly, def)` maps a server's new access setting and its legacy read-only flag onto one level. The result is `level` when it is set (the zero value means unset), else `AccessRead` when `*readOnly` is true, else `def`. A non-nil `readOnly` must agree with the result: `*readOnly == (result == AccessRead)`, otherwise the settings conflict and the result is an error. An invalid `level` or `def` is an error, checked whether or not it ends up as the result, so a programmer error does not depend on the environment.

## Policy and the exposure decision

```go
type Policy struct { Classes []Class; Toolsets, Allow, Deny []string }
```

`Validate` (a pointer method) returns every problem it finds, joined: a nil policy, no classes, a nil, invalid or foreign class, an empty entry in a list, a name in both `Allow` and `Deny`, and one class name used with two bases. A policy that exposes no tools is valid.

A tool on the root registrar is a core tool and is never hidden by toolset selection. `r.Toolset("ipam")` returns a registrar scoped to that toolset that shares state with the root. An empty `Policy.Toolsets` means all. The decision for a tool, in order: its class is in `Classes`, then its toolset is selected (or it is core), then `Allow` is empty or holds its name, then `Deny` does not hold its name. Matching is exact and case sensitive. `Allow` and `Deny` apply to core tools too.

The decision uses only the tool's own name, class and toolset and the policy, so it does not depend on registration order or on which other tools exist.

## Errors versus panics

Panics, all programmer errors that fail at the registration call site:

- a nil or zero-value `Registrar`;
- a nil or nameless tool, or a nil handler;
- a nil, invalid or foreign class (a type that embeds `Class`);
- nil annotations, or annotations that do not fit the class;
- a duplicate tool name, hidden or exposed (the SDK would silently replace the first tool, and a hidden first copy must not change what a later one exposes);
- `AddTool` or `Toolset` after `Finish`;
- `Toolset` on a scoped registrar, and an invalid toolset name;
- `Install` with a nil server or before a successful `Finish`.

Errors, which an operator can cause and so are returned:

- from `NewRegistrar`, the `Policy.Validate` error;
- from `Finish`, every unknown tool name in `Allow` or `Deny` and every unknown toolset, joined with `errors.Join`. `errors.Is` matches `ErrUnknownTool` and `ErrUnknownToolset`.

## Concurrency

One `sync.RWMutex` guards the registry: the write lock for the whole of `AddTool` (including the SDK calls), `Toolset` and `Finish`, the read lock for the queries. `Install` takes the read lock only to check that `Finish` succeeded and to read the installer list, which cannot change after `Finish`; it adds the tools to the server without the lock, so code the server runs meanwhile, such as its logger, can call `Finish`, `Install` and the queries without deadlocking. Concurrent `Install` calls for per-request servers do not wait for each other. `AddTool` copies the tool (name, annotations and their pointer hints, `Meta`, `Icons`), so a caller who changes its tool afterwards changes nothing that was checked. Schemas are copied by reference: do not change a tool's schemas after `AddTool`. The `Meta` map is copied one level deep, so its values are shared.

## Invariants

1. Exposure depends only on the tool itself and the policy. It does not depend on registration order or on which other tools exist.
2. Registration does not depend on the policy. A tool set that registers at `read` registers at `full`.
3. Nothing reaches a server before the configuration is validated, and only exposed tools ever do.
4. What is installed is what was checked. Changing the caller's `*mcp.Tool` or the `Policy` slices after the call changes neither `Install` nor `Exposed`.
5. One registrar serves many servers, concurrently, each with the same exposed set.
6. New classes never change what an existing `Access` level enables.

## Mapping a server onto the policy

A server keeps its own environment variable names. The mappings below are the intended use, and they are NOT MEASURED against those servers' code.

solidserver-mcp: `SOLIDSERVER_ACCESS` goes through `ParseAccess` when it is non-empty, `SOLIDSERVER_READ_ONLY` through `strconv.ParseBool` into a `*bool`, and `ResolveAccess(level, ro, policy.AccessFull)` gives the access level. `SOLIDSERVER_TOOLSETS` becomes `Policy.Toolsets` and `SOLIDSERVER_DISABLED_TOOLS` becomes `Policy.Deny`. At startup the server builds one registrar, registers every toolset (`Register*Tools(r.Toolset("ipam"), ...)`) and the doctor tool on the root, calls `Finish`, builds its instructions from `Exposed()` and filters its prompts with `IsExposed`. Its server factory creates `mcp.NewServer(impl, &mcp.ServerOptions{Instructions: instr})` and calls `r.Install(s)`, so the per-request factory keeps working.

centreon-mcp-go: it defines `operate`, `apply` and `admin` with `policy.Custom` on the base that matches their annotations, and parses `MCP_SCOPES` with `policy.ParseClass(s, operate, apply, admin)`. The conflict between `MCP_READ_ONLY` and `MCP_SCOPES` is that server's own rule, because it depends on its environment grammar: read-only set together with any classes other than exactly `[Read]` is a conflict.

## Limits

- A consumer that adds tools straight to the `*mcp.Server` bypasses the registrar. The package says every tool goes through `AddTool`; a server can test it by comparing `mcptest.ListTools` with `Exposed()`.
- `Install` derives each tool's schema again for every server, as the SDK does for each `mcp.AddTool`.
- The go-sdk behaviors above are checked against v1.8.0 only.
