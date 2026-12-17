module github.com/tphakala/ruori/rules

go 1.27

// This lint-only module keeps the ruleguard DSL out of ruori's own go.mod.
// The matchers carry the ruleguard build tag, so no ruori package imports them.
require github.com/quasilyte/go-ruleguard/dsl v0.3.23
