package mcptest_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/mcptest"
)

// goldenOn runs mcptest.AssertGolden against f on its own goroutine, so a
// Fatalf ends only that goroutine.
func goldenOn(f *fakeTB, tools []*mcp.Tool, path string, opts ...mcptest.GoldenOption) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		mcptest.AssertGolden(f, tools, path, opts...)
	}()
	<-done
}

// goldenTool returns a minimal tool with a one-property object schema.
func goldenTool(name string) *mcp.Tool {
	return &mcp.Tool{
		Name:        name,
		Description: "Tool " + name + ".",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"id": map[string]any{"type": "string", "description": "Identifier of " + name + "."},
		}},
	}
}

// pingGolden is the golden file of one tool, ping, with a minimal schema.
const pingGolden = `[
  {
    "name": "ping",
    "title": "",
    "description": "Pings.",
    "annotations": null,
    "inputSchema": {
      "type": "object"
    },
    "outputSchema": null
  }
]
`

// toolsNamed returns goldenTool for each name.
func toolsNamed(names ...string) []*mcp.Tool {
	out := make([]*mcp.Tool, 0, len(names))
	for _, n := range names {
		out = append(out, goldenTool(n))
	}
	return out
}

// surfaceTools returns a list that is neither sorted nor reverse sorted by
// name and exercises every part of the golden form.
func surfaceTools() []*mcp.Tool {
	return []*mcp.Tool{
		{
			Name:        "list_zones",
			Title:       "List zones",
			Description: "Lists the DNS zones the caller can read.",
			Annotations: &mcp.ToolAnnotations{
				ReadOnlyHint: true, DestructiveHint: new(false), IdempotentHint: true, OpenWorldHint: new(true),
			},
			Meta:  mcp.Meta{"build": "abc123"},
			Icons: []mcp.Icon{{Source: "data:image/png;base64,AAAA"}},
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{
				"view": map[string]any{"type": "string", "description": "Which view to list."},
			}},
		},
		{
			Name:        "zone_info",
			Description: "Returns <records> & more for one zone.",
			InputSchema: json.RawMessage(`{"type":  "object", "required": ["name"],
				"properties": {"name": {"type": "string", "maxLength": 255, "description": "Zone name."},
				"ttl": {"type": "integer", "minimum": 1.0}}}`),
		},
		{
			Name:        "create_zone",
			Description: "Creates a zone.",
			Annotations: &mcp.ToolAnnotations{Title: "Create zone"},
			InputSchema: map[string]any{"type": "object"},
			OutputSchema: map[string]any{"type": "object", "properties": map[string]any{
				"id": map[string]any{"type": "string", "description": "New zone id."},
			}},
		},
	}
}

func TestAssertGoldenMatchesFile(t *testing.T) {
	const path = "testdata/tools.golden.json"
	tools := surfaceTools()
	mcptest.AssertGolden(t, tools, path)

	slices.Reverse(tools)
	mcptest.AssertGolden(t, tools, path)
}

func TestAssertGoldenTracksAddedAndRemovedTools(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "dir", "tools.golden.json")
	a, b, c := goldenTool("a"), goldenTool("b"), goldenTool("c")
	update, compare := mcptest.GoldenUpdate(true), mcptest.GoldenUpdate(false)

	mcptest.AssertGolden(t, []*mcp.Tool{a, b}, path, update)

	rec := &recorder{TB: t}
	mcptest.AssertGolden(rec, []*mcp.Tool{b, a}, path, compare)
	if len(rec.errs) != 0 {
		t.Fatalf("reordered tools did not match the file they were written to: %q", rec.errs)
	}

	mcptest.AssertGolden(t, []*mcp.Tool{a, b, c}, path, update)
	mcptest.AssertGolden(rec, []*mcp.Tool{a, b, c}, path, compare)
	if len(rec.errs) != 0 {
		t.Fatalf("tools did not match the file they were written to: %q", rec.errs)
	}

	mcptest.AssertGolden(rec, []*mcp.Tool{a, b}, path, compare)
	if len(rec.errs) != 1 || !hasLine(rec.errs[0], "- ", `"name": "c"`) {
		t.Fatalf("removing tool c gave %q, want one error with a removed line naming c", rec.errs)
	}

	rec.errs = nil
	mcptest.AssertGolden(t, []*mcp.Tool{a, c}, path, update)
	mcptest.AssertGolden(rec, []*mcp.Tool{a, c}, path, compare)
	if len(rec.errs) != 0 {
		t.Fatalf("tools did not match the file rewritten for them: %q", rec.errs)
	}
}

func TestAssertGoldenReportsMismatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tools.golden.json")
	tools := surfaceTools()
	mcptest.AssertGolden(t, tools, path, mcptest.GoldenUpdate(true))
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	tools[0].Annotations.DestructiveHint = new(true)
	rec := &recorder{TB: t}
	mcptest.AssertGolden(rec, tools, path, mcptest.GoldenUpdate(false))

	if len(rec.errs) != 1 {
		t.Fatalf("Errorf called %d times, want 1: %q", len(rec.errs), rec.errs)
	}
	msg := rec.errs[0]
	for _, want := range []string{path, `tool "list_zones"`, "mcptest.GoldenUpdate, or pass GoldenUpdate(true) for one run"} {
		if !strings.Contains(msg, want) {
			t.Errorf("report lacks %q:\n%s", want, msg)
		}
	}
	if !hasLine(msg, "- ", `"destructiveHint": false`) || !hasLine(msg, "+ ", `"destructiveHint": true`) {
		t.Errorf("report lacks the changed hint lines:\n%s", msg)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, before) {
		t.Fatalf("a mismatch rewrote the file:\n%s", after)
	}
}

func TestAssertGoldenBoundsTheDiff(t *testing.T) {
	// Each of the 30 properties takes four lines, and only its description
	// line differs, so the region between the first and the last difference
	// is 29*4+1 = 117 lines on each side; 40 of them are shown.
	const props, perProp, shown = 30, 4, 40
	build := func(description string) []*mcp.Tool {
		properties := map[string]any{}
		for i := range props {
			properties[fmt.Sprintf("p%02d", i)] = map[string]any{"type": "string", "description": description}
		}
		return []*mcp.Tool{{Name: "a", InputSchema: map[string]any{"type": "object", "properties": properties}}}
	}
	path := filepath.Join(t.TempDir(), "tools.golden.json")
	mcptest.AssertGolden(t, build("old"), path, mcptest.GoldenUpdate(true))

	rec := &recorder{TB: t}
	mcptest.AssertGolden(rec, build("new"), path, mcptest.GoldenUpdate(false))
	if len(rec.errs) != 1 {
		t.Fatalf("Errorf called %d times, want 1: %q", len(rec.errs), rec.errs)
	}
	more := fmt.Sprintf("... %d more lines", (props-1)*perProp+1-shown)
	for _, prefix := range []string{"- ", "+ "} {
		n := 0
		for line := range strings.SplitSeq(rec.errs[0], "\n") {
			if strings.HasPrefix(line, prefix) {
				n++
			}
		}
		if n != shown+1 {
			t.Errorf("%q lines = %d, want %d shown lines and the marker", prefix, n, shown)
		}
		if !hasLine(rec.errs[0], prefix, more) {
			t.Errorf("report lacks the %q line %q:\n%s", prefix, more, rec.errs[0])
		}
	}
}

func TestAssertGoldenMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tools.golden.json")
	rec := &recorder{TB: t}
	mcptest.AssertGolden(rec, []*mcp.Tool{goldenTool("a")}, path, mcptest.GoldenUpdate(false))

	if len(rec.errs) != 1 || !strings.Contains(rec.errs[0], path) || !strings.Contains(rec.errs[0], "does not exist") {
		t.Fatalf("Errorf calls = %q, want one naming the path and %q", rec.errs, "does not exist")
	}
	if !strings.Contains(rec.errs[0], "pass GoldenUpdate(true) for one run") {
		t.Fatalf("Errorf = %q, want it to say how to write the file with the option", rec.errs[0])
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Stat after a failed compare = %v, want the file to stay absent", err)
	}
}

func TestAssertGoldenUpdateSwitch(t *testing.T) {
	tools := []*mcp.Tool{goldenTool("a")}

	t.Run("true writes a missing file", func(t *testing.T) {
		t.Setenv("MCPTEST_UPDATE_GOLDEN", "1")
		path := filepath.Join(t.TempDir(), "tools.golden.json")
		rec := &recorder{TB: t}
		mcptest.AssertGolden(rec, tools, path)
		if len(rec.errs) != 0 {
			t.Fatalf("update mode reported %q", rec.errs)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("update mode did not write the file: %v", err)
		}
	})

	t.Run("false compares and names the variable", func(t *testing.T) {
		t.Setenv("MCPTEST_UPDATE_GOLDEN", "false")
		path := filepath.Join(t.TempDir(), "tools.golden.json")
		rec := &recorder{TB: t}
		mcptest.AssertGolden(rec, tools, path)
		if len(rec.errs) != 1 || !strings.Contains(rec.errs[0], "MCPTEST_UPDATE_GOLDEN=1") {
			t.Fatalf("Errorf calls = %q, want one naming MCPTEST_UPDATE_GOLDEN=1", rec.errs)
		}
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Stat = %v, want the file to stay absent", err)
		}
	})

	t.Run("the option wins over the variable", func(t *testing.T) {
		t.Setenv("MCPTEST_UPDATE_GOLDEN", "1")
		path := filepath.Join(t.TempDir(), "tools.golden.json")
		rec := &recorder{TB: t}
		mcptest.AssertGolden(rec, tools, path, mcptest.GoldenUpdate(false))
		if len(rec.errs) != 1 || !strings.Contains(rec.errs[0], "does not exist") {
			t.Fatalf("Errorf calls = %q, want the missing file reported", rec.errs)
		}
	})

	for _, value := range []string{"false", "maybe"} {
		t.Run("the option true wins over the value "+value, func(t *testing.T) {
			t.Setenv("MCPTEST_UPDATE_GOLDEN", value)
			path := filepath.Join(t.TempDir(), "tools.golden.json")
			f := &fakeTB{TB: t}
			goldenOn(f, tools, path, mcptest.GoldenUpdate(true))
			if f.fatal != "" {
				t.Fatalf("Fatalf = %q, want the option to decide without reading the variable", f.fatal)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("GoldenUpdate(true) did not write the file: %v", err)
			}
		})
	}

	t.Run("an unparsable value stops the test", func(t *testing.T) {
		t.Setenv("MCPTEST_UPDATE_GOLDEN", "maybe")
		f := &fakeTB{TB: t}
		goldenOn(f, tools, filepath.Join(t.TempDir(), "tools.golden.json"))
		if !strings.Contains(f.fatal, "MCPTEST_UPDATE_GOLDEN") || !strings.Contains(f.fatal, `"maybe"`) {
			t.Fatalf("Fatalf = %q, want it to name the variable and the value", f.fatal)
		}
	})
}

func TestAssertGoldenOmitDescription(t *testing.T) {
	const toolText, propText = "Tool level text.", "Property level text."
	tools := []*mcp.Tool{{
		Name:        "a",
		Description: toolText,
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"id": map[string]any{"type": "string", "description": propText},
		}},
	}}
	path := filepath.Join(t.TempDir(), "tools.golden.json")
	mcptest.AssertGolden(t, tools, path, mcptest.GoldenOmitDescription(), mcptest.GoldenUpdate(true))

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), toolText) {
		t.Errorf("the tool description is in the file:\n%s", got)
	}
	if !strings.Contains(string(got), propText) {
		t.Errorf("the property description is not in the file:\n%s", got)
	}

	rec := &recorder{TB: t}
	mcptest.AssertGolden(rec, tools, path, mcptest.GoldenUpdate(false))
	if len(rec.errs) != 1 {
		t.Fatalf("comparing with the description against a file without it gave %q, want one error", rec.errs)
	}
}

func TestAssertGoldenNamesTheToolAtTheDifference(t *testing.T) {
	ping := &mcp.Tool{Name: "ping", Description: "Pings.", InputSchema: map[string]any{"type": "object"}}
	tests := []struct {
		name     string
		file     []string // tool names written to the file; ignored when fileText is set
		fileText string
		tools    []*mcp.Tool
		want     string
	}{
		{"inserted in the middle", []string{"a", "c"}, "", toolsNamed("a", "b", "c"), `, tool "c" in the file, "b" in the tools @@`},
		{"first tool removed", []string{"a", "b"}, "", toolsNamed("b"), `, tool "a" in the file, "b" in the tools @@`},
		{"renamed", []string{"a"}, "", toolsNamed("x"), `, tool "a" in the file, "x" in the tools @@`},
		{"added at the end", []string{"a"}, "", toolsNamed("a", "b"), `, tool "a" @@`},
		{"file lacks the final newline", nil, strings.TrimSuffix(pingGolden, "\n"), []*mcp.Tool{ping}, `, tool "ping" @@`},
		{"empty file", nil, "\n", []*mcp.Tool{ping}, `@@ line 1 @@`},
		{"file cut before the first name", nil, "[\n  {\n", []*mcp.Tool{ping}, `@@ line 3, tool "ping" @@`},
		{"file ends with a blank line", nil, pingGolden + "\n", []*mcp.Tool{ping}, `, tool "ping" @@`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "tools.golden.json")
			if tt.fileText != "" {
				if err := os.WriteFile(path, []byte(tt.fileText), 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				mcptest.AssertGolden(t, toolsNamed(tt.file...), path, mcptest.GoldenUpdate(true))
			}
			rec := &recorder{TB: t}
			mcptest.AssertGolden(rec, tt.tools, path, mcptest.GoldenUpdate(false))
			if len(rec.errs) != 1 {
				t.Fatalf("Errorf called %d times, want 1: %q", len(rec.errs), rec.errs)
			}
			var header string
			for line := range strings.SplitSeq(rec.errs[0], "\n") {
				if strings.HasPrefix(line, "@@ ") {
					header = line
					break
				}
			}
			if !strings.HasSuffix(header, tt.want) {
				t.Fatalf("diff header = %q, want it to end with %q", header, tt.want)
			}
		})
	}
}

func TestAssertGoldenReadsCRLFAsLF(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tools.golden.json")
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(pingGolden, "\n", "\r\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	tool := &mcp.Tool{Name: "ping", Description: "Pings.", InputSchema: map[string]any{"type": "object"}}
	rec := &recorder{TB: t}
	mcptest.AssertGolden(rec, []*mcp.Tool{tool}, path, mcptest.GoldenUpdate(false))
	if len(rec.errs) != 0 {
		t.Fatalf("a CRLF golden file did not match: %q", rec.errs)
	}
}

func TestAssertGoldenStopsOnBadInput(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name  string
		tools []*mcp.Tool
		path  string
		want  []string
	}{
		{
			name:  "duplicate name",
			tools: []*mcp.Tool{goldenTool("a"), goldenTool("a")},
			path:  filepath.Join(dir, "dup.golden.json"),
			want:  []string{`"a"`, "listed twice"},
		},
		{
			name: "schema that does not marshal",
			tools: []*mcp.Tool{{
				Name:        "bad",
				InputSchema: map[string]any{"f": func() {}},
			}},
			path: filepath.Join(dir, "bad.golden.json"),
			want: []string{`"bad"`, "input schema"},
		},
		{
			name:  "path is a directory",
			tools: []*mcp.Tool{goldenTool("a")},
			path:  dir,
			want:  []string{"mcptest: golden"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeTB{TB: t}
			goldenOn(f, tt.tools, tt.path, mcptest.GoldenUpdate(false))
			for _, want := range tt.want {
				if !strings.Contains(f.fatal, want) {
					t.Errorf("Fatalf = %q, want it to contain %q", f.fatal, want)
				}
			}
			if f.fatal == "" {
				t.Error("AssertGolden did not stop the test")
			}
		})
	}
}

// hasLine reports whether a line of msg starts with prefix and contains sub.
func hasLine(msg, prefix, sub string) bool {
	for line := range strings.SplitSeq(msg, "\n") {
		if strings.HasPrefix(line, prefix) && strings.Contains(line, sub) {
			return true
		}
	}
	return false
}
