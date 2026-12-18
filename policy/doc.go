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
// tool is unknown to every client. Install also seals the server: a tool added
// to it some other way under a name the policy does not expose is neither
// listed nor callable, and a server that Install never saw is not covered. [Registrar.ClassOf] returns the class a
// tool was declared with, [Registrar.Tools] lists every registered tool for a
// test, and [Registrar.SchemaCache] is the cache to give a server built per
// request.
//
// [NewRegistrar] takes the fence.Fence of the server, and Install adds its
// middleware to every server, so the text of an error reaches the client inside
// the fence unless it is a fence.Refuse error, a fence marshal error or a bare
// protocol error, which are the server's own words, so a handler does not build
// one from upstream text.
//
// The classes, the exposure decision and the reasons for both are in
// docs/design/policy.md.
package policy
