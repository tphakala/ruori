# serve

Design note for `github.com/tphakala/ruori/serve`. The tests pin the rules below. go-sdk lines are those of v1.9.1, net/http lines those of Go 1.27.5.

## Purpose

solidserver-mcp, centreon-mcp-go, panos-mcp-go, agy-mcp and jev-mcp each have their own runners, and the copies differ in what they get right: which timeouts they set, whether a stop loses the calls that are running, whether a readiness error reaches the client, what a second start does to the socket of the first, and which addresses need a token. `serve` is one set of runners for all of them:

- `Stdio` serves one session on stdin and stdout.
- `HTTP` serves streamable HTTP on a TCP address, `Unix` on a unix socket, and `Listener` on a listener the caller made.

## Stopping

A runner blocks until its context is cancelled. That is a requested stop, so it returns nil, also when the drain ran out, which it logs as a warning. Bad options and a refused address stay errors.

- The running calls get `DrainTimeout` to be answered. The default of 8 seconds is just under the 10 seconds Docker waits between SIGTERM and SIGKILL.
- The SDK does not tell a handler about a stop: it takes the cancellation out of the context a handler gets (`internal/jsonrpc2/conn.go:231`). `serve` does not add it back, because a tool that writes should finish. A server gives a tool that should end early the same context it gives the runner.
- The package installs no signal handler. A program passes the context of `signal.NotifyContext`.

## Stdio

`Server.Run` closes the session as soon as its context ends (`mcp/server.go:1497`), and a session that is closing refuses to write (`internal/jsonrpc2/conn.go:792`), so the answers of the running calls are lost. `Stdio` keeps the session open instead, refuses new calls, waits for the running ones, and then closes it.

- A receiving middleware counts the calls. The handler's return is too early to end the count, because the answer is marshaled and written after it. The SDK cancels the context of a request once its answer is written (`internal/jsonrpc2/conn.go:750` and `:770`), so the count ends there.
- The middleware belongs to the server, so it counts and refuses only the calls of its own session. The server can have other sessions, and `Stdio` can serve it again.
- `subscriptions/listen` is not counted. It answers only when the session closes.
- The session keeps reading during the drain, so a tool that asks the client a question gets the answer.
- When the client closes stdin, the SDK cancels the running calls and drops their answers (`internal/jsonrpc2/conn.go:587`). `Stdio` returns nil.

## HTTP

| Route | Answer |
|---|---|
| `/mcp` | the SDK's streamable HTTP handler, with sessions |
| `GET /health` | 200 `{"status":"ok"}` while the process runs |
| `GET /ready` | 200 `{"status":"ok"}` or 503 `{"status":"unavailable"}` |

The bodies hold nothing else, because these two routes need no token.

- Reading a header may take 10 seconds, reading a request 30 seconds, and an idle connection is closed after 120 seconds. A header may have 64 KiB. These are fixed.
- `ReadTimeout` does not cut a long call or an event stream: net/http clears the read deadline once the body has been read (`net/http/server.go:737`).
- There is no `WriteTimeout`. It is one deadline for the whole answer (`net/http/server.go:1038`), so it cuts every event stream and every call that lasts longer.
- A session ends after 8 hours without a POST. The SDK never ends one by default (`mcp/streamable.go:756`), so a client that goes away without a DELETE would leave its session until the next restart. An open event stream does not count as use.

### Order of a stop

1. The listener and the idle connections are closed.
2. The POST requests that are running finish.
3. The event streams end.

The listener is closed first so that the next process can take the address during the drain.

A client keeps an event stream open for as long as it is connected, so `http.Server.Shutdown` alone always waits for the whole timeout. The streams come last because a go-sdk client tries 5 times to reconnect a stream that ended (`mcp/streamable.go:2250`) and then fails the session, with every call that is still running.

The count is of requests, not of tools. A tool whose client has gone runs on in the SDK, and nobody can get its answer, so it does not hold up the stop.

A request that arrives on an open connection during the stop is mostly dropped by net/http without an answer (`net/http/server.go:2084`). One that got past that check just before gets a 503.

## Access

- A request a browser sends from another origin is refused by `http.CrossOriginProtection`, on every route. It lets GET, HEAD and OPTIONS through (`net/http/csrf.go:136`), which start no call.
- `Token` is a bearer token for `/mcp`. The scheme is matched in any case. The credential is hashed before the constant-time comparison, so its length does not show either. A refusal is a 401 with `WWW-Authenticate: Bearer`, and the log holds the remote address only. A token that no request can match is an error at the start, and the error does not hold it.
- The SDK's `auth.RequireBearerToken` is not used. It is made for OAuth: it sends the text of the verifier's error to the client (`auth/auth.go:147`) and wants an expiry time.
- A listener that is not on a loopback address needs a token. `AllowNoToken` turns that off, for a server behind a proxy that authenticates. The rule looks at the address the listener is bound to. A check of the configured name would need a lookup of its own, which can give another answer than the one of the bind.
- A unix socket given to `Listener` falls under the same rule, because nothing says who can open it: a systemd socket unit makes one for every user unless `SocketMode` is set. `Unix` sets the mode itself, so it needs no token.
- The SDK refuses a request that arrives on a loopback address with another `Host` (`mcp/streamable.go:367`), which stops DNS rebinding. It does not check other addresses.

## Readiness

`/ready` runs the server's own check. Anyone who reaches the port can call it, and a check usually asks the upstream, so:

- one check runs at a time, and its result is used for 1 second;
- a check has 5 seconds, and it goes on when the client that started it leaves, because its result is for the others too;
- the error is logged and never sent, and a panic counts as an error.

## Unix socket

- The mode of the file is the access control, so no token is required. The socket is bound in a new directory with mode 0700, gets mode 0600, and is then renamed to its path. Setting the umask instead would change it for the whole process, and with it the files and directories other goroutines create.
- A path that holds anything but a socket is refused, a symbolic link included.
- A socket is replaced only if nobody listens on it. A dial has to be refused; a dial that succeeds or fails in another way is an error.
- On return the file is removed only if it is still the one this process made.
- The path has a limit of 103 bytes on macOS and 107 on Linux and Windows. The temporary path has to fit too. It adds up to 15 bytes to the path of the directory.
- Windows has no file modes. The socket is bound at its path, without the temporary one, and the ACL of the directory protects it.

## Not included

- TLS. A reverse proxy does that.
- OAuth, and more than one token.
- The SDK's stateless mode. No server uses it.
- Signal handling.
- A minimum length for the token. The server checks its own settings.
- More routes, or another path for the endpoint.
- Socket activation beyond `Listener`.

## Limits

- Over HTTP a tool that asks the client a question during the stop waits in vain, because the answer is a new request. The drain runs to its limit.
- A client that sends `subscriptions/listen` in a session of an older protocol keeps a POST open, so the drain runs to its limit.
- A stop does not close the HTTP sessions, for which the SDK has no method. When the drain has run out, handlers can still be running as well. The process is expected to exit.
- A readiness check that ignores its context blocks `/ready`.
- A proxy on the same machine has to send a loopback `Host`, or the SDK answers 403.
- A listening process whose queue of connections is full refuses a dial on macOS, so its socket looks abandoned. Two processes that start in the same instant can both take the path. A process that dies while it starts can leave a directory with a name that begins with `.s`.
