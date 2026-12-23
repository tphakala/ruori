# doctor

Design note for `github.com/tphakala/ruori/doctor`. The tests pin the rules below. Standard library lines are those of Go 1.27.5.

## Purpose

solidserver-mcp, centreon-mcp-go, agy-mcp and jev-mcp each have a doctor command that checks the settings, the network and the credentials before the server is used. Each records and prints the results in its own way. Most of them print the text of an error, which can hold a URL with a key. `doctor` is the part they share: a runner, a report and three network probes. What to check stays in each server.

## Run

`Run(ctx, probes...)` runs the probes and returns one result for each, in the order they were given. They run at the same time, except that one waits for those in its `Needs`.

- `Needs` names earlier probes. A probe starts when those have ended, and is skipped unless each of them passed or warned. The detail names the first one that did not: `dns did not pass`. A need that was skipped counts as one that did not pass, so a server that skips one check on purpose skips what builds on it as well.
- `Needs` also orders memory. A probe can read a variable that a needed probe wrote, because it starts only after that one has returned.
- The budget (`Timeout`, 10 seconds by default) starts when the probe starts, not while it waits for others.
- `Run` stops waiting for a probe when its budget is spent, whether or not the probe obeys its context. The result is a failure, `no result within 10s`. The probe that is left behind can write only to a channel of its own, so it cannot change the report later.
- When `ctx` ends, every probe that has no result yet fails with `interrupted`, or is skipped because of its needs. No new one starts. So a run that was cut short is never healthy. A deadline on `ctx` counts in the same way.
- What a probe returns after its context has ended is ignored. It says that the probe stopped, not what it was checking.
- A status other than the four is a failure. The zero value is not one of them, so a forgotten status cannot pass.
- A panic in a probe is a failure too. The probe has a goroutine of its own, so the caller could not recover the panic, and a doctor that is also a tool would take the server down. The detail holds the type of the panic value and not the value, which can hold anything.
- An empty or repeated name, a nil `Run`, a negative timeout and a need that is not an earlier probe panic before any probe starts. Because needs point backwards, there can be no cycle.

`OK` reports that no probe failed. A warning does not count, and neither does a skip: a skip that follows from a failure comes with that failure, and any other was the choice of the server. An empty report is not OK: no probe ran, and none said that this is on purpose.

## Report

`String` is for a terminal:

```
[PASS] settings:
    host: api.example.com
    token: set
[WARN] version: 2.1, 2.2 is out
[FAIL] credentials: the server rejected the token
[SKIP] list hosts: credentials did not pass
1 passed, 1 warned, 1 failed, 1 skipped
```

- A detail of several lines goes below the name, and each line is indented. Upstream text with a line `[PASS] credentials: ok` in it can therefore not pass for a result.
- Hidden characters (control, bidi, zero width and more) and the angle bracket lookalikes such as U+2039, the list of `internal/escape`, are shown as Go escapes such as `\x1b`, in names too, so a detail cannot move the cursor with a control character or reorder the line with a bidi control. Tab stays. A CRLF counts as a line end, and line ends at the end of a detail are dropped.
- Without a detail the line ends after the name.

As JSON a report is an array of `{"name": "dns", "status": "pass", "detail": "192.0.2.1"}`, with no `detail` when it is empty. The strings are not escaped as `String` escapes them. A server that returns a report from a tool puts it through its fence, which escapes them.

## Network probes

`DNS`, `TCP` and `TLS` return a function for `Probe.Run`, so the server picks the names, the needs and the budgets.

| Probe | Passes with | Fails with |
|---|---|---|
| `DNS(host)` | `192.0.2.1, 2001:db8::1`, or `an IP address, no lookup needed` | `redact.Reason` of the error |
| `TCP(addr)` | `connected to 192.0.2.1:443` | the same, or what an address looks like |
| `TLS(addr, config)` | `TLS 1.3, certificate expires 2027-03-01` | the same, or what an address looks like |

- No failure shows the text of an error.
- `addr` needs a host and a port. `net.Dial` takes an address without a host as this machine, so with a forgotten setting the probe could reach something else and pass.
- `TCP` names the address that answered, because a dial tries the addresses of a name until one works.
- `TLS` takes a config with the settings of the server's own HTTP client. Verification is the same as in net/http: both take the name from the address when the config has no `ServerName` (`crypto/tls/tls.go:164`, `net/http/transport.go:1784`). The test gives each of its configs to an HTTP client as well.
- The day the certificate expires is in UTC.
- A connection without a verified certificate chain gives a warning: `TLS 1.3, certificate not verified, expires 2027-03-01`. `crypto/tls` fills `VerifiedChains` when it verified the certificate (`crypto/tls/handshake_client.go:1193`), so a config with `InsecureSkipVerify` gives the warning. The probe reads the result of the handshake and not the config.
- `TLS` copies the config when it is called and leaves its `ClientSessionCache` out, so each run makes a full handshake. A resumed session keeps the certificate and the chains of the handshake that made it (`crypto/tls/handshake_client_tls13.go:461`), so the date could be that of a certificate the server has replaced since.

## Not included

- A probe for credentials. Only the server's own client knows how to ask.
- Exit codes. A server that needs more than one maps the name of the first failed probe to its code.
- A printer for settings. A probe can return them as a detail of several lines.
- A warning before a certificate expires. How early is the choice of each server.
- A limit on the probes that run at the same time.

## Limits

- The network probes connect directly. When the server's HTTP client uses a proxy they can fail although the server works, or pass although the proxy is down. `http.DefaultTransport` takes a proxy from the environment (`net/http/transport.go:48`). Such a server leaves `DNS`, `TCP` and `TLS` out and relies on a probe with its own client.
- One address of a name that answers is enough. A dead one before it only costs time: a dial divides what is left of the budget among the addresses, with at least 2 seconds for each (`net/dial.go:273`). With many dead ones the budget can run out before the one that works.
- Each probe looks the name up again, so `TLS` can reach another address than `TCP` did.
- `TCP` passes for a listener that never answers. `TLS` does not.
- With TLS 1.3 the handshake ends before the peer can refuse a missing client certificate, so `TLS` passes. The probe for the credentials sees it.
- The day a certificate expires is that of the server's own certificate. An intermediate one can expire before it.
- A transport with HTTP/2 writes the protocols into its own config at the first request (`net/http/http2.go:311`). A call of `TLS` with the same config at that moment is a data race, so a server makes its probes before its client is in use, or builds a config for each.
- The probe offers the protocols (`NextProtos`) that the config names. net/http adds `h2` for a transport with HTTP/2, so a peer that insists on one can answer the two differently.
- A config that skips the standard verification and checks the certificate in a callback of its own also gives the warning.
- A terminal wraps a long line, so a part of a long detail can start at the left edge.
- net/http turns a host name with letters outside ASCII into its ASCII form (`net/http/transport.go:3215`). These probes do not, so the server passes that form.
- Two probes that share a variable without `Needs` are a data race, and so is a caller that reads, after `Run`, a variable of a probe that did not return in time or was interrupted: that probe can still be running. The report itself is safe to read.
- A probe that is left behind holds its goroutine until it returns.
- Just before the budget or a deadline of `ctx` ends, a network probe can report its own `request timed out`. Both are failures.
- On Windows a nil pointer dereference in a probe can end the process instead of becoming a result.
- A detail is not redacted.
