# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Repository scaffold: lint configuration, CI, Taskfile.
- `fence`: one untrusted-data fence for tool and resource output. A compact `json.Marshal` body, so data cannot forge the closing tag; a one-line note per server; result helpers that emit no `structuredContent`; errors that never carry the data's text; and the server-instructions sentence.
- `mcptest`: an in-memory client session helper (`Connect`, `ListTools`) and a tool-quality linter (`Lint`, `AssertTools`). It checks annotations, titles, descriptions, destructive warnings, schema property descriptions and the `enum=` leak. Options cover the title field, a read tool's `DestructiveHint`, description length and depth, warning wording, output schemas, sibling references, an exact expected tool set, and custom per-tool and set-level checks.
- `policy`: built-in tool classes `Read`, `Write` and `Delete`, plus `Custom` for server-defined classes on those bases, each with an annotation check (`Check`). Annotation presets `AnnotateRead`, `AnnotateCreate`, `AnnotateUpdate` and `AnnotateDelete`. Access levels `read`, `write` and `full`, and `ResolveAccess` for a legacy read-only flag. `Policy` with classes, toolsets, and allow and deny lists, and its validation. `Registrar` and `AddTool` check every tool at registration; `Finish` validates the policy against the full tool set; `Exposed`, `Hidden` and `IsExposed` report the result before a server exists; and `Install` adds only the allowed tools to each server, so disallowed tools are absent from `tools/list`. Registration panics on programmer errors (a class and annotation mismatch, a duplicate name, missing annotations).

[Unreleased]: https://github.com/tphakala/ruori/commits/main
