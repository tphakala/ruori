// Package policy decides which tools an MCP server exposes.
//
// A server registers every tool with a [Class] and annotations that fit it
// (see [Check]), under a [Policy] that names the enabled classes, toolsets and
// allow and deny lists. The annotation presets [AnnotateRead],
// [AnnotateCreate], [AnnotateUpdate] and [AnnotateDelete] build annotations
// that fit the classes, and [Access] maps a server's access setting onto the
// built-in classes.
//
// A [Registrar] holds no server. The sequence is [NewRegistrar], [AddTool] for
// every tool, [Registrar.Finish] (which validates the policy against the full
// tool set and returns every unknown name), then [Registrar.Exposed] and
// [Registrar.IsExposed] to build the server's instructions and prompt list,
// then [mcp.NewServer] and [Registrar.Install] for each server. Only exposed
// tools reach a server, and nothing does before Finish succeeded, so a hidden
// tool is unknown to every client. Every tool must go through [AddTool]: a
// tool added straight to a server bypasses the policy.
//
// The classes, the exposure decision and the reasons for both are in
// docs/design/policy.md.
package policy
