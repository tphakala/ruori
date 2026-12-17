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
- Dependencies: the standard library and go-sdk only. Require the lowest go-sdk version the code needs, so consumers on older go-sdk releases can still adopt it. The floor is go-sdk v1.8.0, the lowest version any consumer runs; every API the v0.1.0 packages use exists there. Dependabot ignores go-sdk so the floor only moves by decision.
- The ruleguard lint rules live in `rules/`, a separate lint-only module, so the ruleguard DSL is a requirement of that module and never of ruori's. A root `go.work` joins the two modules because golangci-lint resolves the DSL import through the workspace. Consumers never see either, because Go ignores `go.work` in dependency modules and module zips exclude nested modules.
- v0.x: breaking changes are allowed between minor releases and are called out in the release notes.

## Packages

1. `policy`. Tool classes (read, write, delete; servers can define further classes on these three bases without changing what an access level enables), annotation presets, and a registration-time check that each tool's annotations match its class. A policy made of enabled classes (an access level `read`, `write` or `full` maps onto the built-in ones through `Access.Classes`), named toolsets, and tool allow and deny lists by name. A registrar that checks every tool at registration, validates the policy against the full set of offered tools, reports the names it will expose before the server is created, and installs only those tools on each server, so disallowed tools never reach `tools/list`. Each server keeps its own environment variable names and maps them onto the policy, so existing settings keep working.
2. `fence`. One untrusted-data fence: a one-line note, then `<untrusted-data source="NAME">` and `</untrusted-data>`. The body always goes through `json.Marshal` (compact). Raw text is encoded as a JSON string. `json.Marshal` escapes `<` and `>`, so data cannot forge the closing tag, and one escaping rule covers both paths. Do not switch to an encoder with `SetEscapeHTML(false)`. `NAME` is restricted to ASCII letters, digits and hyphens and is checked at construction. A fenced tool returns no `structuredContent` and declares no output schema, so no unfenced copy of the data reaches the client; the result helpers only fit a handler whose output type is `any`, and fence errors never carry the data's text. XML-style tags follow Anthropic's prompt-engineering guidance on separating instructions from variable input (https://platform.claude.com/docs/en/build-with-claude/prompt-engineering/claude-prompting-best-practices). The package also provides the server-instructions sentence that explains the fence.
3. `mcptest`. Shared tool-quality assertions over a server's registered tools: explicit annotations, informative descriptions, destructive tools that warn in their description, documented input and output schema fields. Rules on which the servers disagree (title field, a read tool's `DestructiveHint`, description length, schema description depth, sibling references, warning wording) are options; server-specific house rules plug in as custom checks.
4. `serve`. stdio, streamable HTTP and unix socket runners with `CrossOriginProtection`, health and readiness hooks, timeouts and graceful shutdown.
5. `envconfig`. Environment values plus `_FILE` secrets, bools, durations and comma lists, with errors that never echo a secret.
6. `redact`. A secret scrubber, IP, MAC and email redaction for logs, and safe error reasons.
7. `doctor`. A probe runner with per-probe budgets and a printed report, plus generic DNS, TCP and TLS probes. Authentication probes stay in each server.
8. `httpretry`. A retrying, rate-limited `http.RoundTripper` with bounded backoff, Retry-After handling and request body replay. The limiter is an interface (`Wait(ctx) error`), which `*rate.Limiter` from `golang.org/x/time/rate` satisfies, so the module itself takes no dependency on it. Seed it from solidserver-mcp's transport as of tphakala/solidserver-mcp#82: idempotent methods are retried on transient errors and on 429, 502, 503 and 504, while POST and PATCH are resent only when the request never left the client or the server answered 429. Open design item: a replayed DELETE can still report a failure for a delete that succeeded (tphakala/solidserver-mcp#81). Settle that before `httpretry` ships.

Not shared: tool definitions, domain-specific object scopes (spaces, zones, hosts, vsys), and API client libraries, which keep their own middleware.

## Releases

- v0.1.0: `policy`, `fence`, `mcptest`.
- v0.2.0: `serve`, `envconfig`.
- v0.3.0: `redact`, `doctor`.
- v0.4.0: `httpretry`.

Each package gets a short design note, reviewed before its code is written. It starts from the best existing implementation among the servers above: for `policy`, centreon-mcp-go's single registration choke point, combined with panos-mcp-go's registration-time hiding and the access-scope designs in solidserver-mcp#79 and centreon-mcp-go#136; for `fence`, solidserver-mcp's fence, taking centreon-mcp-go's choice to emit no `structuredContent`; and for `serve` and `httpretry`, solidserver-mcp's unix transport and retry transport.

## Adoption

- Every consumer migrates in its own dedicated pull request.
- solidserver-mcp pilots each release first. Its access-scopes issue (tphakala/solidserver-mcp#79) drives v0.1.0.
- The other servers (centreon-mcp-go, panos-mcp-go, agy-mcp, jev-mcp) each migrate in one pull request once v0.3.0 has settled the API, plus a small one for `httpretry` where it applies.
- Adopting `fence` changes the text a model sees from that server. Each migration pull request says so in its description and the server's release notes, and, for servers that emitted `structuredContent`, that fenced tools no longer do.

## Verification

Each package ships with tests that pin its contract:

- `policy`: tools/list contents per access level and toolset, no tool on a server before the policy is validated, a registration-time panic on an annotation and class mismatch, and an error for unknown names in the configuration.
- `fence`: a forged closing tag in the data stays inside the fence.
- `serve`: cross-origin requests are rejected, and readiness reflects the hook.
- `envconfig`: secrets never appear in errors.
- `httpretry`: Retry-After is honored, request bodies are replayed, and the per-method eligibility rule from its design note holds.
