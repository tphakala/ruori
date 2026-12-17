# ruori

[![CI](https://github.com/tphakala/ruori/actions/workflows/ci.yml/badge.svg)](https://github.com/tphakala/ruori/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/tphakala/ruori.svg)](https://pkg.go.dev/github.com/tphakala/ruori)

ruori is a shared Go library for Model Context Protocol servers built on [go-sdk](https://github.com/modelcontextprotocol/go-sdk). It collects plumbing that MCP servers otherwise copy from each other: tool access policy, an untrusted-data fence, tool-quality tests and more. The name is Finnish for a ship's helm.

The project is pre-release. Packages and release targets are listed below; the full plan is in [docs/plan.md](docs/plan.md).

## Packages

| Package | Purpose | Release |
|---|---|---|
| `policy` | Tool classes, annotation presets, and a registrar that exposes only the tools a policy allows | v0.1.0 |
| `fence` | One untrusted-data fence for tool and resource output | v0.1.0 |
| `mcptest` | In-memory client session helper and tool-quality checks | v0.1.0 |
| `serve` | stdio, streamable HTTP and unix socket runners | v0.2.0 |
| `envconfig` | Environment values, `_FILE` secrets, bools, durations and lists | v0.2.0 |
| `redact` | Secret and address redaction for logs | v0.3.0 |
| `doctor` | Probe runner and generic network probes | v0.3.0 |
| `httpretry` | Retrying, rate-limited `http.RoundTripper` | v0.4.0 |

## Usage

A server registers every tool through a `policy.Registrar`, which keeps the tools its policy disallows off the server, and returns upstream data through a `fence.Fence`:

```go
data := fence.MustNew("inventory", "")
r, err := policy.NewRegistrar(&policy.Policy{Classes: policy.AccessRead.Classes()})
if err != nil {
	return err
}
policy.AddTool(r, policy.Read, listHostsTool, func(ctx context.Context, _ *mcp.CallToolRequest, in hostsInput) (*mcp.CallToolResult, any, error) {
	hosts, err := client.Hosts(ctx, in.Space)
	if err != nil {
		return data.ErrorResult(err) // the upstream error text stays inside the fence
	}
	return data.Result(hosts)
})
policy.AddTool(r, policy.Delete, deleteHostTool, deleteHost)
if err := r.Finish(); err != nil {
	return err // a typo in the policy's names stops startup
}
s := mcp.NewServer(impl, &mcp.ServerOptions{Instructions: instructionsFor(r.Exposed()) + " " + data.Instructions()})
r.Install(s)
```

At the `read` access level only `list_hosts` reaches the server; `delete_host` is not listed and cannot be called. `ExampleNewRegistrar` in the `policy` package is the runnable version.

A test checks the quality of every tool the server lists:

```go
func TestToolQuality(t *testing.T) {
	mcptest.AssertTools(t, newServer(t))
}
```

## Requirements

- Go 1.27.
- go-sdk v1.8.0 or newer. v1.8.0 is the floor: it is the lowest version any consumer runs, and every API the v0.1.0 packages use exists there.

## License

Apache-2.0. See [LICENSE](LICENSE).
