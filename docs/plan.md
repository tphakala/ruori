# ruori: implementation plan

ruori is a shared Go library for Model Context Protocol servers built on the official go-sdk (`github.com/modelcontextprotocol/go-sdk`). The name is Finnish for a ship's helm: the controls a server is steered by.

## Why

Several Go MCP servers (solidserver-mcp, centreon-mcp-go, panos-mcp-go, agy-mcp, jev-mcp) each carry their own copy of the same plumbing, and the copies have drifted:

- Access policy. panos-mcp-go enables writes with `PANOS_ALLOW_WRITES` and leaves write tools unregistered otherwise; `PANOS_READ_ONLY` is rejected at startup. centreon-mcp-go has a `Registrar` keyed on the tool's `ReadOnlyHint` (`MCP_READ_ONLY`) that keeps every tool listed and refuses mutating ones at call time. solidserver-mcp calls `CheckReadOnly` inside each mutating handler and still lists write tools in read-only mode. The annotation helpers come in two families: solidserver-mcp's `readOnlyTool`, `additiveTool` and `destructiveTool`, and the `readOnlyTool`, `createTool`, `updateTool` and `deleteTool` set the other servers share, which differ on update and on the read tool's `DestructiveHint`.
- Untrusted-data fence. solidserver-mcp wraps appliance data in `<untrusted-data source="solidserver">`, while centreon-mcp-go uses `<<<CENTREON_DATA_BEGIN>>>` markers.
- Transports. stdio and streamable HTTP runners, hand-wired `CrossOriginProtection`, `/health` and `/ready` endpoints, and (in solidserver-mcp only) a unix socket transport.
- `_FILE` secret loading, log redaction, preflight (doctor) checks, tool-quality tests and an HTTP retry transport, each written per server.

A fix to any of these lands in one server and stays missing from the others.

## Shape

One module, `github.com/tphakala/ruori`, with small, independent packages. Consumers import only what they use.

- License Apache-2.0.
- `go.mod` names the Go minor only (`go 1.27`) with no `toolchain` line. CI uses `setup-go` with `check-latest: true`. golangci-lint v2.16.0 or newer.
- Dependencies: the standard library and go-sdk only. ruori requires go-sdk v1.9.1, the newest release when it was raised (2026-12-20). It supports only the go-sdk version `go.mod` requires and is not tested against older ones. Dependabot bumps go-sdk like any other module.
- The ruleguard lint rules live in `rules/`, a separate lint-only module, so the ruleguard DSL is a requirement of that module and never of ruori's. The root lint run needs a workspace joining the two modules, because golangci-lint's ruleguard loader resolves the DSL import of `rules/*.go` through the main modules (golangci-lint 2.16.0). That `go.work` is generated and gitignored (`task work`, and a step in the CI lint job), not committed: module zips carry every tracked file except nested modules, and `export-ignore` cannot keep one out, because cmd/go turns that attribute off when it builds module zips (`cmd/go/internal/modfetch/codehost/git.go:939-947`, Go 1.27.5). The v0.1.0 zip carried a `go.work` that names a `./rules` the zip leaves out. Vet, lint and the probe tests run inside `rules/` and need no workspace.
- v0.x: breaking changes are allowed between minor releases and are called out in the release notes.

## Packages

1. `policy`. Tool classes (read, write, delete; servers can define further classes on these three bases and require annotation hints of them, without changing what an access level enables), annotation presets, and a registration-time check that each tool's annotations match its class. A policy made of enabled classes (an access level `read`, `write` or `full` maps onto the built-in ones through `Access.Classes`), named toolsets, and tool allow and deny lists by name. A registrar that checks every tool at registration, validates the policy against the full set of offered tools, reports the names it will expose before the server is created, and installs only those tools on each server, so disallowed tools never reach `tools/list`. `Install` also seals each server, so a tool added to it some other way under a name the policy does not expose is neither listed nor callable, and fences each server's errors with the fence the registrar was made with. A call hook (`Use`) runs around every call to an exposed tool, inside the seal and the fence. Tools of the classes in `Policy.Confirm` run only after the user of the client has agreed to the call. The registrar answers `ClassOf`, `Tools` and `SchemaCache` for tests and per-request servers. Each server keeps its own environment variable names and maps them onto the policy, so existing settings keep working.
2. `fence`. One untrusted-data fence: a one-line note, then `<untrusted-data source="NAME">` and `</untrusted-data>`. The body always goes through `json.Marshal` (compact). Raw text is encoded as a JSON string, so one rule covers both paths. `json.Marshal` escapes `<`, `>` and `&` but leaves DEL, NEL, bidi, zero-width and tag characters, letters that draw as nothing and angle-bracket lookalikes raw, so the fence escapes those after marshaling and the body stays one line with the closing tag only at its end. `WithTransform` passes every string of a body through a function, such as a redactor, before the escaping, in error text and refusal details too, and `Transform` gives a server that cuts a text itself the text to cut. Do not switch to an encoder with `SetEscapeHTML(false)`. A body over a limit (256 KiB by default, `WithMaxBytes` changes it) becomes a truncation marker that keeps the closing tag last; `Fit` and `FitString` first fit a list or a long string to a byte budget measured on the whole fenced text, so the marker is the last resort. `NAME` is 1 to 64 ASCII letters, digits and hyphens and is checked at construction. A fenced tool returns no `structuredContent` and declares no output schema, so no unfenced copy of the data reaches the client when the handler returns the nil out the result helpers give; the fence middleware drops a copy otherwise. The result helpers only fit a handler whose output type is `any`, and fence errors never carry the data's text. The same middleware fences the text of every handler error, and of any other failed request, unless it is a refusal (`fence.Refuse`, or `fence.RefuseWith`, whose detail is fenced), a fence marshal error or a bare protocol error, and `policy.Registrar.Install` adds it to every server it installs on. XML-style tags follow Anthropic's prompt-engineering guidance on separating instructions from variable input (https://platform.claude.com/docs/en/build-with-claude/prompt-engineering/claude-prompting-best-practices). The package also provides the server-instructions sentence that explains the fence.
3. `mcptest`. Shared tool-quality assertions over a server's registered tools: explicit annotations, informative descriptions, destructive tools that warn in their description, documented input and output schema fields, input schemas that say what happens to an argument they do not list, and a golden-file assertion of the tool surface (names, titles, annotations, descriptions and schemas), so a change a client would see shows in review. Rules on which the servers disagree (title field, a read tool's `DestructiveHint`, description length, schema description depth, sibling references, warning wording) are options; server-specific house rules plug in as custom checks.
4. `serve`. Runners for stdio, streamable HTTP, a unix socket and an existing listener. A cancelled context is a requested stop: running calls are answered within a drain timeout, HTTP event streams end after them, and the runner returns nil. HTTP has `CrossOriginProtection`, an optional bearer token that an address other than loopback requires, `/health`, and `/ready` with a hook whose error is only logged. The unix socket is created with mode 0600 without touching the umask, and a start does not take over one that a process listens on.
5. `envconfig`. Environment settings read through one `Load` call that returns every problem at once: strings, bools, bounded integers, durations, fixed sets, comma lists, any other type through a parser, and secrets from a variable or the file its `_FILE` twin names (setting both is an error). No error holds a value, a path or the content of a file.
6. `redact`. A `Redactor` replaces the secrets it was made with, in a closed list of encoded forms, and the user info of URLs, and for logs also IPv4, IPv6, MAC and email addresses. It is the transform of a fence (`Redact`, which changes nothing the second time), and `ReplaceAttr` redacts the attributes a handler of `log/slog` writes, before they are encoded and without a change of the format. `Reason` describes an error in fixed text and copies nothing out of it.
7. `doctor`. A probe runner with per-probe budgets and a printed report, plus generic DNS, TCP and TLS probes. Authentication probes stay in each server.
8. `httpretry`. A retrying, rate-limited `http.RoundTripper` with bounded backoff, Retry-After handling and request body replay. The limiter is an interface (`Wait(ctx) error`), which `*rate.Limiter` from `golang.org/x/time/rate` satisfies, so the module itself takes no dependency on it. Seed it from solidserver-mcp's transport as of tphakala/solidserver-mcp#85: GET, HEAD, OPTIONS, TRACE and PUT are retried on transient errors and on 429, 502, 503 and 504, while POST, PATCH and DELETE are resent only when the request never left the client or the server answered 429, so a delete that succeeded is not reported as failed by its own replay (tphakala/solidserver-mcp#81).

Not shared: tool definitions, domain-specific object scopes (spaces, zones, hosts, vsys), and API client libraries, which keep their own middleware.

## Releases

- v0.1.0: `policy`, `fence`, `mcptest`.
- v0.2.0: `policy` call hooks and two more annotation presets; `fence.RefuseWith`, `Fit`, `FitString` and `Inspectable`; `mcptest.AssertGolden` and a schema walk over every subschema keyword; go-sdk v1.9.1 required.
- v0.3.0: `serve`, `envconfig`; `policy` gains opt-in per-class confirmation for exposed destructive tools (MCP elicitation; a client that cannot show the question is refused), `HandlerError`, and annotation hints that a custom class can require; `fence.FitCount`.
- v0.4.0: `redact`, `doctor`; `fence` gains `WithTransform` and `Transform`, so `redact` plugs into the fence, and `Fit` and `FitString` become its methods.
- v0.5.0: `httpretry`.

Each package gets a short design note, reviewed before its code is written. It starts from the best existing implementation among the servers above: for `policy`, centreon-mcp-go's single registration choke point, combined with panos-mcp-go's registration-time hiding and the access-scope designs in solidserver-mcp#79 and centreon-mcp-go#136; for `fence`, solidserver-mcp's fence, taking centreon-mcp-go's choice to emit no `structuredContent`; and for `serve` and `httpretry`, solidserver-mcp's unix transport and retry transport.

## Adoption

- Every consumer migrates in its own dedicated pull request.
- solidserver-mcp pilots each release first. Its access-scopes issue (tphakala/solidserver-mcp#79) drives v0.1.0.
- The other servers (centreon-mcp-go, panos-mcp-go, agy-mcp, jev-mcp) each migrate in one pull request once v0.4.0 has settled the API, plus a small one for `httpretry` where it applies.
- Adopting `fence` changes the text a model sees from that server, errors included. Each migration pull request says so in its description and the server's release notes, and, for servers that emitted `structuredContent`, that fenced tools no longer do.
- Adopting `serve` moves the endpoint of agy-mcp and jev-mcp, which answer on every path today, to `/mcp`. Their migration pull requests and release notes say so.

## Verification

Each package ships with tests that pin its contract:

- `policy`: tools/list contents per access level and toolset, no tool on a server before the policy is validated, a registration-time panic on an annotation and class mismatch, an error for unknown names in the configuration, handler errors on an installed server that reach the client fenced unless they are refusals, call hooks that run once per call for exposed tools only, inside the fence, and no run of a confirmed tool without a yes to that call.
- `fence`: a forged closing tag in the data stays inside the fence, in a result and in an error.
- `serve`: a call in progress at a stop is answered on stdio and HTTP, cross-origin requests and requests without the token are rejected, an address other than loopback needs a token, `/ready` reflects the hook without its error text, and the socket of a listening process or of another one is left alone.
- `envconfig`: no error holds a value, a path or the content of a file, whichever reader made it, and a bad variable always fails the load.
- `redact`: no secret and no listed form of one is left outside a placeholder, a second pass changes nothing, with its `ReplaceAttr` both `log/slog` handlers write what they would without it apart from the redaction, and no reason holds text of the error.
- `httpretry`: Retry-After is honored, request bodies are replayed, and the per-method eligibility rule from its design note holds.
