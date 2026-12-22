# serve

Design note for `github.com/tphakala/ruori/serve`. The tests pin the rules below. go-sdk lines are those of v1.9.1, net/http lines those of Go 1.27.5.

## Purpose

solidserver-mcp, centreon-mcp-go, panos-mcp-go, agy-mcp and jev-mcp each have their own runners, and the copies differ in what they get right: which timeouts they set, whether a stop loses the calls that are running, whether a readiness error reaches the client, what a second start does to the socket of the first, and which addresses need a token. `serve` is one set of runners for all of them:

- `Stdio` serves one session on stdin and stdout, or on another transport in a test.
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
- `subscriptions/listen` is not counted, because it answers only when the session closes. A `ping` is not refused, because a client with keepalive closes a session that does not answer one.
- A notification of the client is not refused either, because a running tool can wait for one.
- The session keeps reading during the drain, so a tool that asks the client a question gets the answer.
- When the client closes stdin, the SDK cancels the running calls and drops their answers (`internal/jsonrpc2/conn.go:587`). `Stdio` returns nil when they have returned, or after `DrainTimeout` with a warning.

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

1. A new call gets a 503, and so does `/ready`.
2. The running calls are answered.
3. The event streams end, and the listener and the connections are closed.

The listener and the streams stay open during the drain because a running call can depend on them. A tool that asks the client a question gets the answer in a new request. A server with `KeepAlive` pings its clients on the event stream, gets the answers as requests too, and closes the session of a client that does not answer (`mcp/shared.go:1049`), which drops the answer of the running call. The price is that the address stays in use: the next process can start only after this one has returned. On a socket that outlives the process, as with systemd socket activation, new clients get the 503 during the drain, where they would otherwise wait for the next process.

During the drain the body of a POST is read with the SDK's own decoder. An answer, a notification and a `ping` go through. Everything else gets the 503, a batch and a body that is no message included.

Only a POST counts as a running call, and the count is of requests, not of tools. A tool whose client has gone runs on in the SDK, and nobody can get its answer, so it does not hold up the stop. Neither does a DELETE, which ends a session and which the SDK holds until the tools of that session return.

What is left after the last answer gets 1 second and is then cut: event streams that end, such a DELETE, and connections that never sent a request, which `http.Server.Shutdown` alone waits for (`net/http/server.go:3336`).

## Access

- A POST or DELETE a browser sends from another origin is refused by `http.CrossOriginProtection`, with a 403 and a warning in the log. It lets GET, HEAD and OPTIONS through (`net/http/csrf.go:136`), which start no call but do reach `/health` and `/ready`.
- `Token` is a bearer token for `/mcp`. The scheme is matched in any case. The credential is hashed before the constant-time comparison, so its length does not show either. A refusal is a 401 with `WWW-Authenticate: Bearer`, and the log holds the remote address only. A token that no request can match is an error at the start, and the error does not hold it.
- The SDK's `auth.RequireBearerToken` is not used. It is made for OAuth: it sends the text of the verifier's error to the client (`auth/auth.go:147`), and it wants an expiry time unless told otherwise.
- A listener that is not on a loopback address needs a token. `AllowNoToken` turns that off, for a server behind a proxy that authenticates. The rule looks at the address the listener is bound to. A check of the configured name would need a lookup of its own, which can give another answer than the one of the bind.
- A unix socket given to `Listener` falls under the same rule, because nothing says who can open it: a systemd socket unit makes one for every user unless `SocketMode` is set. `Unix` sets the mode itself, so it needs no token.
- The SDK refuses a request that arrives on a loopback address with another `Host` (`mcp/streamable.go:367`), which stops DNS rebinding. It does not check other addresses, so with `AllowNoToken` the proxy has to.

## Readiness

`/ready` runs the server's own check. Anyone who reaches the port can call it, and a check usually asks the upstream, so:

- one check runs at a time, and its result is used for 1 second;
- a check has 5 seconds, and it goes on when the client that started it leaves, because its result is for the others too. After that `/ready` answers 503 until the check returns;
- the error is logged and never sent, and a panic counts as an error.

## Unix socket

- The mode of the file is the access control, so no token is required. The socket is bound in a new directory with mode 0700, gets mode 0600, and is then renamed to its path. Setting the umask instead would change it for the whole process, and with it the files and directories other goroutines create.
- A path that holds anything but a socket is refused, a symbolic link included.
- A socket is replaced only if nobody listens on it. A dial has to be refused, or to find that the file has gone meanwhile; a dial that succeeds or fails in another way is an error.
- On return the file is removed only if it is still the one this process made. That happens before the listener closes, because another process does not take the path of a socket that still answers.
- The path has a limit of 103 bytes on macOS and 107 on Linux and Windows. The temporary path has to fit too. It adds up to 15 bytes to the path of the directory.
- Windows has no file modes. The socket is bound at its path, without the temporary one, and the ACL of the directory protects it.

## Not included

- TLS. A reverse proxy does that.
- OAuth, and more than one token.
- The SDK's stateless mode. No server uses it.
- Signal handling.
- A minimum length for the token. The server checks its own settings.
- More routes, or another path for the endpoint. One path for every server keeps client settings alike. jev-mcp and agy-mcp answer on every path today, so their clients have to move to `/mcp`.
- Socket activation beyond `Listener`.

## Limits

- A line that is no message breaks a stdio session while stdin stays open. If the only handlers still running then are for notifications or for calls that were cancelled, `Stdio` waits for them until a stop.
- A client that sends `subscriptions/listen` in a session of an older protocol keeps a POST open, so the drain runs to its limit.
- A stop does not close the HTTP sessions, because the SDK's handler has no exported method for it. In a program that goes on running they stay until `SessionTimeout`, or for good when that is off. When the drain has run out, handlers can still be running as well.
- A readiness check that never returns leaves `/ready` at 503 until the process restarts.
- A proxy on the same machine has to send a loopback `Host`, or the SDK answers 403 and logs nothing.
- Without a token every user of the machine can call the tools on a loopback port. `Unix` keeps them out.
- A listening process whose queue of connections is full refuses a dial on macOS, so its socket looks abandoned. Two processes that start in the same instant can both take the path. A process that dies while it starts can leave a directory with a name that begins with `.s`. The kernel knows the socket under its temporary path, so tools such as `lsof` show that one.
