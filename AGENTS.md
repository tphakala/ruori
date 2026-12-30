# ruori

Shared Go library for Model Context Protocol servers built on `github.com/modelcontextprotocol/go-sdk`. The plan, package list, release order and decisions live in `docs/plan.md`. Read it before changing anything.

## Conventions

- Module path `github.com/tphakala/ruori`. One module, small independent packages. `rules/` is the exception: a nested lint-only module holding the ruleguard matchers, joined to the root by an untracked `go.work` (`task work`, or `go work init . ./rules`) that only the root lint needs. Run `cd rules && go mod tidy` there.
- Dependencies: the standard library and go-sdk only, with one exception: `policy/confirm.go` imports `github.com/google/jsonschema-go`, which go-sdk requires itself. A new dependency needs an explicit decision recorded in `docs/plan.md`.
- `go.mod` names the Go minor only (`go 1.27`) and has no `toolchain` line.
- golangci-lint v2.16.0 or newer. Fix lint findings in the code; do not suppress them.
- Every exported behavior has a test that pins it. Security-relevant behavior (the fence, the policy registrar, redaction) gets an adversarial test as well.
- Public text (code, comments, docs, commit messages, issues, pull requests, release notes) describes the code and refers only to public repositories.
- ruori supports only the go-sdk version `go.mod` requires, and Dependabot bumps it with the other modules. A comment or doc that cites go-sdk code names the version it was checked against (`go-sdk v1.9.1 mcp/server.go:450`).
- Never import `github.com/google/jsonschema-go` in another file, or any other module at all, tests included. The depguard rules `deps` and `deps-confirm` check it.
- Helpers taking `testing.TB` name the parameter `tb` (thelper).
- Tests never dereference a nil pointer on purpose, not even under `recover`: on Windows that fault can crash the runtime instead of panicking (tphakala/ruori#21). A test that needs a method to panic calls `panic`.

## Commands

The machine limits (`-p 4`, `--concurrency 4`) keep a local run from using every core.

```sh
go work init . ./rules   # once, when go.work is missing; the root lint needs it
go build ./...
GOARCH=amd64 go vet ./... && GOARCH=arm64 go vet ./...
go test -p 4 -race -shuffle=on -count=1 ./...
golangci-lint config verify
golangci-lint run --concurrency 4
go mod tidy -diff && go mod verify
(cd rules && go vet -tags ruleguard ./... && golangci-lint run --concurrency 4)
(cd rules && go mod tidy -diff && go mod verify)
(cd rules && GOLANGCI_LINT_REQUIRED=1 go test -count=1 ./rulestest/)
```

`task check` covers the same checks. The ruleguard probe test requires that the first `golangci-lint` on PATH is exactly the version in `.golangci-version` (`task tools` installs it); the lint run itself accepts v2.16.0 or newer.
