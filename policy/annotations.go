package policy

import "github.com/modelcontextprotocol/go-sdk/mcp"

// The presets set OpenWorldHint to true, because a tool that talks to an
// external system is an open-world tool. For a tool that works on local state
// only, set it to new(false) on the result. The hint describes what the tool
// talks to, not where it writes: a tool that writes a local file but reads from
// an external system keeps it true.

// AnnotateRead returns annotations for a [Read] tool: ReadOnlyHint true,
// DestructiveHint unset, with title as the title. Every call returns a new
// value.
func AnnotateRead(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:         title,
		ReadOnlyHint:  true,
		OpenWorldHint: new(true),
	}
}

// AnnotateCreate returns annotations for a [Write] tool that only adds
// things: DestructiveHint false and IdempotentHint false. DestructiveHint false
// means the tool performs only additive updates (go-sdk v1.9.1
// mcp/protocol.go:2066-2067), so a tool that appends, such as one that adds a
// comment or a list entry, fits. For one whose repeat with the same arguments
// has no further effect use [AnnotateIdempotentCreate]. A tool that removes or
// overwrites data needs [AnnotateUpdate], [AnnotateNonIdempotentUpdate] or
// [AnnotateDelete], which set DestructiveHint true; the destructive-name rule of
// package mcptest flags a tool named like delete_x whose DestructiveHint is not
// true. Every call returns a new value.
func AnnotateCreate(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:           title,
		DestructiveHint: new(false),
		OpenWorldHint:   new(true),
	}
}

// AnnotateIdempotentCreate returns annotations for a [Write] tool that adds
// without removing or replacing anything, and whose repeat with the same
// arguments leaves things as they were: DestructiveHint false and
// IdempotentHint true. An example is a tool that writes a downloaded file to a
// directory the operator configured, where the same bytes written again change
// nothing. A tool that may replace a file with different content is not
// additive and needs [AnnotateUpdate]. It fits [Write] and a [Custom] class on
// Write, also one that requires [NonDestructive], [Idempotent] or [OpenWorld];
// an operator can turn such a class off separately. The destructive-name rule
// applies as for [AnnotateCreate]. Every call returns a new value.
func AnnotateIdempotentCreate(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:           title,
		DestructiveHint: new(false),
		IdempotentHint:  true,
		OpenWorldHint:   new(true),
	}
}

// AnnotateUpdate returns annotations for a tool that sets existing things to a
// given state, so a repeat with the same arguments has no further effect:
// DestructiveHint true and IdempotentHint true. It fits [Write] and, because
// [Check] looks at the hints only, [Delete] as well. Every call returns a new
// value.
func AnnotateUpdate(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:           title,
		DestructiveHint: new(true),
		IdempotentHint:  true,
		OpenWorldHint:   new(true),
	}
}

// AnnotateNonIdempotentUpdate returns annotations for a tool that changes
// existing things so that a repeat has a further effect or fails, such as a
// workflow transition, an increment or a move: DestructiveHint true and
// IdempotentHint false. It fits [Write] and [Delete] like [AnnotateUpdate].
// The destructive-warning rule of package mcptest asks a destructive tool's
// description for a warning word. Every call returns a new value.
func AnnotateNonIdempotentUpdate(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:           title,
		DestructiveHint: new(true),
		OpenWorldHint:   new(true),
	}
}

// AnnotateDelete returns annotations for a [Delete] tool: DestructiveHint true
// and IdempotentHint true. Every call returns a new value.
func AnnotateDelete(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:           title,
		DestructiveHint: new(true),
		IdempotentHint:  true,
		OpenWorldHint:   new(true),
	}
}
