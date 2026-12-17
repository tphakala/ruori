// Package policy decides which tools an MCP server exposes.
//
// A server registers every tool with a [Class] and annotations that fit it
// (see [Check]), under a [Policy] that names the enabled classes, toolsets and
// allow and deny lists. The annotation presets [AnnotateRead],
// [AnnotateCreate], [AnnotateUpdate] and [AnnotateDelete] build annotations
// that fit the classes, and [Access] maps a server's access setting onto the
// built-in classes.
//
// The classes, the exposure decision and the reasons for both are in
// docs/design/policy.md.
package policy
