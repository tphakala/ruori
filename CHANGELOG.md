# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.4.0] - 2026-12-30

### Added

- `doctor`: `Run` runs a server's preflight checks and returns a `Report` with one result per `Probe`: pass, warn, fail or skip, and a detail. Probes run at the same time, each within its own budget (`Timeout`, 10 seconds by default). A probe with `Needs` waits for those probes and is skipped unless they passed or warned. A probe that does not return in time, a panic, an unknown status and a cancelled context are failures. `Report.OK` reports whether no probe failed, `Report.String` prints the results with hidden characters escaped, and a report marshals to a JSON array. `DNS`, `TCP` and `TLS` make network probes. `TLS` verifies with the server's own `*tls.Config`, shows the day the certificate expires, and warns when the certificate was not verified.
- `redact`: `New` makes a `Redactor` that replaces secrets, in a closed list of escaped and encoded forms, and the user info of URLs, also when a character in the password has broken the URL and `url.Parse` quotes it in its error. `WithAddresses` adds IPv4, IPv6, MAC and email addresses, also percent-encoded as in the query of a URL. `Redact` cleans one text and fits `Fence.WithTransform`: a second pass changes nothing. `ReplaceAttr` goes into `slog.HandlerOptions` and redacts the message, the keys and the values, errors and structs included, before a handler of `log/slog` encodes them, so the format stays. The names of log groups do not reach it.
- `redact`: `Reason` describes an error in fixed text (`connection refused`, `host name not found`, `TLS certificate signed by an unknown authority`) and copies nothing out of it. An error it does not know is `request failed`.
- `fence`: `Fence.WithTransform` returns a copy of a fence that passes every string of a body through a function, object names included, for example to redact secrets. It covers results, error text and the detail of `RefuseWith`, and what the escapes of JSON inside a string hide, one level deep. `Fit`, `FitString` and `FitCount` count its result. The escaping runs after it, so what the function returns cannot break the fence. In an error result the middleware also applies it to a block that is a fence already.
- `fence`: `Fence.Transform` returns a text as a body of the fence holds it. A server that cuts a text itself, or goes on after the cut of `FitString`, calls it before the cut, so that no part of a secret is left.
- `mcptest`: `ConnectClient` is `Connect` with a client and session options of the test's own, for a test that needs an elicitation handler, roots, client middleware or a protocol version.

### Changed

- `fence`: `Fit` and `FitString` are methods of `Fence`: write `f.Fit(budget, items, build)` for `fence.Fit(f, budget, items, build)`, and the same for `FitString`. The functions are gone.
- `fence`: a `Fence` value cannot be compared with `==` any more, because it can hold a function. Compare the pointers.
- `fence`, `policy`: the fence, and the question of `Policy.Confirm`, also write these as `\u` escapes: letters that draw as nothing (such as U+3164 and U+115F), the other runes with the Unicode property Other_Default_Ignorable_Code_Point, the Mongolian variation selectors and the blank braille pattern U+2800. The JSON decodes to the same text. A block with one of them raw in its body no longer counts as a fence, so the middleware fences it again in an error result, and leaves the `structuredContent` next to it in a successful one.
- `fence`: a source name has at most 64 characters. `New` returns `ErrInvalidSource` for a longer one, and the middleware does not take a text with a longer name in its tag for a fence.
- `mcptest`: `Lint` and `AssertTools` have a new rule, `open-input` (`RuleOpenInput`): an input schema has to say, with `additionalProperties` or `unevaluatedProperties`, what happens to a property it does not list, at the root and in every object below it that lists properties. When the schema says nothing, go-sdk passes the call on, and the argument is lost without an error when it is decoded into a struct. With `false`, go-sdk refuses the call for a tool added with `mcp.AddTool` or `policy.AddTool`; `true` says that the tool reads other names. "Open input objects" in docs/design/mcptest.md says which keyword and value fit a schema with branches. Schemas derived from a struct or a map pass. The one for an input of type `any` does not, so give such a tool its own `InputSchema`.
- `go.mod` requires newer `golang.org/x` modules, all indirect: `sys` v0.51.0, `oauth2` v0.38.0, `sync` v0.25.0 and `time` v0.16.0. `sys` before v0.44.0 has GO-2026-5024, an integer overflow on Windows in a function ruori does not call.
- `go.mod` requires `github.com/google/jsonschema-go` v0.4.4 directly. go-sdk requires the module too, so a server builds no new package. With v0.4.4, go-sdk fills in a default that the `$ref` of a property points to, for the tools without a question too.

### Fixed

- `policy`: the question of `Policy.Confirm` shows every default go-sdk fills in. In a server that uses jsonschema-go v0.4.4, v0.3.0 left out a default that the `$ref` of a property points to. The user could then agree to a call without seeing everything the tool got.

## [0.3.0] - 2026-12-22

### Added

- `serve`: runners for a server on stdio (`Stdio`), streamable HTTP (`HTTP`), a unix socket (`Unix`) and an existing `net.Listener` (`Listener`). When the context is cancelled a runner answers the calls in progress, for up to `DrainTimeout` (8 seconds by default), and returns nil. HTTP serves `/mcp`, `/health` and `/ready`, refuses cross-origin POSTs, takes an optional bearer token, and refuses an address other than loopback without one unless `AllowNoToken` is set. A unix socket has mode 0600, replaces only a socket nobody listens on, and is removed on return only if it is still the same file.
- `envconfig`: `Load` reads a server's settings from environment variables and returns every problem at once. `Env` has readers for strings, bools, flags that can be unset (`OptionalBool`), integers in a range, durations with a floor, a fixed set of values (`OneOf`), strict comma lists, and any other type through a parser (`Parse`, `ParseList`). `Secret` reads a variable or the file its `_FILE` twin names, and `Token` does the same for a credential sent in an HTTP header; setting both variables is an error, and so is a blank secret or one that starts with a byte order mark. `First`, `IsSet`, `Require` and `Reject` cover older names, required variables and a server's own checks. No error holds a value, a path or the content of a file.
- `fence`: `Fence.FitCount` fits any value a server can cut by a count to a byte budget: it returns the fenced text of `build(k)` for the largest `k` that fits, and that `k`. It takes a minimum count and returns `ErrOverBudget` when that does not fit. The examples cover a minimum, several lists under one budget, and a string cut by runes without a marker. `Fit` and `FitString` use the same search and are unchanged.
- `policy`: `Policy.Confirm` lists classes whose tools run only after the user of the client has agreed to the call. The question is an MCP elicitation that shows the tool and its arguments, and each yes runs the call once. A built-in class covers the custom classes on it. A call the user declines, and any call from a client that cannot show the question, is an error result that matches `ErrNotConfirmed`. An empty `Confirm`, the default, asks about nothing.
- `policy`: `HandlerError` marks the error results that come from a tool's handler, so a `CallHook` can tell them from an argument the SDK refused: `errors.AsType[*policy.HandlerError](res.GetError())`. `AddTool` records it for an error the handler returns, a bare non-nil `*jsonrpc.Error` excepted, and for an error result it builds, with or without `SetError`. Apart from corner cases of a recorded error that holds a nil pointer, what a client sees does not change.
- `policy`: `Custom` takes annotation hints the class requires, for example `policy.Custom("local_file", policy.Write, policy.NonDestructive)`. `Check` and `AddTool` apply them after the base's predicate, for hidden tools too. The hints are `NonDestructive`, `Destructive`, `Idempotent`, `NonIdempotent`, `OpenWorld` and `ClosedWorld`; an unset `DestructiveHint` or `OpenWorldHint` meets neither value.

### Changed

- `policy`: a call hook, and any receiving middleware on the server, get the error of a handler registered with `AddTool` inside a `*HandlerError`, so compare it with `errors.Is` and `errors.As`, not with `==` or a type assertion. A bare non-nil `*jsonrpc.Error` the handler returns is not wrapped. An error result the handler built without `SetError` records one too, so its `GetError` is no longer nil. An error the handler recorded with `SetError` on an error result now goes through `fence.Inspectable` before hooks and middleware see it.
- `policy`: `Registrar.Finish` returns an error for a tool whose class has the name of a policy class, in `Classes` or `Confirm`, but another base or other required hints. The tool was hidden without an error before.
- `policy`: `AddTool` panics for a tool whose input schema cannot be marshaled to JSON. Such a tool was registered before, and only `tools/list` failed.
- `policy`: `Policy.String` ends with `confirm=` and the classes in `Confirm`, or `none`.
- `policy`: `Policy.Validate` also rejects one class name with different required hints, and its message names both definitions.
- `fence`: `JSON`, and what marshals through it (`Result`, `ErrorResult`, `Fit`, `FitString`, `FitCount` and the detail of `RefuseWith`), reads an error value that holds a nil pointer as `Inspectable` does. With a typed nil `*jsonrpc.Error` as `nilErr`, `errors.Join(nilErr, errors.New("other"))` is encoded as `other` (was a `*MarshalError`), and a wrapper above a nil pointer is no longer read, so `fmt.Errorf("lookup: %w", nilErr)` is a `*MarshalError` (was `lookup: <nil>`). A nil pointer itself is still `null`.

### Fixed

- `policy`: the `next` of a call hook returns an empty result when a later hook returns neither a result nor an error, as the `CallHook` doc says. It returned a nil result with a nil error.

## [0.2.0] - 2026-12-20

### Added

- `mcptest`: `AssertGolden` compares a tool list (from `ListTools` or `policy.Registrar.Tools`) with a golden JSON file: tools sorted by name with name, title, description, annotations (unset hints as `null`) and input and output schemas. `MCPTEST_UPDATE_GOLDEN=1` or `GoldenUpdate(true)` rewrites the file; `GoldenOmitDescription` leaves tool descriptions out. A mismatch reports the differing lines and how to update.
- `policy`: `Registrar.Use` adds a `CallHook` that runs around every call to an exposed tool, with the tool's name and class in `CallInfo`. `Install` runs it inside the seal and the fence, so hidden tools never reach a hook and an error a hook returns is fenced unless it is a refusal. Hooks run once per call, in the order added, unless a hook passes `next` a context without its values (see the `CallHook` doc).
- `policy`: annotation presets `AnnotateIdempotentCreate` (additive and idempotent, for example a file written to a configured directory) and `AnnotateNonIdempotentUpdate` (destructive and not idempotent, for example a workflow transition).
- `fence`: `RefuseWith`, an error the middleware renders as the server's reason followed by the upstream detail, fenced (two text items on tools/call, one message on other methods). A detail that cannot be marshaled leaves the reason alone.
- `fence`: `Fit` and `FitString` (with `CutMarker` and `ErrOverBudget`) fit a list or a long string to a byte budget measured on the whole fenced text. They use binary search and never return a truncation marker.
- `mcptest`: `SchemaProperties` yields every property location the description rules visit, with its JSON Pointer, so a `Check` rule can walk a schema the way `Lint` does.
- `fence`: `Inspectable` returns an error that holds no nil pointer unchanged. For one that does, it returns an error that is safe to read and inspect: a bare nil pointer becomes a `*MarshalError` with no cause, and otherwise the text comes only from the parts without a nil pointer and `errors.Is` and `errors.As` skip the nil pointers. A typed tool handler added with `mcp.AddTool` outside `policy.AddTool` returns it to keep go-sdk from reading a nil pointer.

### Changed

- ruori requires go-sdk v1.9.1 (was v1.8.0).
- `policy`: `Install` on a server it already installed on no longer seals and fences each call a second time: the stack of the earlier `Install` of the same registrar passes the call through.
- `mcptest`: the input-schema and output-schema description rules also walk `allOf`, `anyOf`, `oneOf`, `then`, `else`, `dependentSchemas` and `dependencies`, and at `DescriptionsAll` also `additionalItems`, `contains`, `unevaluatedItems`, `patternProperties`, `unevaluatedProperties`, `contentSchema`, `$defs` and `definitions`. `not`, `if` and `propertyNames` are skipped, and `$ref` is not followed, so each definition is checked once where it is defined. A property counts as described when a schema applied in place to the same value describes a property of that name, so a `then` or `allOf` branch that only constrains a described property needs no description of its own.
- `mcptest`: `DescriptionsTopLevel` also checks properties in root `allOf`, `anyOf`, `oneOf`, `then`, `else`, `dependentSchemas` and `dependencies` subschemas, so an output schema whose root is a union is checked at the default depth.
- `mcptest`: schema findings name the property by JSON Pointer (`/properties/filter/items/properties/name`) instead of a dotted path (`filter.items.name`).
- `mcptest`: a property whose schema is `false` (a forbidden property) no longer needs a description.
- `fence`: for a handler error that holds a nil pointer, the middleware records and matches the `Inspectable` replacement instead of the handler's own error, and `errors.Unwrap` does not reach the original. Its client text is built only from parts without a nil pointer, so a wrapper above one is no longer read: `fmt.Errorf("lookup: %w", nilErr)` is `fence: cannot marshal *fmt.wrapError` (was the fenced `lookup: <nil>`); a typed nil `*RefusalError` or `*MarshalError` joined with an error no longer adds `<nil>` (`errors.Join((*fence.RefusalError)(nil), errors.New("other"))` is the fenced `other`, was the fenced `<nil>` and `other` on two lines); a wrapper with a safe `Error` method above nothing but nil pointers is `fence: cannot marshal <its type>`, and above readable parts the client sees only those parts (a wrapper above a typed nil `*jsonrpc.Error` and a real one reads as the real one); and on a resource read `errors.Join(nilErr, errors.New("other"))` is the fenced `other` (was `fence: cannot marshal *errors.joinError`). Errors with no nil pointer are recorded unchanged.
- `fence`: an error result that records an error holding a nil pointer gets the client text of its `Inspectable` replacement even when the result has content of its own, as a recorded refusal replaces the content. The handler's content is dropped whole, non-text blocks such as images included (an error result with no such error keeps its non-text blocks). For a typed handler that content was the error's own text, which read the wrappers above the nil pointer.
- `fence`: `errors.Is(err, fence.ErrMarshal)` on the error the middleware records or a failed request matches is now true for an error that holds a nil pointer and has no readable part (`fmt.Errorf("lookup: %w", nilErr)`), and false for one with a readable part (`errors.Join(nilErr, errors.New("other"))`).
- `policy`: a call hook sees the `Inspectable` replacement of the error a typed handler registered with `AddTool` returns when it holds a nil pointer, which is a nil `*jsonrpc.Error` as an error result recording a `*fence.MarshalError` (was a nil result and the typed nil). An error a handler records on a result it returns is not changed for hooks.
- `fence`: the error `Middleware` returns for a failed request that is not a tools/call no longer has an `Unwrap` method, so `errors.Unwrap` returns nil for it. `errors.Is` and `errors.As` still match what the handler's error matches, skipping nil pointers in its chain, and now keep the rest of a chain that holds a typed nil `*jsonrpc.Error`.

### Fixed

- `policy`: a call result that asks the client for input with only `RequestState` set keeps nil Content through the call hooks, as go-sdk leaves it; the hooks no longer add an empty content list to it.
- `fence`: `(*RefusalError).Error` and `(*MarshalError).Error` return `<nil>` for a nil receiver, so reading the text of an `errors.Join` that holds a typed nil one no longer panics (go-sdk reads a typed tool handler's error text before the middleware runs).
- `fence`: the middleware skips nil pointers in an error chain, so a typed nil `*RefusalError` or `*MarshalError` no longer hides a real one after it, and a typed nil wrapper in the chain no longer makes the middleware panic.
- `fence`: a failed request that is not a tools/call keeps the wire code of a `*jsonrpc.Error` that follows a typed nil one in its chain, and no longer makes go-sdk panic when a typed nil one follows a real one.
- `fence`: the middleware no longer calls `Error` on a handler error that is a nil pointer. It becomes a `*MarshalError` for its type, with no cause.
- `policy`: a typed tool handler registered with `AddTool` that returns an error holding a nil pointer, such as `errors.Join` with a typed nil `*jsonrpc.Error`, no longer crashes the server: go-sdk read the error text before any middleware ran. Call hooks and middleware see an error that is safe to inspect.
- `fence`: `errors.Is` and `errors.As` on the error the middleware records on a tools/call result no longer reach a nil pointer, so middleware added after the fence no longer panics.
- `fence`: `errors.As` on the error the middleware records, and on one `Inspectable` returns, no longer returns an interface target that an `As` method in the chain set to a typed nil pointer, which the caller would call a method on.

## [0.1.1] - 2026-12-18

### Fixed

- The module zip no longer contains a `go.work` file. The v0.1.0 zip carried one naming `./rules`, a directory the zip leaves out, so a go command run inside the extracted module failed.

## [0.1.0] - 2026-12-18

### Added

- Repository scaffold: lint configuration, CI, Taskfile.
- `fence`: one untrusted-data fence for tool and resource output. A compact `json.Marshal` body that the fence then escapes further (DEL, Unicode line breaks, format characters, variation selectors and angle-bracket lookalikes as `\uXXXX`), so data cannot forge the closing tag or break the line; a body size bound (`DefaultMaxBytes`, changed with `WithMaxBytes`) that replaces a longer body with a truncation marker and keeps the closing tag last; a one-line note per server; result helpers that emit no `structuredContent`; errors that never carry the data's text, including for an `Error` method that panics (`MarshalError`); `Refuse` and `RefusalError` for the server's own refusals; `Middleware`, which fences the text of every handler error and failed request unless it is a refusal, a marshal error or a bare protocol error, and drops the `structuredContent` copy next to fenced text; and the server-instructions sentence.
- `mcptest`: an in-memory client session helper (`Connect`, `ListTools`) and a tool-quality linter (`Lint`, `AssertTools`). It checks annotations, titles, descriptions, destructive warnings, schema property descriptions and the `enum=` leak. Rules include `destructive-name`, which flags a tool whose name starts like a delete (`DestructiveNamePrefixes`, `DefaultDestructiveNamePrefixes`) but whose `DestructiveHint` is unset or false, and a `destructive-warning` rule that reads hyphens, dashes and negation (`non-destructive`, `not permanent`). Options cover the title field, a read tool's `DestructiveHint`, description length and depth, warning wording, destructive name prefixes, output schemas, sibling references, an exact expected tool set by annotations (`ExpectTools`) or by name (`ExpectNames`, for example the names a registrar exposes), and custom per-tool and set-level checks.
- `policy`: built-in tool classes `Read`, `Write` and `Delete`, plus `Custom` for server-defined classes on those bases, each with an annotation check (`Check`). Annotation presets `AnnotateRead`, `AnnotateCreate`, `AnnotateUpdate` and `AnnotateDelete`. Access levels `read`, `write` and `full`, and `ResolveAccess` for a legacy read-only flag. `Policy` with classes, toolsets, and allow and deny lists, and its validation. `Registrar` and `AddTool` check every tool at registration; `NewRegistrar` takes the `fence.Fence` of the server; `Finish` validates the policy against the full tool set; `Exposed`, `Hidden` and `IsExposed` report the result before a server exists; `ClassOf`, `Tools` (every registered tool with its derived schemas, for a test) and `SchemaCache` (for a server built per request) answer for every registered tool, hidden ones included; and `Install` adds only the allowed tools to each server, so disallowed tools are absent from `tools/list`. `Install` also seals each server, so a tool added to it some other way under a name the policy does not expose is neither listed nor callable, and adds the fence middleware, so the text of the errors the server returns is fenced unless it is a `fence.Refuse` error, a fence marshal error or a bare protocol error. Registration panics on programmer errors (a class and annotation mismatch, a duplicate name, an invalid tool name, missing annotations, a nil or zero-value fence).

[Unreleased]: https://github.com/tphakala/ruori/compare/v0.4.0...HEAD
[0.4.0]: https://github.com/tphakala/ruori/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/tphakala/ruori/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/tphakala/ruori/compare/v0.1.1...v0.2.0
[0.1.1]: https://github.com/tphakala/ruori/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/tphakala/ruori/releases/tag/v0.1.0
