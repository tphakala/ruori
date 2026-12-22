# envconfig

Design note for `github.com/tphakala/ruori/envconfig`. The tests pin the rules below.

## Purpose

solidserver-mcp, centreon-mcp-go, panos-mcp-go, agy-mcp and jev-mcp each parse their environment by hand, and the copies differ. Two of them read `_FILE` secrets, one trimming all white space around the content and the other one trailing newline. Some trim values, some do not. They stop at the first bad variable, and most repeat the bad value in the error. `envconfig` is one reader for all of them. Each server keeps its own variable names.

## Load

`Load(getenv, read)` calls `read` with an `*Env`. A reader returns the value, or the default when the variable is unset or bad, and records the problem. `Load` returns every problem at once, in the order they were found and each distinct one once, so an operator fixes one failed start instead of one per variable.

- A list that restricts access is nil when it is bad, and nil usually means no restriction. A caller that forgets the error would run open. `Load` returns the error itself instead of keeping it behind an `Err` method, so errcheck reports a caller that drops it.
- A problem recorded after `Load` has returned would be lost, so every method of a kept or zero `Env` panics.
- `getenv` is a parameter: a server passes `os.Getenv` and a test passes a map lookup, which leaves its tests free to run in parallel.
- Because `os.Getenv` cannot tell unset from empty, the two are the same everywhere.
- A call that can never work (an empty integer range, no allowed value, an empty `want`, a nil parser) panics before the variable is looked up, so the first test finds it whatever the environment holds.

## Errors

No error holds a value, a path or the content of a file, in its text or in its chain. The variable is not always the one that was meant: a key pasted into a path variable comes back in the text of `*fs.PathError` (tphakala/panos-mcp-go#158), and `strconv`, `time.ParseDuration`, `net/netip` and `slog.Level` all quote their input. So the rule covers every variable, not only the ones a server calls secret.

- `Error` has a `Name` and a `Reason`, and no `Unwrap`. Its text is `NAME: reason`, without a package prefix, because an operator reads it.
- The error of a parser is dropped. The caller passes `want`, a fixed phrase that describes a good value.
- A parser that panics counts as one that failed. A `Must` function puts its input in the panic. The cost is that a bug in a parser shows as a bad value.
- An error about a list names the entry by its position.
- A file error keeps the cause inside the `*fs.PathError`, such as `no such file or directory`, and drops the path.

| Reader | Text after `NAME: ` |
|---|---|
| `Bool`, `OptionalBool` | `want true or false` |
| `Int` | `want an integer from 1 to 65535`, or `want an integer of at least 0` when the upper bound is `math.MaxInt` |
| `Duration` | `want a duration such as 30s or 5m, at least 1s` |
| `OneOf` | `want one of stdio, http` |
| `Parse` | `want` and the caller's phrase |
| `List`, `ParseList` | `entry 2 is empty`, and for `ParseList` also `entry 2: want` and the caller's phrase |
| `Secret`, `Token` | `set together with X_FILE, want only one of them`; `the value is blank`; `the file is blank`; `the value starts with a byte order mark, want UTF-8 without one`; `the file starts with a byte order mark, want UTF-8 without one`; `the path is blank`; `the path holds a ".." element`; `cannot read the file: CAUSE`; `the file is larger than 1 MiB` |
| `Token` | `the value holds a control character`; `the file holds a control character` |
| `Require` | `required`, or `required, or set A or B` |
| `Reject` | the caller's reason |

A problem with a secret file is reported under the `_FILE` name.

## Values

Every value but a secret is trimmed with `strings.TrimSpace`, so one that holds only white space counts as unset. Defaults are returned unchecked, which lets a server use a port of 0 for "not set" next to a range of 1 to 65535.

- `OptionalBool` returns nil for a flag that is unset or bad, the form `policy.ResolveAccess` takes. `IsSet` with `Bool` would turn a bad value into a flag nobody set.
- `Duration` has a floor and no ceiling, and the floor is inclusive: "above zero" is a floor of a millisecond or a second. A bare number other than 0 is an error, because its unit would be a guess.
- `OneOf` compares case. A server that accepts `INFO` as a log level uses `Parse` with the `UnmarshalText` method of `slog.Level`.
- `Parse` covers what has no reader of its own: a float, a percentage, an address, an access level (`policy.ParseAccess`).
- Lists are strict. An empty entry, a trailing comma included, is an error, because skipping it would hide a typo in a list that restricts access.

## Secrets

`Secret(name)` reads `NAME`, or the file whose path `NAME_FILE` holds.

- Setting both is an error, even when one is blank. solidserver-mcp and centreon-mcp-go let the file win. An operator who then rotates the inline value sees no effect and no message. `policy.ResolveAccess` also refuses a contradiction instead of ranking its two sides.
- One trailing LF or CRLF is dropped from either source, and nothing else, because a password can start or end with a space.
- A value, file or path that is set but blank is an error. Reading it as unset would start a server without the credential, and an HTTP server without a token may serve anyone.
- A value or file that starts with a byte order mark, of UTF-8 or UTF-16, is an error. Some Windows editors and shells write one. Kept, it would become part of the credential, and the only sign would be a failed login later. It is not dropped, because the rest of a UTF-16 file would still be wrong.
- A path with a `..` element is an error. gosec wants the path to go through `filepath.Clean`, which resolves `link/..` as text, so with a symlink the cleaned path can name another file.
- The read stops after 1 MiB, so a path such as `/dev/zero` cannot fill the memory. There is no check for a regular file, so a pipe such as `/dev/fd/63` works.
- "" without an error means neither is set. `Require("X", "X_FILE")` turns that into an error, and adds no second error when the file was set but could not be read.

`Token(name)` is `Secret` for a credential that travels in an HTTP header. It also trims the space, tab, CR and LF characters around the value and rejects an ASCII control character other than tab, which net/http refuses to send (`net/http/transport.go:600`) and to accept (`net/http/server.go:1078`, both Go 1.27.5). A password stays with `Secret`.

## Names

- `First(name, aliases...)` returns the first name that is set. It composes with the readers other than `Secret` and `Token`, so an error names the variable that supplied the value, and the server can log which one it was.
- `Reject` records a problem the server finds itself: two settings that conflict, or a removed variable that is still set (`if e.IsSet("OLD") { e.Reject("OLD", "no longer supported, use NEW") }`).

## Not included

- Struct tags. Reflection would move the names and ranges into strings the compiler does not check, and a server has one `Load` call.
- `.env` files. The process manager or the MCP client sets the environment.
- A string type that hides a secret when printed. It protects only what is printed through that type, not a copy or an unexported field, and every client library needs the plain string. A server redacts its own config type when it logs it.
- Detecting misspelled variable names.

## Limits

- A blank or empty list that restricts access reads as unset, so it restricts nothing. A server that cannot run without the list calls `Require`.
- `First` does not look at `_FILE` variables: with only `OLD_FILE` set, `Secret(First("NEW", "OLD"))` returns "" and no error. It also does not report that a second name is set.
- A `want`, a `Reject` reason and the allowed values of `OneOf` are printed as they were passed, so they must be fixed text.
- A parser that logs its input is outside the package's control.
- Opening a named pipe that has no writer blocks.
- A secret path with a `..` element is refused, a harmless `../token` included.
- File permissions are not checked. Container platforms mount secrets with modes a server does not choose.
- `Env` is not safe for concurrent use.
