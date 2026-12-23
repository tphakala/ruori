// Package ruori is a shared library for Model Context Protocol servers built
// on github.com/modelcontextprotocol/go-sdk.
//
// The root package holds no code. The functionality lives in small,
// independent packages that consumers import one by one:
//
//   - policy: tool classes, annotation presets and a registrar that decides
//     which tools a server exposes and which of them ask the user first.
//   - fence: an untrusted-data fence for tool and resource output.
//   - mcptest: an in-memory client session helper, tool-quality checks and a
//     golden file of the tool surface.
//   - envconfig: environment settings and _FILE secrets, with errors that never
//     repeat a value.
//   - serve: stdio, streamable HTTP and unix socket runners that answer the
//     running calls before they stop.
//   - redact: secrets, URL user info and addresses kept out of logs and tool
//     results, and errors described in fixed text.
//   - doctor: a runner for preflight checks, with probes for DNS, TCP and TLS.
//
// Later releases are planned to add httpretry.
// The plan, package list and release order are in docs/plan.md.
package ruori
