// Package toolname holds the rule for MCP tool names, so that the packages
// that validate or lint names share one definition.
package toolname

import (
	"errors"
	"fmt"
	"strings"
)

// MaxLen is the longest tool name in bytes.
const MaxLen = 128

// IsRune reports whether r can be part of a tool name: an ASCII letter or
// digit, "_", "-" or ".". It mirrors validToolNameRune in go-sdk v1.9.1
// (mcp/tool.go:287-292).
func IsRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
		r == '_' || r == '-' || r == '.'
}

// Check reports why name is not a valid tool name: it must be 1 to [MaxLen]
// bytes of [IsRune] runes. It mirrors validateToolName in go-sdk v1.9.1
// (mcp/tool.go:261-285), which only logs an invalid name; Check is the strict
// form. The error names each invalid rune once, quoted, not the whole name.
func Check(name string) error {
	if name == "" {
		return errors.New("tool name is empty")
	}
	if len(name) > MaxLen {
		return fmt.Errorf("tool name is %d bytes, over the limit of %d", len(name), MaxLen)
	}
	var bad []string
	seen := map[rune]bool{}
	for _, r := range name {
		if !IsRune(r) && !seen[r] {
			seen[r] = true
			bad = append(bad, fmt.Sprintf("%q", string(r)))
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("tool name contains invalid characters: %s", strings.Join(bad, ", "))
	}
	return nil
}
