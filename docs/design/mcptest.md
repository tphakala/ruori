# mcptest

Design note for `github.com/tphakala/ruori/mcptest`. It is reviewed before the code is written; the tests pin the rules below.

## Purpose

An MCP client chooses tools from their names, titles, descriptions and annotations. Each server in the family carries its own test that checks those fields, and the copies disagree on details. `mcptest` is one linter with the details turned into options, two helpers to read the tools a server lists over a real in-memory session, and a golden-file assertion that pins the whole tool surface.

- `Connect(tb, s)` connects a client to `s` over an in-memory transport and returns the session. Both sessions close in `tb.Cleanup`; a connect error is `tb.Fatalf`.
- `ConnectClient(tb, s, client, opts)` is `Connect` with a client the test made, for a test that needs an elicitation or sampling handler, roots or client middleware. `opts` are the go-sdk session options and can set a protocol version. The helper has no options of its own.
- `ListTools(tb, s)` returns every listed tool, following pagination, and closes its sessions before it returns.
- `Lint(tools, opts...)` returns every finding for a tool list. It does not need a server, so a test can lint a literal list.
- `AssertTools(tb, s, opts...)` lists the tools and reports each finding with `tb.Errorf`, so one run shows every defect.
- `AssertGolden(tb, tools, path, opts...)` compares a tool list with a golden JSON file (see Golden file below).
- `SchemaProperties(schema, depth)` yields every property location the description rules visit, with its JSON Pointer, for a `Check` house rule (see Schema walk).

## Findings

A `Finding` has a `Tool` (empty for a set-level finding), a `Rule` and a `Message`. `Lint` sorts findings by tool, then rule, then message, so the output is the same for the same tool set in any order. `Finding.String()` is `tool: rule: message`, or `rule: message` for a set-level finding.

## Rules and defaults

Normalization for title and description comparisons: lowercase, replace `_`, `-` and `.` with spaces, then collapse whitespace. So `List VLANs.` equals `list_vlans`.

| Rule | Default behavior |
|---|---|
| `no-tools` | An empty list gives one set-level finding, unless `ExpectTools` was given an empty set. |
| `annotations` | Nil annotations are a finding. The spec defaults then apply (`destructiveHint` and `openWorldHint` default to true, go-sdk v1.9.1 `mcp/protocol.go:2071-2085`), so a client treats the tool as an open-world destructive write. The hint rules are skipped for that tool. |
| `title` | A title is required, in `Tool.Title` or `Annotations.Title` (`TitleIn` narrows that). A title that equals the name after normalization is a finding. With nil annotations and `TitleIn(TitleAnnotations)` the result is a title finding, never a nil dereference. |
| `description` | Non-empty, at least 40 runes after trimming, and not equal after normalization to the name or either title. A description that restates the name or a title gets that finding only, not also a length finding. |
| `hints` | `OpenWorldHint` must be set. A tool with `ReadOnlyHint` false must set `DestructiveHint`. A read tool with `DestructiveHint` true is a finding. |
| `destructive-name` | A tool with annotations whose `DestructiveHint` is unset or false must not have a name that, lowercased with `-` and `.` read as `_`, starts with a destructive prefix. The defaults are `delete_`, `remove_`, `purge_`, `drop_`, `reset_`, `destroy_`, `erase_`, `wipe_`, `truncate_` and `revoke_`. A read-only tool named `delete_x` is a finding too, because its name contradicts its hints. Nil annotations are skipped (the `annotations` rule reports them). |
| `destructive-warning` | A non-read tool with `DestructiveHint` true must name the danger in its description: the lowercased description, with whitespace collapsed, must contain at least one word from every group, starting a word (at the start, or after a rune that is not a letter, a digit, a hyphen (`-`, U+2010, U+2011, U+FE63, U+FF0D) or a format character such as the soft hyphen), so `non-destructive` does not count as `destructive` and `permanently` counts as `permanent`. En and em dashes separate words. A match preceded by `not`, `no`, `never`, `non` or a word ending in `n't` within the two words before it does not count, and the window stops at a word ending in `.`, `,`, `;`, `:`, `!` or `?`. The default is one group: `destructive`, `cannot be undone`, `irreversible`, `permanent`. |
| `input-schema` | The schema must exist, and every property the schema walk reaches must be described (see Schema walk). |
| `open-input` | Every object value of the input schema must say what happens to a property it does not list (see Open input objects). |
| `output-schema` | When a schema is present, the properties of the root value must be described (see Schema walk). Presence follows `OutputSchema`. |
| `enum-leak` | The marshaled input or output schema must not contain `enum=`, which is how a description that lists the enum values by hand leaks into a schema. |
| `sibling-mention` | Off by default. |
| `expected-tools` | Only with `ExpectTools`. |

The output default is the top level because servers that wrap generated types have nested output properties they do not write descriptions for. The input default is `DescriptionsAll` because input fields are what a model has to fill in.

## Options

| Option | Reproduces |
|---|---|
| `MinDescriptionLength(n)` | A different length floor. solidserver-mcp uses 200 (`tools/quality_test.go`). |
| `DestructiveWarning(groups...)` | A different warning rule. solidserver-mcp needs `destructive`, plus either `cannot be undone` or `permanent`, which is two groups: `DestructiveWarning([]string{"destructive"}, []string{"cannot be undone", "permanent"})`. With no groups the rule is off. `DefaultDestructiveWarning()` returns a copy of the default for a caller that wants to extend it. |
| `DestructiveNamePrefixes(prefixes...)` | Different name prefixes for the `destructive-name` rule. The prefixes are lowercased and read `-` and `.` as `_`, like the name. With no prefixes the rule is off. `DefaultDestructiveNamePrefixes()` returns a copy of the defaults for a caller that wants to extend them. |
| `TitleIn(r)` | Servers that keep the title in `Tool.Title` (`TitleTool`) or in `Annotations.Title` (`TitleAnnotations`). The default accepts either. |
| `ReadDestructiveHint(r)` | How a read tool sets `DestructiveHint`: any value but true (`HintAny`, the default), left unset (`HintUnset`) or explicitly false (`HintFalse`). The sibling servers differ here (see `docs/plan.md`). |
| `OutputSchema(r)` | Whether a tool must (`SchemaRequired`), may (`SchemaOptional`, the default) or must not (`SchemaForbidden`) have an output schema. `SchemaForbidden` fits a server whose tools are all fenced (see `docs/design/fence.md`). |
| `InputDescriptions(d)`, `OutputDescriptions(d)` | How deep property descriptions are required: `DescriptionsOff`, `DescriptionsTopLevel` (the properties of the root value, see Schema walk) or `DescriptionsAll`. Defaults: input all, output top level. |
| `RequireSiblingMention()` | solidserver-mcp's rule that each description names a sibling tool to use instead. |
| `ExpectTools(want)` | An exact tool set: one finding per missing name, per unexpected name and per hint that differs from the expected annotations. A nil value for a name means presence only. |
| `ExpectNames(names...)` | An exact tool set by name, for example the names a registrar exposes: `ExpectTools` with a nil value for every name. `ExpectNames` and `ExpectTools` replace each other, and the last one wins. |
| `Check(rule, fn)` | A per-tool house rule (a suffix marker, a ban on dashes in descriptions, a property every tool must have). A non-nil error is a finding under the given rule name. `SchemaProperties` walks a schema's properties for such a rule. |
| `CheckSet(rule, fn)` | A set-level house rule, such as a minimum tool count. A non-nil error is a finding with an empty `Tool`. |

Option constructors panic on an out-of-range enum value, a negative length, an empty warning group or word, an empty name prefix, an empty rule name and a nil function. They are programmer errors in a test file.

Which sibling rules map where is a reading of those repositories' tests and is NOT MEASURED here, except for solidserver-mcp's, which this note was written against. The first adopter checks the mapping by running `AssertTools` with the options its own test implies.

The default warning group will probably fail a server whose delete tools describe themselves as "deletes the host" without one of the default words, and another server's cancel tool (NOT MEASURED). Those servers opt out with `DestructiveWarning()` (no groups) or pass their own groups. The name rule opts out the same way with `DestructiveNamePrefixes()`.

## Schema walk

`Lint` marshals each schema and unmarshals it into `map[string]any`, so the walk sees the same shape whether the tool came from a server (`map[string]any` on the client side) or from a literal with `*jsonschema.Schema` values. A property is a value of a `properties` object. A union branch, an `additionalProperties` schema or a definition is not itself a property and needs no description.

The walk enters these keywords and no others. In place, applying to the same value as the node: `allOf`, `anyOf`, `oneOf`, `then`, `else`, `dependentSchemas` and `dependencies` (its schema values; a string array is skipped). As children: `items` (a schema or an array of schemas), `prefixItems`, `additionalItems`, `contains`, `unevaluatedItems`, `patternProperties`, `additionalProperties`, `unevaluatedProperties`, `contentSchema`, `$defs`, `definitions` and every property value. These shape values a model fills in. A boolean subschema has nothing to enter. The walk does not enter `not` (what a value must not be), `if` (a condition; `then` and `else` hold the shapes) or `propertyNames` (constraints on key strings), and it never reads `const`, `enum`, `default` or `examples` as a schema.

A node and the subschemas reachable from it through in-place keywords form a group: they all describe one value. A property is described when it, or a property of the same name in another member of its group, has a non-empty `description`. So `"then": {"properties": {"count": {"minimum": 2}}}` needs no description when the root describes `count`, and a `oneOf` branch that restates the discriminator inherits the root's description. Groups do not cross a child keyword: a root `name` does not describe `/properties/filter/properties/name`. The `false` schema forbids a property, so it never needs a description. The `true` schema cannot carry one; `{"description": "..."}` accepts the same values.

`$ref` is not followed. Each definition under `$defs` or `definitions` is walked once where it is defined, so a definition used from several places gives one finding per undescribed property, a recursive definition cannot loop, and an unused definition is checked too. A property that is only `{"$ref": ...}` needs its own `description`, which draft 2020-12 allows next to `$ref`; it says what that use means, which a definition's description cannot.

`DescriptionsAll` checks every property the walk reaches. `DescriptionsTopLevel` checks the root's group: the root's `properties` and those of subschemas that apply to the root value in place, so a root union is checked. It does not enter children or `$defs`.

Messages name the property by its JSON Pointer (RFC 6901) from the schema root, for example `/properties/filter/items/properties/name` or `/$defs/Address/properties/street`. A `~` in a key is written `~0` and a `/` is written `~1`, so the pointer is unambiguous for any property name, definition name or `patternProperties` pattern. `SchemaProperties(schema, depth)` yields the same property locations with their pointers in a fixed order: for each group, its members' properties (members in walk order, properties sorted by name), then the groups below it. It does not say which ones need a description.

Schemas go-sdk generates from Go types inline shared types, so their properties sit only under `properties`, `items` and `additionalProperties` (jsonschema-go v0.4.3, the version go-sdk v1.9.1 requires). The other keywords come from hand-written schemas and from tools other servers list.

## Open input objects

A schema that lists properties and says nothing about others accepts any name. go-sdk then passes the call on, and a property that the handler's input type has no place for is lost when the arguments are decoded. So a model that invents `dry_run` on a delete tool gets a real delete, and one that misspells a filter deletes, or lists, without the filter. The `open-input` rule asks every tool to decide, read tools too.

A value passes when a schema of its in-place group (see Schema walk) has `additionalProperties` or `unevaluatedProperties`, whatever its value. `true`, or a schema, says that the tool reads other names. So the rule needs no option. JSON `null` does not count, because it is no schema.

- The root always needs it. The arguments of a call are an object, so `{"type": "object"}` on a tool without parameters drops an invented argument in the same way.
- Below the root, only a value whose group has `properties` needs it. A field that takes anything, `{}` or `{"type": "object"}`, is left alone.
- A group with a `$ref`, `$dynamicRef` or `$recursiveRef` is left alone, because the walk does not follow it. A definition is checked where it is defined.
- `InputDescriptions` does not change the rule: it reads the whole input schema at every depth. Output schemas are not checked.

`false` refuses the other names. Three things decide whether it does what the author wants:

- `additionalProperties` knows only the `properties` and `patternProperties` next to it. Next to an `anyOf` whose branches list properties, `false` refuses those properties too. `unevaluatedProperties` knows the ones of the branches, so it is the keyword for such a schema.
- Two schemas can both have to hold for one nested object, for example one under `properties` and one under a `then`. `false` in one of them refuses a name that only the other one lists.
- go-sdk checks the arguments of a tool added with `mcp.AddTool`, which `policy.AddTool` uses. A handler added with `Server.AddTool` checks them itself (go-sdk v1.9.1 `mcp/server.go:329-330`). Without that, `false` is only a hint to the client.

The message names the value by its JSON Pointer, `"/properties/filter/items"`, or as `the input schema` for the root, whose pointer is empty.

The schema go-sdk derives from a struct type sets `additionalProperties` to false at every level, and the one for a map type gives the schema of the values, so neither has a finding. For an input of type `any` it is `{"type": "object"}`. That handler gets every name, so the tool brings a schema of its own with `"additionalProperties": true`.

## Sibling mentions

A description mentions another tool only as a whole word. The rune before the name must be absent or outside the tool-name runes (`A-Z`, `a-z`, `0-9`, `_`, `-`, `.`, from `validToolNameRune` in go-sdk v1.9.1 `mcp/tool.go:287-292`). The rune after it must be absent, outside that set, or a `.` that is not followed by a name rune, so a sentence-ending period still counts. So `agy_run` does not count as a mention inside `agy_run_sync`, and `see a.list.` mentions `a.list` while `see a.list.x` does not. The rule is skipped when only one tool is listed.

## Golden file

A linter checks rules; it does not notice that a description changed or a hint flipped. `AssertGolden(tb, tools, path, opts...)` renders a tool list in a fixed JSON form and compares it with the file at `path`, so a change to what a client sees shows in the diff of a pull request. It takes `[]*mcp.Tool`, so `AssertGolden(t, mcptest.ListTools(t, s), "testdata/tools.golden.json")` pins the listed tools and `AssertGolden(t, tools, path)` over `policy.Registrar.Tools` pins every registered tool, hidden ones included.

The form is a JSON array sorted by name. Each element has these keys in this order, all always present except `description` under `GoldenOmitDescription`:

```json
{
  "name": "alpha",
  "title": "Alpha",
  "description": "...",
  "annotations": {
    "title": "",
    "readOnlyHint": true,
    "destructiveHint": null,
    "idempotentHint": false,
    "openWorldHint": false
  },
  "inputSchema": { },
  "outputSchema": null
}
```

- `title` is `Tool.Title` and `annotations.title` is `Annotations.Title`; both are shown because the lint rule accepts either. `annotations` is `null` when the tool has none.
- `destructiveHint` and `openWorldHint` are `null` when unset, because a client reads unset as true and false is a different statement. `readOnlyHint` and `idempotentHint` are plain bools in the SDK, so they are always `true` or `false`.
- Schemas go through `json.Marshal` and `json.Unmarshal` into generic values, the normalization the schema walk uses (without the object check), so a literal map, a `json.RawMessage` and a `*jsonschema.Schema` give the same text as the map a client decodes, and map keys come out sorted. An absent output schema is `null`. A non-object schema is recorded, not rejected; judging a schema is the linter's job.
- The tool description is in the file by default, because it is the text a model reads most. `GoldenOmitDescription()` leaves out the tool description only; property descriptions inside the schemas stay.
- `_meta` and icons are left out: `_meta` holds arbitrary values (a build id there would churn the file) and icons are display data, often large data URIs.
- The file has two-space indentation, LF line endings and one trailing newline. `SetEscapeHTML(false)` keeps `<`, `>` and `&` readable. The fence rule against that setting (`docs/plan.md`, `fence`) does not apply: the fence output is read by a model, this file by people in a diff.
- The form is written by an explicit struct, not by marshaling `mcp.Tool`, so a field the SDK adds cannot change the file. Two tools with the same name stop the test, because the order would then depend on the input.

**Update switch.** Update mode is on when the `MCPTEST_UPDATE_GOLDEN` environment variable parses as true with `strconv.ParseBool` (`1`, `t`, `true` and so on); empty or false compares; any other value stops the test with `Fatalf` naming the variable. `GoldenUpdate(b)` replaces the variable both ways (true updates, false compares), so a test with its own `-update` flag passes it as `GoldenUpdate(*update)`, and a test that must not depend on the shell passes `GoldenUpdate(false)`. The library registers no flag, which would panic in a program that has one with the same name (`flag.Var` panics on a redefined flag, `flag/flag.go:1024`, Go 1.27.5). The variable is read on every call, so changing it reruns a cached `go test` result (checked with Go 1.27.5: a second identical run was served from the cache, a run with the variable set was not). In update mode the helper creates missing directories, writes the file, logs its path and the test passes. So do not export the variable in CI: every golden test would pass while rewriting files.

**Failure output.** A missing file is one `tb.Errorf` that says how to write it; a missing file is never a pass and never created without the switch. A mismatch is one `tb.Errorf` with the file line and tool where the first difference is, then the lines between the first and last differing line (`- ` from the file, `+ ` from the tools) with three lines of context, at most 40 lines per side, and how to update. The diff trims the common head and tail, so it is exact for one localized change and still points at the first change otherwise; it has no diff dependency. The header names the tool that holds the first differing line, in the file and in the tools: one name when they agree, both when a tool was inserted, removed or renamed. A tool added or removed at the end of the list first differs at the closing line of the tool before it, so the header names that tool. Setup errors (a schema that does not marshal, a duplicate name, a bad variable, a read or write error other than a missing file) are `tb.Fatalf` with the prefix `mcptest: golden:`.

**Windows.** The file is read with CRLF replaced by LF before the comparison, so a checkout with `core.autocrlf=true` still matches; the rendered JSON never holds a raw CR, because `encoding/json` writes it as `\r` inside strings. The helper always writes LF. A consumer that wants the file kept LF adds `*.golden.json text eol=lf` to `.gitattributes`.

## Limits

- `ReadOnlyHint` and `IdempotentHint` are plain bools on `mcp.ToolAnnotations`, so unset and false cannot be told apart. `ExpectTools` compares them as bools; only `DestructiveHint` and `OpenWorldHint` can be unset.
- The name rule matches prefixes only. Camel case names (`deleteHost`) and namespaced names (`ipam_delete_host`) do not match the defaults; a server passes its own prefixes.
- The warning rule is a presence check with a two-word negation window, not a reading of the sentence. "Not only destructive" counts as negated, and a negator more than two words back, or before a comma, is missed.
- The output schema rule sees only the listed schema, not what a handler returns, so it cannot detect a handler that returns a non-nil output next to fenced text.
- `AssertTools` lints what the server lists. A server built with a policy that hides tools is linted on the exposed subset only; build it with a policy that exposes every tool (every class, custom ones included, every toolset, empty allow and deny lists), or lint the full registered set with `Lint`. `ExpectNames` checks the listed names against a given set.
- Tool names are not checked: go-sdk v1.9.1 only logs an invalid name at registration (`mcp/server.go:339-341`), and a name's style is a house rule (`Check`).
- Schemas are checked for descriptions, the `enum=` leak and open input objects, not for validity.
- The `open-input` rule reads each in-place group by itself. A schema that only narrows an object described elsewhere, in `contains` or under a property in a `then` or `allOf` branch, is a finding too; `"additionalProperties": true` answers it and changes nothing. A definition that an `allOf` combines with others and that the combining schema closes with `unevaluatedProperties` is a finding that cannot be answered that way, because `true` in the definition would undo the closing. Such a tool filters the result of `Lint`.
- In a group whose branches differ, one branch that says it is enough for the rule.
- `$ref` is not followed (see Schema walk). A property that only references a definition needs its own description, and at `DescriptionsTopLevel` a root whose properties come only through `$ref`, such as a `oneOf` of `$ref` branches, checks nothing; `DescriptionsAll` checks the definitions.
- A group member that reuses a property name with a different meaning inherits the other member's description.
- A golden of `ListTools` output sees only the tools the server lists, so a policy that hides tools hides them from the file too; pin `policy.Registrar.Tools` to cover them.
- `_meta` and icons are not in the golden file.
- Numbers in schemas are float64 after normalization, so an integer beyond 2^53 loses precision and `1.0` reads as `1`.
- A change to the golden form in a ruori release rewrites every consumer's file on its next update, and the release notes call it out.
- Two tests that write the same path in update mode race.
