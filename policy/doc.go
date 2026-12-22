// Package policy decides which tools an MCP server exposes.
//
// A server registers every tool with a [Class] and annotations that fit it
// (see [Check]), under a [Policy] that names the enabled classes, toolsets and
// allow and deny lists, and the classes whose tools ask the user before they
// run. A class made by [Custom] can require annotation hints
// of its tools. The annotation presets [AnnotateRead],
// [AnnotateCreate], [AnnotateIdempotentCreate], [AnnotateUpdate],
// [AnnotateNonIdempotentUpdate] and [AnnotateDelete] build annotations that fit
// the classes, and [Access] maps a server's access setting onto the
// built-in classes.
//
// A [Registrar] holds no server. The sequence is [NewRegistrar], [AddTool] for
// every tool, [Registrar.Use] for each call hook, [Registrar.Finish] (which
// validates the policy against the full tool set and returns every unknown
// name and every tool whose class disagrees with the policy's class of the same
// name), then [Registrar.Exposed] and [Registrar.IsExposed] to build the
// server's instructions and prompt list, then [mcp.NewServer] and
// [Registrar.Install] for each server. Only exposed
// tools reach a server, and nothing does before Finish succeeded, so a hidden
// tool is unknown to every client. Install also seals the server: a tool added
// to it some other way under a name the policy does not expose is neither
// listed nor callable, and a server that Install never saw is not covered. A
// call hook runs around every call to an exposed tool, inside the seal and the
// fence, with the tool's name and class. It can tell a failure of the handler,
// marked with a [*HandlerError], from an argument the SDK refused and from a call
// the user did not confirm, which matches [ErrNotConfirmed].
// [Registrar.ClassOf] returns the class
// a tool was declared with, [Registrar.Tools] lists every registered tool for a
// test, and [Registrar.SchemaCache] is the cache to give a server built per
// request.
//
// [NewRegistrar] takes the fence.Fence of the server, and Install adds its
// middleware to every server, so the text of an error reaches the client inside
// the fence unless it is a fence.Refuse or fence.RefuseWith refusal (whose
// detail is fenced), a fence marshal error or a bare protocol error, which are
// the server's own words, so a handler does not build one from upstream text.
// That covers an error a handler or a call hook returns.
//
// The classes, the exposure decision and the reasons for both are in
// docs/design/policy.md.
package policy
