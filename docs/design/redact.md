# redact

Design note for `github.com/tphakala/ruori/redact`. The tests pin the rules below.

## Purpose

An error of an HTTP client holds the URL of the request, and the URL can hold a password. An upstream repeats what it was sent. Three servers have an answer each, and each covers another part: solidserver-mcp replaces IP and MAC addresses in string attributes of its log, centreon-mcp-go maps an error to fixed text, and panos-mcp-go replaces the exact secrets of a call in the error of the device. `redact` is all three in one package:

- `Redactor.Redact` cleans a text. It is made to be the transform of a fence.
- `Redactor.ReplaceAttr` cleans what the handlers of `log/slog` write, except the names of groups.
- `Reason` describes an error without any text of its own.

`Reason` is the strongest of them, because it does not depend on finding anything. Use it for what a model or a user sees, and a `Redactor` for the log.

## Redactor

`New(secrets...)` replaces the secrets and the user info of URLs. `WithAddresses` returns a copy that also replaces addresses. That one is meant for logs: a model usually needs the addresses a tool returns.

- White space around a secret is ignored and a blank secret is skipped, because an optional setting is often empty. The base64 of a secret is also looked for with the white space, because a header holds the value that was sent.
- A short secret is replaced like any other, even if that shreds the text.
- Matches that overlap or touch become one placeholder, so a secret inside or across another leaves no rest behind.
- The placeholders are `[REDACTED]`, `[REDACTED_IP]`, `[REDACTED_MAC]` and `[REDACTED_EMAIL]`.
- A `Redactor` does not change and is safe for concurrent use. It keeps the secrets behind a function, because `fmt` prints the fields of a struct, unexported ones too, but only the address of a function.
- A nil or zero `Redactor` panics. One that is missing by mistake must not turn into no redaction.

### A second pass changes nothing

`Redact(Redact(s))` is `Redact(s)` for every text and every set of secrets. A fence needs that, because one text can pass through it more than once.

A placeholder in the text is never read or changed, also when a secret is a part of it, such as `REDACTED` or `[`. Every step looks only at the pieces between the placeholders and only puts new placeholders into them. So the second pass gets pieces of pieces that hold no match any more. Two placeholders cannot overlap, because `[` and `]` stand only at their ends.

The steps for URLs and for the port are the exception: they read across placeholders, and replace a `[REDACTED]` they find there by the same text. The later steps put no `@` and none of the characters that end an authority into the text.

IPv4, IPv6 and MAC addresses need to know what stands around them: `1.3.6.1.4.1.9` holds no address. They are read in one scan from the left that goes on behind each number or address it has read, and never starts in the middle of a word.

The time is linear in the length of the text for a given set of secrets.

### Forms of a secret

A secret is found as it is and in these forms, and in no other:

| Form | Where it comes from |
|---|---|
| JSON string, with `&`, `<` and `>` as they are or as `\u0026`, `\u003c` and `\u003e` | a request body, `json.Marshal`, `slog.JSONHandler` |
| JSON string with `\/` and with `&`, `<` and `>` as they are, also with `\u00e4` for `ä` | an answer of a PHP system |
| Go `%q` | the text of `*url.Error` and of other errors that quote their input |
| `url.QueryEscape` | a form body, a key in a query |
| `url.PathEscape`, and the path of `url.URL` | a URL built from parts |
| user info of `url.URL` | the same, for the text before the `@` |
| base64, both alphabets | a header with an encoded password, HTTP Basic authentication |
| HTML and XML escapes, with the names and numbers Go, PHP and XML libraries use for quotes | an error page, an XML API |
| U+FFFD for each invalid byte | `json.Marshal`, and with it the fence |

For a secret of letters and digits only, all but base64 are the secret itself.

HTTP Basic authentication encodes `user:password` as one text, and the base64 of a password is not a part of the base64 of the pair. Pass the pair as a secret of its own, but only when a password is set: `"" + ":" + ""` is a secret of one colon.

### User info of a URL

Everything between `//` and the last `@` of the authority is replaced, with or without a password, because a token is often the user name. `http.Client` masks only the password, and only in its own errors.

- The authority ends at `/`, `\`, `?`, `#`, a space, an ASCII control character, `"`, `<`, `>` or a backquote. So the `@` in a path or a query of `https://host:8080/users/a@b` stays, and so does one in the next value of a JSON text.
- A generated password can hold a raw `/`, `\`, `?` or `#`, which ends the authority in front of the `@`. It is recognized when what follows the last `@` of the authority, or all of it without one, cannot be a host and a port: what follows the first `:` outside `[...]` is not empty and no number. A user name that is an email address is covered in the same way. Then everything up to the last `@` before a space, a control character, `"`, `<`, `>` or a backquote is replaced. A broken URL of that kind with an `@` in its query loses more than its user info.
- In a URL that `url.Parse` could not read, nothing tells where the user info ends: a `/`, `#`, `@` or space in the password can be what it failed on, and it cuts the URL at a `#`. So in its error, `parse "postgres://...": reason`, everything behind the `//` is replaced, unless the URL has no `@` and starts with a host, with or without a port. The scheme and the reason stay. When more than white space, quotes and a scheme stands in front of the `//`, that goes too. The reason `invalid port "..." after host` quotes the start of the password again, so what stands between those quotes is replaced too. Both are also found in JSON, where the quotes are escaped, up to three levels deep.
- The slashes can be written as `\/\/`, as PHP does in JSON. More than two are read over, because `net/http` quotes a URL without a host, such as `https:///user:password@host`, in its error.
- An escape of JSON such as `\u0026` for `&` does not end the authority.
- A scheme is not needed.

### Addresses

| Kind | Found | Left alone |
|---|---|---|
| IPv4 | next to a port, a prefix length, a range, `_`, the end of a sentence, or a DNS name (`192.0.2.1.example.com`); with leading zeros | five or more numbers with dots (an OID), a number above 255, one with a letter in front (`v1.2.3.4`) |
| IPv6 | what `netip.ParseAddr` accepts, with brackets, a zone, an embedded IPv4 address, a port or a colon behind it | a name such as `std::dec`, a time of day |
| MAC | six to eight pairs with `:` or `-`, three groups of four with `.` | a longer run with `:`, such as a certificate fingerprint; twelve digits without separators |
| Email | any letters, with `+` and `.` in front of the `@` | a domain without a dot, a package version (`pkg@1.2.3`) |

- Loopback and unspecified addresses stay. They identify nobody, and a log needs them.
- An escaped line break, tab or `\u003e` in front of an address is not a letter in front of it, so the text of a quoted answer is covered.
- A version of four numbers without a `v` is an IPv4 address. `a::b` is an IPv6 address.
- A zone and a prefix length stay in the text.
- An IPv6 address of all eight groups, or a MAC address of eight pairs, behind a label of hexadecimal digits and `:` reads as nine groups, so its last one stays.

Percent-encoded text, such as the query of the URL in the text of a `*url.Error`:

- `%` and two hexadecimal digits stand between words like punctuation, so `ip%3D%2710.0.0.1%27` holds an address.
- In an address `%3A` is read as `:` and `%40` as `@`, which is how `url.QueryEscape` writes them.
- When the two digits and what follows them read as an address, as in `%192.0.2.1`, that whole address is replaced. In front of `::` they are an escape.
- An escape in front of an email address can be replaced with it.
- Not found: an address that is encoded twice (`%253A`), one with other characters written as escapes (`%2E` for `.`), and an email address with an escape in its domain.

## With a fence

`fence.MustNew("inventory", "").WithTransform(secrets.Redact)` passes every string of a body through the `Redactor` before the escaping, object names and error text included. JSON inside a string is read too, wherever in the string it stands: the parts with an escape go through first, decoded, and then the string as a whole. That is one level deep, so the JSON forms of a secret matter there only for JSON nested deeper, and in the log. A server that cuts a text itself calls `f.Transform` on the whole text first. [fence.md](fence.md), "Transform", says what a fence does not pass to its transform, such as numbers and text the fence did not make.

## ReplaceAttr

`ReplaceAttr` goes into `slog.HandlerOptions`, for either handler of `log/slog`:

```go
slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{ReplaceAttr: secrets.ReplaceAttr})
```

The handlers call it for every attribute that is not a group, the message and the other built-in ones included, and `With` calls it for its attributes. It redacts the key and the value. It works on the values and not on the line the handler writes: in a line of JSON a secret can be split by an escape, and `\n10.0.0.1` has a letter in front of the address.

What the handlers write does not change apart from the redaction, with one exception below.

| Value | What the handler gets |
|---|---|
| string | the redacted string |
| number (a `slog.Level` too), bool, time, duration, nil, a nil pointer | the same value |
| `*slog.Source` | a redacted one, because the handlers look for the type |
| a byte slice that is no error and has no method for JSON or text | the same value, or a `[]byte` with the redacted bytes, which `JSONHandler` writes in base64 |
| anything else | a wrapper |

The wrapper has `MarshalJSON`, which writes what `JSONHandler` writes for the value (the text of an error that is no `json.Marshaler`, and otherwise its JSON with every string redacted), and `MarshalText`, which writes what `TextHandler` writes (`AppendText`, `MarshalText`, the bytes of a byte slice, or `%+v`).

- The value is rendered when a handler asks, and only in the way it asks.
- The value is behind a function, like the secrets, so a printer that uses reflection does not show it.
- `JSONHandler` writes `!ERROR:` and the text of the error for a value it cannot marshal, and both handlers write `!PANIC:` and the value of a panic. The wrapper makes the same texts itself, redacted.
- A string that changes inside a JSON value is written as `json.Marshal` writes it, so an `&` in it becomes `\u0026`. That is the same JSON value.
- The exception: a byte slice that is an error or a `json.Marshaler`, and has no method for text, is quoted by `TextHandler` only when its text needs quotes.
- Whatever reads the attribute after `ReplaceAttr` does not find the type of the value, and `errors.Is` does not match. So a server with a `ReplaceAttr` of its own calls this one last, on what its own would return.

The name of a group does not reach `ReplaceAttr`: the key of a `slog.Group`, the key of a value that resolves to a group, and the name given to `WithGroup`. A group name must be fixed text. A handler without a `ReplaceAttr` cannot use this.

`slog.SetDefault` with such a logger also sends what the `log` package prints through it.

## Reason

`Reason(err)` returns one of the texts below, the first that matches. It copies nothing out of `err`, so an error it does not know is `request failed`. It reads the `Op` of a `*net.OpError` or `*url.Error` to choose a text, and does not show it.

| Text | Error |
|---|---|
| `request cancelled` | `context.Canceled` |
| `host name not found` | `*net.DNSError` with `IsNotFound` |
| `DNS lookup failed` | any other `*net.DNSError`, a timeout included |
| `TLS certificate signed by an unknown authority` | `x509.UnknownAuthorityError` |
| `TLS certificate is for another host name` | `x509.HostnameError` |
| `TLS certificate expired or not valid yet` | `x509.CertificateInvalidError` with `x509.Expired` |
| `TLS certificate verification failed` | any other `*tls.CertificateVerificationError` |
| `the peer does not speak TLS` | `tls.RecordHeaderError`, and `http.ErrSchemeMismatch`, which `http.Client` returns instead when the peer answers with plain HTTP |
| `the peer refused the TLS connection` | a TLS alert, for example because it wants a client certificate |
| `request timed out` | a `net.Error` with `Timeout()`, `context.DeadlineExceeded`, a connection that timed out in the operating system |
| `connection refused` | the error number of the system |
| `connection reset` | the error number of the system |
| `host or network unreachable` | the error numbers of the system |
| `connection closed early` | `io.EOF`, `io.ErrUnexpectedEOF` |
| `invalid URL` | `*url.Error` of `url.Parse` |
| `network error` | any other `*url.Error` or `*net.OpError` |
| `request failed` | anything else |

- A server checks its own errors first, such as the status its API returned, and calls `Reason` for the rest.
- An error that holds a nil pointer is read with `fence.Inspectable`. A method of the chain that panics gives `request failed`.
- With TLS 1.3 a dial succeeds before the peer has checked the client certificate. A refusal comes with the first read.
- The error numbers of Windows are not the constants of package `syscall` with the same names. `internal/sockerr` holds them for this package and `serve`.

## Not included

- Patterns for secrets, such as "a long random word" or a field named `password`. They miss some and hit others, and a server knows its secrets.
- A way to add a secret later. A logger and a fence keep the `Redactor` they got, so a change would have to be safe for every running call. Make one for the call: `redact.New(in.Password).Redact(text)`.
- Placeholders of the server's choice.
- Host names and user names.

## Limits

- Only what goes through a `Redactor` is redacted. A panic, a direct write to stderr and a library with a logger of its own are not.
- A secret the server gets while it runs, such as a session token, is not known. Do not log it, or make a `Redactor` for it.
- A secret in two encodings at once, in hexadecimal, as the decimal bytes `%v` prints for a `[]byte`, in another case, with small letters in its percent escapes, or as a part of a longer base64 text is not found, for example in a `[]byte` field of a logged struct or of fenced data, which JSON writes in base64.
- A part of a secret is not found. Cut a text after the redaction, not before (with a fence, see above).
- Numbers are not looked at. A PIN logged as an integer is written.
- `user:password@host` without `//`, or in a URL that is itself escaped (`https%3A%2F%2F`), is not taken for a user info. Outside an error of `url.Parse`, neither is, or not as a whole, a password with a raw space, `"`, `<`, `>` or backquote, one whose part before the first `/`, `\`, `?` or `#` is empty or digits only (it reads as a port), and one with a raw `@` in front of such a character. A user name with a raw `/`, `\`, `?` or `#` hides the whole user info from this rule, as in `http://CORP\svc:password@proxy`. There only the secrets and, with addresses, the addresses are found.
- A secret that holds a placeholder is not found where the text holds it.
- The names of groups are not redacted (see "ReplaceAttr").
- Someone who can choose a text and see what comes back can test whether a guess is the secret. With a very short secret the gaps in an ordinary text give it away.
