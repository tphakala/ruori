// Package depguard imports a module outside the allow list of the strict
// depguard rule deps in .golangci.yaml. It sits under testdata so `./...`
// never builds or lints it; rules/rulestest/rules_test.go points golangci-lint
// at it with only depguard enabled and checks the finding against the want
// annotation.
package depguard

import "github.com/quasilyte/go-ruleguard/dsl" // want "is not allowed from list 'deps'"

var _ dsl.Matcher
