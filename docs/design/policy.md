# policy

Design note for `github.com/tphakala/ruori/policy`. It is reviewed before the code is written; the tests pin the rules below. It covers the whole package: classes, presets and access levels (first), then the registrar.

## Purpose

A server that exposes tools to a model should expose only the tools its operator allows, and should say so before a client connects: in the startup log, in the server instructions and in the prompt list. The sibling servers solve this three ways (a read-only check inside each handler, a registrar that refuses at call time, registration code that skips write tools), and each has its own copy of the annotation helpers. `policy` is one design:

- every tool is registered with an explicit class, and its annotations are checked against the class when it is registered;
- a `Policy` (classes, toolsets, allow and deny lists) decides which tools are exposed;
- the allowed tools are installed on a server, and the others never reach it, so `tools/list` does not show them and a call to one is an unknown-tool error;
- `Install` seals the server, so a tool added to it some other way under a name the policy does not expose is neither listed nor callable;
- `Install` also makes the server fence the errors it returns, except the server's own words (a `fence.Refuse` or `fence.RefuseWith` refusal, whose reason is unfenced and whose detail is fenced, a fence marshal error, a bare protocol error), so upstream text in an error reaches the client as data;
- `Use` adds a call hook that runs around every call to an exposed tool, inside the seal and the fence, with the tool's name and class.

## Flow: collect, validate, install

The `Registrar` holds no server. `mcp.ServerOptions` is fixed when the server is created (go-sdk v1.9.1 `mcp/server.go:66`, the `opts` field), so a server's instructions must be known before `mcp.NewServer`, and a server that builds one `*mcp.Server` per HTTP request needs one registrar that serves many servers.

1. `NewRegistrar(p, f)` takes the policy by pointer, validates it and copies its slices, and takes the `*fence.Fence` the server's errors are fenced with. `Policy` is 96 bytes, above the 80 bytes the project's linter allows for a value parameter, so `Validate`, `String` and `NewRegistrar` take a `*Policy`, and a nil policy is an error. A nil or zero-value fence panics (see "Fencing handler errors").
2. `AddTool` (once per tool) runs ruori's checks (the name must be a valid tool name), derives the tool's schemas through the SDK on a private shadow server that uses the registrar's schema cache and keeps the tool, decides whether the tool is exposed, and keeps a copy of the tool, its class and an installer for it when it is exposed.
3. `Use` (any number of times, on the root registrar, before `Finish`) adds a call hook; see "Call hooks".
4. `Finish` checks every name in `Allow`, `Deny` and `Toolsets` against the full set that was offered, and every tool's class against the policy's class of the same name, and returns all problems in one error.
5. `Exposed`, `Hidden` and `IsExposed` report the decision, so the server can build its instructions and prompt list. `ClassOf` returns the class a tool was declared with, `Tools` lists every registered tool (hidden ones too) with its derived schemas, for a test, and `SchemaCache` returns the cache the schemas were derived with.
6. `Install(s)` seals `s`, makes it fence its errors, runs the hooks, and adds every exposed tool to it. It can be called any number of times, concurrently, for different servers, and more than once for one server, where the latest `Install` of the same registrar handles each call and the stack of an earlier one passes it through.

```go
p := &policy.Policy{Classes: access.Classes()}
r, err := policy.NewRegistrar(p, data) // data is the server's *fence.Fence
// handle err
policy.AddTool(r, policy.Read, listTool, listHandler)
policy.AddTool(r.Toolset("ipam"), policy.Delete, deleteTool, deleteHandler)
if err := r.Finish(); err != nil {
	// fail startup: a typo in a deny list must not expose a tool
}
log.Printf("access policy: %s; exposed %v; hidden %v", p, r.Exposed(), r.Hidden())
instructions := buildInstructions(r.Exposed())
s := mcp.NewServer(impl, &mcp.ServerOptions{Instructions: instructions, SchemaCache: r.SchemaCache()})
r.Install(s)
```

`Install` panics, before it touches the server, unless `Finish` returned nil, and when its server is nil. That is a programmer error (an ignored `Finish` error or a wrong call order), so it fails closed and loudly, and it never installs part of the set, or seals a server, because of a missing or failed `Finish`. A failure midway is not expected either: each installer repeats a call that already succeeded on the shadow server with the same handler and a copy of the same tool, and `Install` does not catch a panic from the SDK.

### Why the shadow server

`mcp.AddTool` derives the input and output schema from the handler's types and panics when it cannot (go-sdk v1.9.1 `mcp/server.go:628-634`; the `panic` in `AddTool`). Every tool goes through it on the shadow server at `AddTool`, hidden or not. So a schema panic fires at the registration call site whatever the policy says, and an operator who widens access never meets a startup panic that a narrower policy hid. The shadow server is created on first use and keeps every tool. It is never connected except by `Tools`, which only lists, so no handler on it runs. It derives with the registrar's schema cache, so a consumer server built with `r.SchemaCache()` finds the schemas already derived, except a schema given as a map (see below). The shadow is given the checked copy of the tool, not the caller's tool, so `Tools` shows what was checked. The SDK copies the tool before it derives (go-sdk v1.9.1 `mcp/server.go:389`), but only one level deep, so the registrar's own copy is what keeps the caller's annotation pointers out.

A tool whose input type is `any` and whose input schema is nil would get a new `*jsonschema.Schema` from the SDK on every add (go-sdk v1.9.1 `mcp/server.go:392-394`), and a schema cache stores each provided pointer (`:599-603`), so the cache would grow by one entry per `Install`. `AddTool` gives such a tool the schema `{"type":"object"}` as a map, which the SDK remarshals and does not store (`:582-586`, `:599-603`). The listed schema is the same.

### The seal, and why no refuse-only mode

With `Install` gated on `Finish`, hidden tools are on no server at all, and the SDK answers a call to one with an unknown-tool error. A gate in front of a hidden handler could not fire, so there is none. The seal is a different check, for the tools the registrar did not install: `Install` adds receiving middleware that rewrites `tools/list` to the names `Exposed()` returns and answers `tools/call` for any other name with the SDK's own unknown-tool error (go-sdk v1.9.1 `mcp/server.go:1068-1072`) without calling the handler. A tool that went onto the server with `mcp.AddTool` or `Server.AddTool`, before or after `Install`, under a name the policy does not expose is neither listed nor callable (one added under an exposed name replaces the registered tool and passes, see Limits), so the startup log and the instructions built from `Exposed()` describe what the server serves. There is no opt-out and no list of extra names: a tool the server offers goes through `AddTool`.

It is not a refuse-only mode. Hidden tools are still not installed, and the seal does not make them listed and refusing; that mode could be added later as a `Policy` field.

The middleware is added after `Finish` has been checked and before any tool, so an `Install` that panics leaves the server untouched. The set of names is frozen when `Finish` succeeds and read without the lock. Installing twice on one server stacks the middleware twice, and the outer copy marks the call so the inner copy passes it through (see "Call hooks").

## Fencing handler errors

go-sdk sends the text of whatever error a handler returns, and an upstream error carries upstream text. `NewRegistrar` takes the `*fence.Fence` the server uses for its data, and `Install` adds that fence's middleware (`(*Fence).Middleware`, see `docs/design/fence.md`) to every server it installs on. The fence is a required argument, so every registrar installs one: a server that returns only local data passes a fence of its own name (`fence.MustNew`), and its errors reach the client fenced like any other. `NewRegistrar` calls `f.Middleware()` once, before it reads the policy, so a nil or zero-value fence panics there, as a programmer error, and the middleware is built once and shared by every server.

`Install` adds one middleware that is the seal, then the fence middleware, then the hooks, so the seal is the outer one: a call to a hidden name is answered by the seal and does not reach the fence. The order cannot be seen by a client, because the seal's refusal is a bare protocol error and the fence leaves a bare protocol error as it is. Installing twice no longer stacks two fences: the stack of the latest `Install` of that registrar handles the call and the stack of an earlier one passes it through (see "Call hooks"). The fence's own idempotence (`(*Fence).Middleware` applied twice, see `docs/design/fence.md`) stays true and still matters for a server that adds the fence middleware itself.

What a client sees, for every request method on a server `Install` saw, including a resource added to it some other way:

- an error a handler returns, and an error go-sdk writes for a tool call (a bad argument, for one), is fenced text;
- an error built with `fence.Refuse`, and a marshal error from the fence itself, is that error's own text, unfenced, because it names no upstream data; an error built with `fence.RefuseWith` is its reason, unfenced, followed by its detail, which is fenced;
- a bare `*jsonrpc.Error` passes unchanged, which is how go-sdk's own protocol errors (an unknown tool, a resource that does not exist) and the seal's refusal reach the client. A `*jsonrpc.Error` inside a wrapper is not trusted: go-sdk's client wraps an upstream server's protocol error that way, so its text is fenced. A handler must not return a bare `*jsonrpc.Error` built from upstream text.

The error a typed tool handler returns is also passed through `fence.Inspectable` inside `AddTool`, before go-sdk reads it. go-sdk's typed wrapper reads the error's text in `SetError` (go-sdk v1.9.1 `mcp/server.go:455`, `mcp/protocol.go:409-412`), before any receiving middleware runs and with no recover, so an error that holds a nil pointer (an `errors.Join` with a typed nil `*jsonrpc.Error`, whose `Error` method dereferences its receiver, `internal/jsonrpc2/wire.go:85-87`) would end the process before the fence could see it. A middleware or a hook is too late for the same reason, so the wrap belongs in `AddTool`. `Inspectable` returns an error without a nil pointer unchanged, so it leaves any other error as it is. `AddTool` also inspects an error the handler recorded on an error result it returns, and marks both kinds as a `HandlerError` (see "Call hooks"). The fence middleware applies the same function to the error it records, so middleware added after `Install` can call `Error`, `errors.Is` and `errors.As` on a recorded error without reaching a nil pointer.

Successful resource contents and prompt messages are the handler's to fence, like a tool result. A handler classifies its errors: an error reply from the upstream API goes to the client as fenced text, and anything else (a transport failure, whose text can hold a URL with a key) is logged and answered with `fence.Refuse` and a message the handler wrote. Which errors are safe to return, and why, is in `docs/design/fence.md`.

## Call hooks

A call hook is `func(ctx, req, info CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error)`, the shape of a gRPC unary interceptor. `info` holds the tool's name and the class it was registered with. A hook can log or time a call, refuse it before the tool runs (a credential that has expired, for one), or add to the result. `Use` adds one on the root registrar before `Finish`; it panics on a nil hook, on a scoped registrar and after `Finish`, like `AddTool`.

Why a per-call interceptor. The registrar holds typed handlers (`mcp.ToolHandlerFor`), and the SDK builds the raw `mcp.ToolHandler` inside `mcp.AddTool` (go-sdk v1.9.1 `mcp/server.go:388`, `:418`), so a factory of the form `func(CallInfo, mcp.ToolHandler) mcp.ToolHandler` has no raw handler to wrap at registration time. A factory that runs once per exposed tool per `Install` would run hook code inside `AddReceivingMiddleware` under the server's mutex and once per tool for every per-request server; one that runs per call hides its setup cost. The interceptor has neither problem.

Position. The hook layer sits inside the seal and inside the fence, in the same middleware as both, and handles only `tools/call` for an exposed name. Inside the seal, so a hidden name never reaches a hook. Inside the fence, so what a hook returns is fenced by the rules a handler's output is: a `fence.Refuse` error is the server's text, a `fence.RefuseWith` error is its reason followed by its fenced detail, any other error and any error result that does not record a refusal is fenced. Outside the SDK's per-tool code, so a hook sees argument validation failures, output marshal and output schema failures and the final result after the SDK filled `structuredContent` and its JSON text copy. It also covers a tool added to the server directly under an exposed name, which the seal lets through; the hooks run for it with the registered class.

Rejected positions: running the hooks in a wrapper around the typed handler in `AddTool` (it would not see argument validation failures, which the SDK rejects before the handler: go-sdk v1.9.1 `mcp/server.go:428-429` returns an error result before the handler runs; the wrapper `AddTool` does add inspects and marks the handler's failures and runs no hook); outside the seal (hooks would see hidden names and errors only after fencing, so a hook's own error text would reach the client unfenced); between the seal and the fence (a hook's error would not be fenced).

The guarded `next`. Every `next` handed to a hook, not only the innermost, checks the request first: a nil request or a name outside the exposed set gets the SDK's unknown-tool error, and a name other than `info.Name` gets an error. So a hook cannot reach a hidden tool, and cannot make a later hook or the tool see a call under another tool's `info`. A hook that calls `next` with a context that drops values is documented, not prevented.

What `next` returns for a tool registered with `AddTool`, checked against go-sdk v1.9.1:

- an error result whose `GetError` holds a `*HandlerError` is the handler's: an error it returned (a `fence.Refuse` error included, with a `*fence.RefusalError` inside) or an error result it built. The fence middleware has not handled it yet, and `Unwrap` gives `fence.Inspectable` of the handler's error;
- an error result without one is an argument the SDK refused, and the handler did not run, when nothing between the hook and the tool answered the call. A later hook, or middleware added to the server before `Install`, can also return one of its own, and so can the stack of an earlier `Install` after a dropped context (see "Once per call");
- a non-nil error is never a refused argument. It is a bare non-nil `*jsonrpc.Error` from the handler or the SDK, a failure the SDK returns as an error after the handler ran (such as an output that does not match the tool's output schema), or an error of a later hook or of such middleware;
- a result is never nil when the error is nil: go-sdk replaces a raw handler's nil result with an empty one (go-sdk v1.9.1 `mcp/server.go:1076-1078`), and so does the `next` of a hook for a later hook that returned neither. A result of another type is an error.

`AddTool` does not mark a tool added to the server directly. From one added with `mcp.AddTool`, a handler's error and a refused argument both arrive as an error result without a `HandlerError`. A handler added with `Server.AddTool` checks its own arguments, and its error arrives as the error, together with any result it returned (go-sdk v1.9.1 `mcp/server.go:1074-1088`).

### Handler failures and refused arguments

A server may answer a handler's failures with its own words and leave a refused argument readable, so that the client can correct its call. For a tool registered with `AddTool` a hook decides it like this:

| `next` returned | Meaning |
|---|---|
| error result, `HandlerError` in the recorded error | The handler failed: it returned an error, or built the error result. `errors.Unwrap` of the `HandlerError` is nil when the result recorded no error. |
| error result, no `HandlerError` | When no other hook or middleware sits between this hook and the tool: an argument the SDK refused, and the handler did not run. Otherwise it can also be that hook's or middleware's own answer. |
| non-nil error | Never a refused argument. |

So a hook that answers failures checks the error, then the mark, and is added last, so it is the one closest to the tool and does not overwrite another hook's refusal. `ExampleHandlerError` is such a hook. For a tool added straight to the server nothing can be concluded, and the error of a raw handler added with `Server.AddTool` is whatever it returned, its argument errors included.

- The mark is in the result, not in the call's context: a context value is lost when a hook passes `next` a context without its values, and a hook that calls `next` twice could not tell the calls apart.
- A bare `*jsonrpc.Error` the handler returns is not marked: go-sdk sends an error as a protocol error only when it has exactly that type (go-sdk v1.9.1 `mcp/server.go:450`), so a mark would turn it into an error result.
- There is no sentinel for the SDK's argument errors: the SDK records them inside its own wrapper, so ruori could only recognize one by its text, which a handler can imitate.
- There is no helper that takes `next`'s two values: a bare `*jsonrpc.Error` has the same type whether the handler, the SDK or `next`'s own request check made it, so a helper could not classify the error.

What a client sees of a hook's return follows the fence rules. A text item a hook adds to a successful result is left as written. A nil result with a nil error becomes an empty result, and a result with nil `Content` and no error gets an empty list, so no `"content": null` is sent; a result that asks for input keeps nil `Content` (see Multi round-trip).

Copying results. `next` can return the handler's own value, so a hook copies before it changes it, as the fence does. A shallow copy keeps the error the result recorded with `SetError`, and the fence decides an error result's text from that error: a copy of a refused result keeps only the refusal's own texts, so a text item a hook appends to an error result that records a `fence.Refuse` or `fence.RefuseWith` error is replaced by them (the SDK records the error of a typed handler this way). To replace an error result's text, a hook builds a new result or returns an error. A hook that clears `IsError` on a handler's error result sends that result's text unfenced.

Multi round-trip. A result with `InputRequests` or `RequestState` set asks the client for input (go-sdk v1.9.1 `mcp/mrtr.go:43-45`) and a hook leaves it unchanged. When the client supports multi round-trip, the call that asks and the retry that answers are two calls to the hooks; otherwise the SDK answers inside the hooks, because its multi round-trip middleware is added in `mcp.NewServer` (go-sdk v1.9.1 `mcp/server.go:293`), inside every middleware `Install` adds. A hook cannot return such a result and expect the SDK to handle it.

Once per call. On an installed server every `tools/call` for an exposed name runs each hook exactly once, in the order `Use` added them (the first outermost), whatever the order of `Use` and `AddTool` calls and however many times `Install` ran on the server. The layer is keyed by name at call time, so a tool registered before or after a `Use` is covered alike. `Install` adds the seal, fence and hooks as one middleware that marks the call's context with a key per registry and passes a call straight to `next` when the key is already there. On a server installed twice the outer stack runs and the inner one is skipped, so a hook sees the same outcome as on a server installed once. The known limit: a hook that passes `next` a context without its values (`context.Background()`) loses the mark, and on a server installed twice the inner stack then runs again, with the hooks a second time. Seal and fence are idempotent, the hooks are not. The outer hooks then see what the inner stack made of the call. The text of its error result has been through the fence already, and every error that is not a bare non-nil `*jsonrpc.Error` has become such a result: a failure the SDK found after the handler ran, a later hook's error and the error of a handler added with `Server.AddTool` included. A result made from an error holds a `HandlerError` only if that error did, and a `HandlerError` on an inner error result is still there, unless a hook answered the call in the inner run.

Panic recovery. A hook can recover a handler's panic, because the handler runs on the hook's goroutine; `ExampleRegistrar_Use` shows a recovering hook and a test pins it. There is no ready-made recovering hook: it would have to decide what to log of a panic value that can carry upstream data and whether to log a stack, which belongs to the server until the planned `redact` package exists. What the client sees is what the hook returns; with `fence.Refuse("internal error")`, an error result with exactly that text. Without a recovering hook nothing on the path recovers.

Rejected shapes, in one line each: a `NewRegistrar` option (the registrar collects before `Finish` and freezes, and `Use` follows that sequence); separate seal, fence and hook middleware with a mark in the hook layer only (the outer hook layer would see the inner fence's output, so the contract would depend on the `Install` count); remembering installed servers in the registry (needs a set, cleanup and a lock on the `Install` path where the context mark needs no state); a hook layer that is always added (it would route every existing server's calls through the adapter for nothing).

## Classes: open and sealed

```go
type Base uint8 // Read, Write, Delete
type Class interface { Name() string; Base() Base; isClass() }
func Custom(name string, base Base, needs ...Hint) Class
```

`Read`, `Write` and `Delete` are `Base` constants that implement `Class`, so the common call is `policy.AddTool(r, policy.Read, t, h)`. A server defines more classes on those three bases with `Custom`, for example `operate := policy.Custom("operate", policy.Write)`. A class carries a name, a base and the hints it requires. The base fixes the annotation predicate, and the required hints narrow it. A policy enables a class by identity: `operate` is enabled only when `operate` is in `Policy.Classes`.

Why open instead of a closed enum:

- Domain-specific scopes stay out of ruori (`docs/plan.md`, "Not shared"). A closed enum would make ruori own every server's extra scope names and need a release for each.
- The interface is sealed (`isClass` is unexported), so ordinary implementations stay out, and `Check` and `Policy.Validate` reject a type that embeds `Class` to get around that, and `ParseClass` skips it, so only `Base` and `Custom` classes are ever used; there is no global registry: `ParseClass(s, custom...)` takes the server's own vocabulary as arguments.
- Changing a `uint8` enum into an interface later would break every variable of type `policy.Class`, even though call sites that use the constants would survive.

`Custom` panics on a name outside `[a-z][a-z0-9_-]*`, on a built-in name (`read`, `write`, `delete`), on an invalid base or hint, and on required hints no annotations can meet: both values of one hint, `Destructive` on `Read`, or `NonDestructive` on `Delete`. Two `Custom` values with the same name, base and set of required hints are equal, whatever the order of the hints. The set is compared as written: `Custom("x", Delete)` and `Custom("x", Delete, Destructive)` accept the same annotations and are different classes. `Policy.Validate` rejects two classes with the same name and different definitions. `Access` levels are defined over the three bases only, so adding a custom class never changes what an existing level enables.

## Annotation predicates

`Check(c, a)` reports whether the annotations fit the class: its base's predicate, then the hints it requires. A class is declared, not inferred, so a preset can fit more than one class.

| Base | Required |
|---|---|
| `Read` | `ReadOnlyHint` true; `DestructiveHint` nil or false |
| `Write` | `ReadOnlyHint` false; `DestructiveHint` any |
| `Delete` | `ReadOnlyHint` false; `DestructiveHint` set and true |

A class made by `Custom` can require more, one value for each hint the base leaves open:

| Hint | Required |
|---|---|
| `NonDestructive` | `DestructiveHint` set and false |
| `Destructive` | `DestructiveHint` set and true |
| `Idempotent` | `IdempotentHint` true |
| `NonIdempotent` | `IdempotentHint` false |
| `OpenWorld` | `OpenWorldHint` set and true |
| `ClosedWorld` | `OpenWorldHint` set and false |

An unset pointer hint meets neither value, although the MCP specification gives it a default: the requirement is that the tool states the hint, as the `Delete` predicate already asks of `DestructiveHint`. `IdempotentHint` is a plain bool, so unset and false are the same. `ReadOnlyHint` is fixed by the base and `Title` is not a hint.

The requirements are flags and not a predicate function: a class is compared with `==` and is a map key, which is how a policy enables it, and a func field would make both panic. Flags cover each of these hints with either value.

A nil class, a class that is neither a `Base` nor made by `Custom`, an invalid base and nil annotations are errors. `AddTool` panics on the error.

## Presets

`AnnotateRead`, `AnnotateCreate`, `AnnotateIdempotentCreate`, `AnnotateUpdate`, `AnnotateNonIdempotentUpdate` and `AnnotateDelete` take the title and return a fresh `*mcp.ToolAnnotations` on every call, with `OpenWorldHint` true: every sibling server talks to an external system, and the doc tells a local tool to set it to `new(false)`.

| Preset | ReadOnlyHint | DestructiveHint | IdempotentHint |
|---|---|---|---|
| `AnnotateRead` | true | nil | false |
| `AnnotateCreate` | false | false | false |
| `AnnotateIdempotentCreate` | false | false | true |
| `AnnotateUpdate` | false | true | true |
| `AnnotateNonIdempotentUpdate` | false | true | false |
| `AnnotateDelete` | false | true | true |

The MCP hint text (go-sdk v1.9.1 `mcp/protocol.go:2066-2079`) says `DestructiveHint` false means the tool performs only additive updates, and `IdempotentHint` true means calling the tool repeatedly with the same arguments has no additional effect. So an appending update (a comment, a list entry) is additive and not idempotent, which is `AnnotateCreate`. `AnnotateIdempotentCreate` is for a write that adds without removing or replacing anything and whose repeat with the same arguments leaves things as they were, such as a downloaded file written to a directory the operator configured; a tool that may replace a file with different content needs `AnnotateUpdate`. `AnnotateNonIdempotentUpdate` is for a state change whose repeat has a further effect or fails, such as a workflow transition, an increment or a move. `OpenWorldHint` describes what the tool talks to, not where it writes, so every preset keeps it true.

`AnnotateUpdate` and `AnnotateNonIdempotentUpdate` also pass the `Delete` predicate, because the predicate looks at the hints only. The class the caller declares is what the policy uses. The base predicates read only `ReadOnlyHint` and `DestructiveHint`, so both new presets pass `Write` and a `Custom` class on the `Write` base that requires no hints; a class can require more.

Two `mcptest` rules interact with the new presets. A tool with `AnnotateNonIdempotentUpdate` is destructive, so the default `destructive-warning` rule (`mcptest/lint.go:282-298`) requires a warning word in its description. A tool with `AnnotateIdempotentCreate` is not destructive, so `destructive-name` (`mcptest/lint.go:268-280`) fires if its name starts with a destructive prefix.

## Access levels

`Access` is `read`, `write` or `full`. `Classes()` returns a new slice: `read` gives `[Read]`, `write` gives `[Read, Write]`, `full` gives `[Read, Write, Delete]`. "Delete requires write" is a rule about a server's environment grammar and is left to the server.

`ResolveAccess(level, readOnly, def)` maps a server's new access setting and its legacy read-only flag onto one level. The result is `level` when it is set (the zero value means unset), else `AccessRead` when `*readOnly` is true, else `def`. A non-nil `readOnly` must agree with the result: `*readOnly == (result == AccessRead)`, otherwise the settings conflict and the result is an error. An invalid `level` or `def` is an error, checked whether or not it ends up as the result, so a programmer error does not depend on the environment.

## Policy and the exposure decision

```go
type Policy struct { Classes []Class; Toolsets, Allow, Deny []string }
```

`Validate` (a pointer method) returns every problem it finds, joined: a nil policy, no classes, a nil, invalid or foreign class, an empty entry in a list, a name in both `Allow` and `Deny`, and one class name used with two definitions (base or required hints). A policy that exposes no tools is valid.

A tool on the root registrar is a core tool and is never hidden by toolset selection. `r.Toolset("ipam")` returns a registrar scoped to that toolset that shares state with the root. An empty `Policy.Toolsets` means all. The decision for a tool, in order: its class is in `Classes`, then its toolset is selected (or it is core), then `Allow` is empty or holds its name, then `Deny` does not hold its name. Matching is exact and case sensitive. `Allow` and `Deny` apply to core tools too.

The decision uses only the tool's own name, class and toolset and the policy, so it does not depend on registration order or on which other tools exist.

## Errors versus panics

Panics, all programmer errors that fail at the registration call site:

- a nil or zero-value `Registrar`, for every method including `ClassOf`, `Tools` and `SchemaCache`;
- a nil or zero-value `*fence.Fence` given to `NewRegistrar`;
- a nil tool, a nil handler, or a tool name that is not a valid MCP tool name (1 to 128 bytes of ASCII letters, digits, `_`, `-` and `.`, the rule in go-sdk v1.9.1 `mcp/tool.go:261-292`, kept in `internal/toolname` and shared with `mcptest`'s name rules). The SDK only logs an invalid name (go-sdk v1.9.1 `mcp/server.go:339-341`), and names reach `Exposed()`, `Hidden()`, the startup log and server instructions, so `AddTool` refuses one that could carry text into them;
- a nil, invalid or foreign class (a type that embeds `Class`);
- `Custom` with an invalid or built-in name, an invalid base or hint, or required hints no annotations can meet;
- nil annotations, or annotations that do not fit the class;
- a duplicate tool name, hidden or exposed (the SDK would silently replace the first tool, and a hidden first copy must not change what a later one exposes);
- `AddTool`, `Toolset` or `Use` after `Finish`;
- `Use` with a nil hook, and `Use` on a scoped registrar;
- `Toolset` on a scoped registrar, and an invalid toolset name;
- `Install` with a nil server or before a successful `Finish`.

Errors, which an operator can cause and so are returned:

- from `NewRegistrar`, the `Policy.Validate` error;
- from `Finish`, every unknown tool name in `Allow` or `Deny` and every unknown toolset, joined with `errors.Join`. `errors.Is` matches `ErrUnknownTool` and `ErrUnknownToolset`;
- from `Finish`, in the same joined error, every tool whose class has the name of a policy class but another base or other required hints. Such a tool would be hidden without a word. It is not an `AddTool` panic, because that would depend on whether the policy lists the class, and registration does not depend on the policy (invariant 2);
- from `Tools`, a failure to list over the in-memory session (for example a canceled context), wrapped with `policy: list registered tools`.

## Concurrency

One `sync.RWMutex` guards the registry: the write lock for the whole of `AddTool` (including the SDK calls), `Toolset`, `Use` and `Finish`, the read lock for the queries. `Tools` takes the read lock only to read the shadow server and lists without it. `Install` takes the read lock only to check that `Finish` succeeded and to read the installer list, the hooks and the exposed set, which cannot change after `Finish`; it adds the middleware and the tools to the server without the lock, so code the server runs meanwhile, such as its logger, can call `Finish`, `Install` and the queries without deadlocking. Concurrent `Install` calls for per-request servers do not wait for each other. The hooks are shared by every server the registrar installs on and run concurrently for concurrent calls, so they must be safe for concurrent use. `AddTool` copies the tool (name, annotations and their pointer hints, `Meta`, `Icons`), so a caller who changes its tool afterwards changes nothing that was checked. Schemas are copied by reference: do not change a tool's schemas after `AddTool`. The `Meta` map is copied one level deep, so its values are shared.

## Invariants

1. Exposure depends only on the tool itself and the policy. It does not depend on registration order or on which other tools exist.
2. Registration does not depend on the policy. A tool set that registers at `read` registers at `full`.
3. Nothing reaches a server before the configuration is validated, and only exposed tools ever do.
4. What is installed is what was checked. Changing the caller's `*mcp.Tool` or the `Policy` slices after the call changes neither `Install` nor `Exposed`.
5. One registrar serves many servers, concurrently, each with the same exposed set.
6. New classes never change what an existing `Access` level enables.
7. On a server `Install` was called for, `tools/list` shows only the names `Exposed()` returns and `tools/call` for any other name gets the SDK's unknown-tool error, whatever put the tool on the server, and a call hook cannot pass a call on to such a name.
8. On a server `Install` was called for, every error the server returns, including an error a call hook returns, is fenced text unless it is a `fence.Refuse` or `fence.RefuseWith` error (whose detail is fenced), a fence marshal error or a bare `*jsonrpc.Error`.
9. `ClassOf`, `Tools` and `SchemaCache` answer the same under every policy, because registration does not depend on it. `Tools` returns the checked copy of each tool, in new values on every call.
10. On a server `Install` was called for, every `tools/call` for an exposed name runs each hook exactly once, in `Use` order, however many times `Install` ran on that server and whatever the order of `Use` and `AddTool` (unless a hook passes `next` a context without its values, see Limits), and the hook sees the same outcome as on a server installed once; no call for another name reaches a hook.
11. A typed handler registered with `AddTool` that returns an error holding a nil pointer does not crash the server. Hooks and middleware see, for a returned error and for one recorded on an error result, an error on which `Error`, `errors.Is` and `errors.As` call no method of a nil pointer.
12. An error result that comes from the handler of a tool registered with `AddTool` records a `HandlerError`, one the SDK makes for a refused argument does not, and the mark changes nothing a client sees (see Limits for the corner cases of a recorded error that holds a nil pointer).

## Mapping a server onto the policy

A server keeps its own environment variable names. The mappings below are the intended use, and they are NOT MEASURED against those servers' code.

solidserver-mcp: `SOLIDSERVER_ACCESS` goes through `ParseAccess` when it is non-empty, `SOLIDSERVER_READ_ONLY` through `strconv.ParseBool` into a `*bool`, and `ResolveAccess(level, ro, policy.AccessFull)` gives the access level. `SOLIDSERVER_TOOLSETS` becomes `Policy.Toolsets` and `SOLIDSERVER_DISABLED_TOOLS` becomes `Policy.Deny`. At startup the server builds one registrar with its fence, registers every toolset (`Register*Tools(r.Toolset("ipam"), ...)`) and the doctor tool on the root, calls `Finish`, builds its instructions from `Exposed()` and filters its prompts with `IsExposed`. Its server factory creates `mcp.NewServer(impl, &mcp.ServerOptions{Instructions: instr, SchemaCache: r.SchemaCache()})` and calls `r.Install(s)`, so the per-request factory keeps working.

A new server passes `AccessRead` as the default of `ResolveAccess`, so an unset environment exposes no write or delete tool. solidserver-mcp passes `AccessFull` to keep existing deployments working, so it logs `Policy.String()` and `Hidden()` at startup; the log is what makes a full default visible.

centreon-mcp-go: it defines `operate`, `apply` and `admin` with `policy.Custom` on the base that matches their annotations, and parses `MCP_SCOPES` with `policy.ParseClass(s, operate, apply, admin)`. The conflict between `MCP_READ_ONLY` and `MCP_SCOPES` is that server's own rule, because it depends on its environment grammar: read-only set together with any classes other than exactly `[Read]` is a conflict.

## Limits

- There is no per-call confirmation. A `Delete` tool the policy exposes runs whenever a client calls it, and confirmation rests on the client honoring `destructiveHint`. An opt-in per-class confirmation is planned for v0.3.0 (`docs/plan.md`).
- The fence covers the servers `Install` saw and the errors listed in "Fencing handler errors". Text a server puts inside a bare `*jsonrpc.Error` it builds itself is the server's voice and stays unfenced, and so is the text of successful resource contents and prompt messages, which the handler fences.
- The seal covers the servers `Install` saw. A server built by a factory that skips `Install` is not sealed; a server's tests catch that with `mcptest.ExpectNames(r.Exposed()...)`, which fails when the listed tools differ from the exposed set. The seal checks names only: a tool added directly under an exposed name replaces the registered tool and passes it, so "what is installed is what was checked" does not hold for such a server.
- The seal filters each page after the SDK has cut it (go-sdk v1.9.1 `mcp/server.go:1040-1046`). With a small `PageSize` a page can hold fewer tools than the page size, or none, together with a cursor, and the opaque cursor can carry the name of a tool the seal hid (it holds the last name of the page, go-sdk v1.9.1 `mcp/server.go:281`, `:2494-2508`, `:2559`). A client that follows cursors, as `mcptest.ListTools` does, sees the exposed set. The names of directly added tools belong to the server itself, so the cursor leaks nothing the server did not choose to offer.
- `Install` adds each tool to the server and the SDK resolves its schema again, unless the server was built with `ServerOptions{SchemaCache: r.SchemaCache()}`, which makes it find the schemas the registrar derived, except a schema given as a map, such as the `{"type":"object"}` schema of a tool whose input type is `any`, which each server resolves itself. A server built per request should pass it.
- A tool added to a server directly under an exposed name runs the hooks, with the class of the registered tool, the class the policy decided on.
- A typed tool added to a server with `mcp.AddTool` is not wrapped by `AddTool`: its failures are not marked, and a handler there that returns an error holding a nil pointer still crashes go-sdk unless it returns `fence.Inspectable(err)` itself. A raw handler added with `Server.AddTool` is not read by go-sdk, and the fence makes its client text safe.
- A hook that calls `next` with a context that drops values loses the mark that makes the stack of an earlier `Install` of the same registrar pass the call through, so on a server installed twice the hooks run twice for that call. The outer hooks then see what the inner stack made of the call. The text of its error result has been through the fence already, and every error that is not a bare non-nil `*jsonrpc.Error` has become such a result: a failure the SDK found after the handler ran, a later hook's error and the error of a handler added with `Server.AddTool` included. A result made from an error holds a `HandlerError` only if that error did, and a `HandlerError` on an inner error result is still there, unless a hook answered the call in the inner run.
- An error result whose recorded error holds a nil pointer gets the replacement's text as its content before the hooks see it, where the fence middleware would set it afterwards. A client sees the same, except in two cases: a replacement text that is itself a fence block is sent once instead of fenced again, and a result that also asks for input and had no content is rejected by go-sdk as content together with input requests (go-sdk v1.9.1 `mcp/mrtr.go:57-69`).
- The go-sdk behaviors above, and what a call hook sees, are checked against go-sdk v1.9.1.
