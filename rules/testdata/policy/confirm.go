// Package policy imports a module that neither strict depguard rule in
// .golangci.yaml allows, in two files: this one has the path of the file the
// rule deps leaves to the rule deps-confirm, and confirm_other.go is a file next
// to it, which deps still covers. Like testdata/depguard, only rules/rulestest
// lints it.
package policy

import "github.com/quasilyte/go-ruleguard/dsl" // want "is not allowed from list 'deps-confirm'"

var _ dsl.Matcher
