# ruori

Shared Go library for Model Context Protocol servers built on `github.com/modelcontextprotocol/go-sdk`. The plan, package list, release order and decisions live in `docs/plan.md`. Read it before changing anything.

## Conventions

- Module path `github.com/tphakala/ruori`. One module, small independent packages.
- Dependencies: the standard library and go-sdk only. A new dependency needs an explicit decision recorded in `docs/plan.md`.
- `go.mod` names the Go minor only (`go 1.27`) and has no `toolchain` line.
- golangci-lint v2.16.0 or newer. Fix lint findings in the code; do not suppress them.
- Every exported behavior has a test that pins it. Security-relevant behavior (the fence, the policy registrar, redaction) gets an adversarial test as well.
- Public text (code, comments, docs, commit messages, issues, pull requests, release notes) describes the code and refers only to public repositories.
