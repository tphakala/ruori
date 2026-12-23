# ruori

[![CI](https://github.com/tphakala/ruori/actions/workflows/ci.yml/badge.svg)](https://github.com/tphakala/ruori/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/tphakala/ruori.svg)](https://pkg.go.dev/github.com/tphakala/ruori)

ruori is a shared Go library for Model Context Protocol servers built on [go-sdk](https://github.com/modelcontextprotocol/go-sdk). It collects plumbing that MCP servers otherwise copy from each other: tool access policy, an untrusted-data fence, tool-quality tests and more. The name is Finnish for a ship's helm.

The project is pre-release. Packages and release targets are listed below; the full plan is in [docs/plan.md](docs/plan.md).

## Packages

| Package | Purpose | Release |
|---|---|---|
| `policy` | Tool classes, annotation presets, and a registrar that exposes only the tools a policy allows and asks the user before it runs the ones you choose | v0.1.0 |
| `fence` | One untrusted-data fence for tool and resource output | v0.1.0 |
| `mcptest` | In-memory client session helper, tool-quality checks and a golden file of the tool surface | v0.1.0 |
| `serve` | stdio, streamable HTTP and unix socket runners | v0.3.0 |
| `envconfig` | Environment settings and `_FILE` secrets, with every problem reported at once and no value in an error | v0.3.0 |
| `redact` | Secrets, URL user info and addresses kept out of logs and tool results, and errors described in fixed text | v0.4.0 |
| `doctor` | Preflight checks: a runner for a server's own probes, probes for DNS, TCP and TLS, and a report for a terminal or a tool | v0.4.0 |
| `httpretry` | Retrying, rate-limited `http.RoundTripper` | v0.5.0 |

## Usage

A server registers every tool through a `policy.Registrar`, which keeps the tools its policy disallows off the server, and returns upstream data through a `fence.Fence`, which the registrar also uses to fence the errors the server returns:

```go
data := fence.MustNew("inventory", "")
p := &policy.Policy{
	Classes: policy.AccessRead.Classes(),
	Confirm: []policy.Class{policy.Delete}, // ask the user before a delete, once the policy exposes one
}
r, err := policy.NewRegistrar(p, data)
if err != nil {
	return err
}
policy.AddTool(r, policy.Read, listHostsTool, func(ctx context.Context, _ *mcp.CallToolRequest, in hostsInput) (*mcp.CallToolResult, any, error) {
	hosts, err := client.Hosts(ctx, in.Space)
	if err != nil {
		if apiErr, ok := errors.AsType[*apiError](err); ok {
			return data.ErrorResult(apiErr.Message) // the API's own words, inside the fence
		}
		// Any other error can hold a URL with a key. Log it, and tell the
		// client only what the server writes.
		log.Printf("list_hosts: %v", err)
		return nil, nil, fence.Refuse("inventory is unreachable")
	}
	return data.Result(map[string]any{"space": in.Space, "hosts": hosts})
})
policy.AddTool(r, policy.Delete, deleteHostTool, deleteHost)
if err := r.Finish(); err != nil {
	return err // a typo in the policy's names stops startup
}
log.Printf("access policy: %s; exposed %v; hidden %v", p, r.Exposed(), r.Hidden())
s := mcp.NewServer(impl, &mcp.ServerOptions{
	Instructions: instructionsFor(r.Exposed()) + " " + data.Instructions(),
	SchemaCache:  r.SchemaCache(), // a server built per request finds the schemas already derived
})
r.Install(s)
```

At the `read` access level only `list_hosts` reaches the server; `delete_host` is not listed and cannot be called. `Install` also seals the server: a tool added to it some other way under a name the policy does not expose is neither listed nor callable. And it fences the errors the server returns: a handler error, an argument error from the SDK and an error from a resource read reach the client inside the fence. A `fence.Refuse` error and a fence marshal error are the server's own words and stay unfenced. So does a bare `*jsonrpc.Error`, such as the SDK's unknown-tool error, so a handler must not return one built from upstream text. A `fence.RefuseWith` error shows its reason unfenced and its upstream detail inside the fence. `Use` adds a call hook that runs around every call to an exposed tool, inside the seal and the fence, for example to refuse calls once a credential has expired or to log each call; `ExampleRegistrar_Use` shows one. A hook can tell a handler's failure from an argument the SDK refused (`policy.HandlerError`) and from a call the user did not confirm (`policy.ErrNotConfirmed`); `ExampleHandlerError` shows a hook that answers the first with fixed text and leaves the others readable. `AccessRead` is the recommended default for a new server, so an unset environment exposes no write or delete tool. `ExampleNewRegistrar` in the `policy` package is the runnable version; keep the two in sync.

`Confirm` lists the classes whose tools ask the user first. The client shows the tool and its arguments in a form (MCP elicitation), and the tool runs once for each yes. A no reaches the model as a refusal it can read, and so does a call from a client that cannot show the form. There is no `confirm: true` argument to use instead, because the model could set it on its own. `ExamplePolicy_confirm` is the runnable version.

One test lints the tools the server lists and checks that they are exactly the exposed ones. A second lints every registered tool, hidden ones included, and compares them with a golden file:

```go
func TestToolQuality(t *testing.T) {
	r := newRegistrar(t) // registers every tool under a policy that exposes all of them
	s := newServer(t, r) // the server factory the program uses, which calls r.Install
	mcptest.AssertTools(t, s, mcptest.ExpectNames(r.Exposed()...))
}

func TestRegisteredToolQuality(t *testing.T) {
	tools, err := newRegistrar(t).Tools(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range mcptest.Lint(tools) {
		t.Error(f)
	}
	mcptest.AssertGolden(t, tools, "testdata/tools.golden.json")
}
```

The golden file lists each tool's name, title, description, annotations and schemas, sorted by name, so a change a client would see shows in the diff of a pull request. Run the test with `MCPTEST_UPDATE_GOLDEN=1` to write or rewrite the file, and review its diff like code.

`envconfig` reads the settings. A reader returns the value or the default, and `Load` returns every problem at once. No error holds a value, because a credential can be pasted into the wrong variable:

```go
var cfg config
err := envconfig.Load(os.Getenv, func(e *envconfig.Env) {
	cfg.Host = e.String("INVENTORY_HOST", "localhost")
	cfg.Port = e.Int("INVENTORY_HTTP_PORT", 8080, 1, 65535)
	cfg.Access = e.Parse("INVENTORY_ACCESS", policy.AccessRead, "read, write or full", policy.ParseAccess)
	cfg.AllowedNets = e.ParseList("INVENTORY_ALLOWED_NETS", "a CIDR prefix", netip.ParsePrefix)
	e.Require("INVENTORY_TOKEN", "INVENTORY_TOKEN_FILE")
	cfg.Token = e.Token("INVENTORY_TOKEN") // or the file INVENTORY_TOKEN_FILE names
})
if err != nil {
	return err // INVENTORY_HTTP_PORT: want an integer from 1 to 65535
}
```

`serve` runs the server and stops it without losing a call that is running. Cancel the context to stop it: the runner answers the calls in progress, for up to 8 seconds by default, and returns nil:

```go
ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
defer stop()

opts := &serve.HTTPOptions{
	Server: func(*http.Request) *mcp.Server { return s },
	Token:  cfg.HTTPToken,
	Ready:  client.Ping, // for /ready
}
switch cfg.Transport {
case "http":
	return serve.HTTP(ctx, cfg.Addr, opts) // /mcp, /health and /ready
case "unix":
	return serve.Unix(ctx, cfg.Socket, opts)
default:
	return serve.Stdio(ctx, s, nil)
}
```

An address other than loopback needs a token, or `AllowNoToken` behind a proxy that authenticates. On a loopback address the token is optional, but without one every user of the machine can call the tools. There is no TLS; put a proxy in front for that. The tools do not see the stop, so give them the same context when they should end early.

`redact` replaces the server's credentials in its log and in what a fence returns:

```go
secrets := redact.New(cfg.Token, cfg.HTTPToken) // a blank one is skipped
logs := secrets
if cfg.RedactAddresses {
	logs = secrets.WithAddresses() // IPv4, IPv6, MAC and email
}
slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{ReplaceAttr: logs.ReplaceAttr})))
data := fence.MustNew("inventory", "").WithTransform(secrets.Redact) // use this copy everywhere, NewRegistrar too
```

It finds the exact value of a secret, the escaped and encoded forms these errors and logs give it, and the user info of URLs. The handlers of `log/slog` do not pass the name of a log group to `ReplaceAttr`, so keep group names fixed text. `redact.Reason(err)` describes a network error in fixed text such as `connection refused`, without any text of the error, so a tool can return it: `fence.Refuse("inventory: " + redact.Reason(err))`. A server that logs in with HTTP Basic also passes `user + ":" + password`, the text whose base64 the header holds, but only when a password is set. A `Redactor` finds only what it was given; `docs/design/redact.md` lists what it does not find.

`doctor` checks what the server depends on, for a `doctor` command or a tool. The probes run at the same time, except that one waits for those it needs and is skipped unless they pass or warn:

```go
report := doctor.Run(ctx,
	doctor.Probe{Name: "dns", Run: doctor.DNS(cfg.Host)},
	doctor.Probe{Name: "tcp", Needs: []string{"dns"}, Run: doctor.TCP(cfg.Addr)},
	doctor.Probe{Name: "tls", Needs: []string{"tcp"}, Run: doctor.TLS(cfg.Addr, tlsConfig)},
	doctor.Probe{Name: "credentials", Needs: []string{"tls"}, Run: func(ctx context.Context) (doctor.Status, string) {
		if err := client.Ping(ctx); err != nil {
			return doctor.Fail, redact.Reason(err)
		}
		return doctor.Pass, "token accepted"
	}},
)
fmt.Println(report)
if !report.OK() {
	os.Exit(1)
}
```

It prints each result, such as `[PASS] tls: TLS 1.3, certificate expires 2027-03-01`, and the counts. A report is also a list that marshals to JSON, for a tool that returns it through the fence. Each probe has 10 seconds unless it sets a `Timeout`. The network probes connect directly, so leave them out when the server's client uses a proxy. `ExampleRun` is a runnable version without the network.

## Requirements

- Go 1.27.
- The go-sdk version that `go.mod` requires; older go-sdk versions are not supported.

## License

Apache-2.0. See [LICENSE](LICENSE).
