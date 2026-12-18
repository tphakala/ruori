# Contributing

Thanks for your interest. Bug reports and pull requests are welcome; for anything larger than a small fix, open an issue first so the approach can be agreed before the work is done.

## Before you open a pull request

Run the local gate and make sure it is green:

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

`task check` covers the same checks (the ruleguard probe test included), with the limits above already set (`-p 4`, `--concurrency 4`). CI covers them too, with the linter version in `.golangci-version`; the ruleguard probe test requires that the first `golangci-lint` on PATH is exactly that version.

The root lint run loads the ruleguard matchers through a Go workspace that joins the root and `rules/` modules. `go.work` is gitignored because module zips carry every tracked file. Create it once with `go work init . ./rules`, or let `task lint` or `task check` create it. Everything under `rules/` runs inside that module and needs no workspace.

Install the pinned tools with `task tools` if you do not have them.

## Guidelines

- Keep pull requests focused; one change per pull request.
- Every exported behavior needs a test that pins it. Add tests for new behaviour and for every bug fix. Before you push, break the line a new test pins and confirm the test fails; a test that cannot fail proves nothing.
- Fix lint findings in the code. Do not add a `//nolint` directive, and do not add an exclusion or disable a linter to get past a finding.
- New ruleguard matchers need a probe section (see the file comment in `rules/testdata/probe/probe.go`); `task rules` checks it.
- Note user-facing changes in `CHANGELOG.md` under **Unreleased**.
- Write commit messages as one imperative sentence that says what the change does, for example "Reject a duplicate tool name at registration". Dependabot prefixes its dependency bumps with `deps:` and its CI bumps with `ci:`.

## Reporting security issues

See [SECURITY.md](SECURITY.md). Do not open a public issue for a vulnerability.
