# mcptest

Design note for `github.com/tphakala/ruori/mcptest`. It is reviewed before the code is written; the tests pin the rules below.

## Purpose

An MCP client chooses tools from their names, titles, descriptions and annotations. Each server in the family carries its own test that checks those fields, and the copies disagree on details. `mcptest` is one linter with the details turned into options, plus two helpers to read the tools a server lists over a real in-memory session.

- `Connect(tb, s)` connects a client to `s` over an in-memory transport and returns the session. Both sessions close in `tb.Cleanup`; a connect error is `tb.Fatalf`.
- `ListTools(tb, s)` returns every listed tool, following pagination, and closes its sessions before it returns.
- `Lint(tools, opts...)` returns every finding for a tool list. It does not need a server, so a test can lint a literal list.
- `AssertTools(tb, s, opts...)` lists the tools and reports each finding with `tb.Errorf`, so one run shows every defect.

## Findings

A `Finding` has a `Tool` (empty for a set-level finding), a `Rule` and a `Message`. `Lint` sorts findings by tool, then rule, then message, so the output is the same for the same tool set in any order. `Finding.String()` is `tool: rule: message`, or `rule: message` for a set-level finding.

## Rules and defaults

Normalization for title and description comparisons: lowercase, replace `_`, `-` and `.` with spaces, then collapse whitespace. So `List VLANs.` equals `list_vlans`.

| Rule | Default behavior |
|---|---|
| `no-tools` | An empty list gives one set-level finding, unless `ExpectTools` was given an empty set. |
| `annotations` | Nil annotations are a finding. The spec defaults then apply (`destructiveHint` and `openWorldHint` default to true, go-sdk v1.8.0 `mcp/protocol.go:1970-1984`), so a client treats the tool as an open-world destructive write. The hint rules are skipped for that tool. |
| `title` | A title is required, in `Tool.Title` or `Annotations.Title` (`TitleIn` narrows that). A title that equals the name after normalization is a finding. With nil annotations and `TitleIn(TitleAnnotations)` the result is a title finding, never a nil dereference. |
| `description` | Non-empty, at least 40 runes after trimming, and not equal after normalization to the name or either title. A description that restates the name or a title gets that finding only, not also a length finding. |
| `hints` | `OpenWorldHint` must be set. A tool with `ReadOnlyHint` false must set `DestructiveHint`. A read tool with `DestructiveHint` true is a finding. |
| `destructive-name` | A tool with annotations whose `DestructiveHint` is unset or false must not have a name that, lowercased with `-` and `.` read as `_`, starts with a destructive prefix. The defaults are `delete_`, `remove_`, `purge_`, `drop_`, `reset_`, `destroy_`, `erase_`, `wipe_`, `truncate_` and `revoke_`. A read-only tool named `delete_x` is a finding too, because its name contradicts its hints. Nil annotations are skipped (the `annotations` rule reports them). |
| `destructive-warning` | A non-read tool with `DestructiveHint` true must name the danger in its description: the lowercased description, with whitespace collapsed, must contain at least one word from every group, starting a word (at the start, or after a rune that is not a letter, a digit, a hyphen (`-`, U+2010, U+2011, U+FE63, U+FF0D) or a format character such as the soft hyphen), so `non-destructive` does not count as `destructive` and `permanently` counts as `permanent`. En and em dashes separate words. A match preceded by `not`, `no`, `never`, `non` or a word ending in `n't` within the two words before it does not count, and the window stops at a word ending in `.`, `,`, `;`, `:`, `!` or `?`. The default is one group: `destructive`, `cannot be undone`, `irreversible`, `permanent`. |
| `input-schema` | The schema must exist, and every property must have a non-empty `description`, at every depth. |
| `output-schema` | When a schema is present, the properties at the top level must have descriptions. Presence follows `OutputSchema`. |
| `enum-leak` | The marshaled input or output schema must not contain `enum=`, which is how a description that lists the enum values by hand leaks into a schema. |
| `sibling-mention` | Off by default. |
| `expected-tools` | Only with `ExpectTools`. |

The output default is the top level because servers that wrap generated types have nested output properties they do not write descriptions for. The input default is every depth because input fields are what a model has to fill in.

## Options

| Option | Reproduces |
|---|---|
| `MinDescriptionLength(n)` | A different length floor. solidserver-mcp uses 200 (`tools/quality_test.go`). |
| `DestructiveWarning(groups...)` | A different warning rule. solidserver-mcp needs `destructive`, plus either `cannot be undone` or `permanent`, which is two groups: `DestructiveWarning([]string{"destructive"}, []string{"cannot be undone", "permanent"})`. With no groups the rule is off. `DefaultDestructiveWarning()` returns a copy of the default for a caller that wants to extend it. |
| `DestructiveNamePrefixes(prefixes...)` | Different name prefixes for the `destructive-name` rule. The prefixes are lowercased and read `-` and `.` as `_`, like the name. With no prefixes the rule is off. `DefaultDestructiveNamePrefixes()` returns a copy of the defaults for a caller that wants to extend them. |
| `TitleIn(r)` | Servers that keep the title in `Tool.Title` (`TitleTool`) or in `Annotations.Title` (`TitleAnnotations`). The default accepts either. |
| `ReadDestructiveHint(r)` | How a read tool sets `DestructiveHint`: any value but true (`HintAny`, the default), left unset (`HintUnset`) or explicitly false (`HintFalse`). The sibling servers differ here (see `docs/plan.md`). |
| `OutputSchema(r)` | Whether a tool must (`SchemaRequired`), may (`SchemaOptional`, the default) or must not (`SchemaForbidden`) have an output schema. `SchemaForbidden` fits a server whose tools are all fenced (see `docs/design/fence.md`). |
| `InputDescriptions(d)`, `OutputDescriptions(d)` | How deep property descriptions are required: `DescriptionsOff`, `DescriptionsTopLevel` (the root object's properties only) or `DescriptionsAll`. Defaults: input all, output top level. |
| `RequireSiblingMention()` | solidserver-mcp's rule that each description names a sibling tool to use instead. |
| `ExpectTools(want)` | An exact tool set: one finding per missing name, per unexpected name and per hint that differs from the expected annotations. A nil value for a name means presence only. |
| `ExpectNames(names...)` | An exact tool set by name, for example the names a registrar exposes: `ExpectTools` with a nil value for every name. `ExpectNames` and `ExpectTools` replace each other, and the last one wins. |
| `Check(rule, fn)` | A per-tool house rule (a suffix marker, a ban on dashes in descriptions, a property every tool must have). A non-nil error is a finding under the given rule name. |
| `CheckSet(rule, fn)` | A set-level house rule, such as a minimum tool count. A non-nil error is a finding with an empty `Tool`. |

Option constructors panic on an out-of-range enum value, a negative length, an empty warning group or word, an empty name prefix, an empty rule name and a nil function. They are programmer errors in a test file.

Which sibling rules map where is a reading of those repositories' tests and is NOT MEASURED here, except for solidserver-mcp's, which this note was written against. The first adopter checks the mapping by running `AssertTools` with the options its own test implies.

The default warning group will probably fail a server whose delete tools describe themselves as "deletes the host" without one of the default words, and another server's cancel tool (NOT MEASURED). Those servers opt out with `DestructiveWarning()` (no groups) or pass their own groups. The name rule opts out the same way with `DestructiveNamePrefixes()`.

## Schema walk

`Lint` marshals each schema and unmarshals it into `map[string]any`, so the walk sees the same shape whether the tool came from a server (`map[string]any` on the client side) or from a literal with `*jsonschema.Schema` values. It visits every node, the root included. At each node it reads `properties` (each value is a property that needs a description when the depth requires it), `items` (a schema or an array of schemas), `prefixItems` and `additionalProperties` (when it is an object), and recurses into all of them. `$ref`, `$defs`, `allOf`, `anyOf` and `oneOf` are not followed. Messages name the path, for example `filter.items.name` or `additionalProperties.label`.

## Sibling mentions

A description mentions another tool only as a whole word. The rune before the name must be absent or outside the tool-name runes (`A-Z`, `a-z`, `0-9`, `_`, `-`, `.`, from `validToolNameRune` in go-sdk v1.8.0 `mcp/tool.go:189-194`). The rune after it must be absent, outside that set, or a `.` that is not followed by a name rune, so a sentence-ending period still counts. So `agy_run` does not count as a mention inside `agy_run_sync`, and `see a.list.` mentions `a.list` while `see a.list.x` does not. The rule is skipped when only one tool is listed.

## Limits

- `ReadOnlyHint` and `IdempotentHint` are plain bools on `mcp.ToolAnnotations`, so unset and false cannot be told apart. `ExpectTools` compares them as bools; only `DestructiveHint` and `OpenWorldHint` can be unset.
- The name rule matches prefixes only. Camel case names (`deleteHost`) and namespaced names (`ipam_delete_host`) do not match the defaults; a server passes its own prefixes.
- The warning rule is a presence check with a two-word negation window, not a reading of the sentence. "Not only destructive" counts as negated, and a negator more than two words back, or before a comma, is missed.
- The output schema rule sees only the listed schema, not what a handler returns, so it cannot detect a handler that returns a non-nil output next to fenced text.
- `AssertTools` lints what the server lists. A server built with a policy that hides tools is linted on the exposed subset only; build it with a policy that exposes every tool (every class, custom ones included, every toolset, empty allow and deny lists), or lint the full registered set with `Lint`. `ExpectNames` checks the listed names against a given set.
- Tool names are not checked: go-sdk v1.8.0 only logs an invalid name at registration (`mcp/server.go:316-318`), and a name's style is a house rule (`Check`).
- Schemas are checked for descriptions and the `enum=` leak, not for validity.
