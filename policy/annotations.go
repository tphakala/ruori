package policy

import "github.com/modelcontextprotocol/go-sdk/mcp"

// The presets set OpenWorldHint to true, because a tool that talks to an
// external system is an open-world tool. For a tool that works on local state
// only, set it to new(false) on the result.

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
// things: DestructiveHint false and IdempotentHint false. A tool that removes
// or overwrites data needs [AnnotateUpdate] or [AnnotateDelete], which set
// DestructiveHint true; the destructive-name rule of package mcptest flags a
// tool named like delete_x whose DestructiveHint is not true. Every call
// returns a new value.
func AnnotateCreate(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:           title,
		DestructiveHint: new(false),
		OpenWorldHint:   new(true),
	}
}

// AnnotateUpdate returns annotations for a tool that changes existing things:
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
