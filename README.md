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

## Requirements

- Go 1.27.
- go-sdk v1.8.0 or newer. v1.8.0 is the floor: it is the lowest version any consumer runs, and every API the v0.1.0 packages use exists there.

## License

Apache-2.0. See [LICENSE](LICENSE).
