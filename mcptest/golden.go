package mcptest

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// updateGoldenEnv names the environment variable that switches [AssertGolden]
// to rewriting its file.
const updateGoldenEnv = "MCPTEST_UPDATE_GOLDEN"

const (
	goldenDirMode  fs.FileMode = 0o750
	goldenFileMode fs.FileMode = 0o600

	// diffContext is the number of unchanged lines shown around a difference,
	// and diffMaxLines the most lines shown on either side of it.
	diffContext  = 3
	diffMaxLines = 40
)

// GoldenOption changes how [AssertGolden] writes and compares a golden file.
type GoldenOption func(*goldenConfig)

type goldenConfig struct {
	omitDescription bool
	update          *bool
}

// GoldenOmitDescription leaves each tool's description out of the golden file.
// Property descriptions inside the schemas stay.
func GoldenOmitDescription() GoldenOption {
	return func(c *goldenConfig) { c.omitDescription = true }
}

// GoldenUpdate decides whether [AssertGolden] rewrites the file, in place of
// the MCPTEST_UPDATE_GOLDEN environment variable: true always rewrites, false
// always compares, whatever the variable says. A test that has its own update
// flag passes it here.
func GoldenUpdate(update bool) GoldenOption {
	return func(c *goldenConfig) { c.update = &update }
}

// goldenTool is the golden form of one tool. The field order is the key order
// in the file. Description is a pointer so that [GoldenOmitDescription] can
// leave the key out while an empty description still shows as "".
type goldenTool struct {
	Name         string             `json:"name"`
	Title        string             `json:"title"`
	Description  *string            `json:"description,omitempty"`
	Annotations  *goldenAnnotations `json:"annotations"`
	InputSchema  any                `json:"inputSchema"`
	OutputSchema any                `json:"outputSchema"`
}

// goldenAnnotations lists every hint. DestructiveHint and OpenWorldHint are
// pointers because unset (null) differs from false for a client.
type goldenAnnotations struct {
	Title           string `json:"title"`
	ReadOnlyHint    bool   `json:"readOnlyHint"`
	DestructiveHint *bool  `json:"destructiveHint"`
	IdempotentHint  bool   `json:"idempotentHint"`
	OpenWorldHint   *bool  `json:"openWorldHint"`
}

// AssertGolden compares a tool list with the golden file at path, so a change
// to what a client sees shows up in a diff.
//
// The golden form is a JSON array of tools sorted by name. Each tool has its
// name, title, description, annotations, input schema and output schema, in
// that order. Annotations list every hint; DestructiveHint and OpenWorldHint
// are null when unset, because a client treats unset as true. Annotations,
// and an absent output schema, are null. Schemas are normalized through JSON
// into generic values, so a map, a json.RawMessage and a *jsonschema.Schema
// render the same text and numbers are float64 (an integer beyond 2^53 loses
// precision). _meta and icons are left out. The file uses two-space
// indentation, LF line endings and one trailing newline, and CRLF in the
// file reads as LF.
//
// tools can come from [ListTools], which sees the listed tools only, or from
// policy.Registrar.Tools, which includes the tools a policy hides.
//
// When the MCPTEST_UPDATE_GOLDEN environment variable parses as true with
// [strconv.ParseBool] (for example 1), or [GoldenUpdate] is true,
// AssertGolden writes the file, creating missing directories, and the test
// passes; review the file's diff like code. Otherwise a missing file or a
// difference is reported with Errorf, with the first differing lines. A
// duplicate tool name, a schema that does not marshal, a value of
// MCPTEST_UPDATE_GOLDEN that is not a boolean and a file error other than a
// missing file stop the test with Fatalf.
//
// The rest is in docs/design/mcptest.md.
func AssertGolden(tb testing.TB, tools []*mcp.Tool, path string, opts ...GoldenOption) {
	tb.Helper()
	cfg := &goldenConfig{}
	for _, opt := range opts {
		opt(cfg)
	}
	got, err := renderGolden(tools, cfg.omitDescription)
	if err != nil {
		tb.Fatalf("mcptest: golden: %v", err)
	}
	update, err := cfg.updating()
	if err != nil {
		tb.Fatalf("mcptest: golden: %v", err)
	}
	path = filepath.Clean(path)
	if update {
		if err := os.MkdirAll(filepath.Dir(path), goldenDirMode); err != nil {
			tb.Fatalf("mcptest: golden: %v", err)
		}
		if err := os.WriteFile(path, got, goldenFileMode); err != nil {
			tb.Fatalf("mcptest: golden: %v", err)
		}
		tb.Logf("mcptest: wrote golden file %s", path)
		return
	}
	want, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		tb.Errorf("mcptest: golden file %s does not exist; %s to write it", path, cfg.hint())
		return
	case err != nil:
		tb.Fatalf("mcptest: golden: %v", err)
	}
	want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
	if !bytes.Equal(want, got) {
		tb.Errorf("mcptest: golden file %s does not match the tools (- file, + tools):\n%s%s to rewrite it, then review the diff",
			path, lineDiff(string(want), string(got)), cfg.hint())
	}
}

// hint says how to switch the test to update mode, in the terms the test
// uses: the environment variable, or the option it passes, which may hold a
// flag or a constant.
func (c *goldenConfig) hint() string {
	if c.update != nil {
		return "rerun it with the update switch the test passes to mcptest.GoldenUpdate, or pass GoldenUpdate(true) for one run"
	}
	return "run the test with " + updateGoldenEnv + "=1"
}

// updating reports whether to write the file: the option when given, else the
// environment variable, read on every call so the Go test cache sees it.
func (c *goldenConfig) updating() (bool, error) {
	if c.update != nil {
		return *c.update, nil
	}
	v := os.Getenv(updateGoldenEnv)
	if v == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s=%q is not a boolean", updateGoldenEnv, v)
	}
	return b, nil
}

// renderGolden returns the golden file bytes for tools: sorted by name, with
// a duplicate name an error because the order would depend on the input.
func renderGolden(tools []*mcp.Tool, omitDescription bool) ([]byte, error) {
	out := make([]goldenTool, 0, len(tools))
	for _, t := range tools {
		g := goldenTool{Name: t.Name, Title: t.Title}
		if !omitDescription {
			g.Description = &t.Description
		}
		if a := t.Annotations; a != nil {
			g.Annotations = &goldenAnnotations{
				Title: a.Title, ReadOnlyHint: a.ReadOnlyHint, DestructiveHint: a.DestructiveHint,
				IdempotentHint: a.IdempotentHint, OpenWorldHint: a.OpenWorldHint,
			}
		}
		var err error
		if g.InputSchema, err = jsonValue(t.InputSchema); err != nil {
			return nil, fmt.Errorf("tool %q: input schema: %w", t.Name, err)
		}
		if g.OutputSchema, err = jsonValue(t.OutputSchema); err != nil {
			return nil, fmt.Errorf("tool %q: output schema: %w", t.Name, err)
		}
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b goldenTool) int { return cmp.Compare(a.Name, b.Name) })
	for i := 1; i < len(out); i++ {
		if out[i].Name == out[i-1].Name {
			return nil, fmt.Errorf("tool %q is listed twice", out[i].Name)
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// jsonValue normalizes a schema into generic JSON values, so equal schemas
// render the same bytes whatever Go type held them. Unlike readSchema it
// accepts any JSON value; judging a schema is [Lint]'s job.
func jsonValue(v any) (any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// lineDiff shows the region where want and got differ: the lines the two
// share at the start and the end are trimmed, and what is left is printed as
// "- " lines from want and "+ " lines from got with a few lines of context.
// It is exact for one localized change and still points at the first change
// otherwise. A header line gives the line number of the first difference and
// the tool it is in, as toolHeader says.
func lineDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	p := 0
	for p < len(w) && p < len(g) && w[p] == g[p] {
		p++
	}
	s := 0
	for s < len(w)-p && s < len(g)-p && w[len(w)-1-s] == g[len(g)-1-s] {
		s++
	}
	var b strings.Builder
	fmt.Fprintf(&b, "@@ line %d%s @@\n", p+1, toolHeader(w, g, p))
	writeLines(&b, "  ", w[max(0, p-diffContext):p])
	writeLines(&b, "- ", w[p:len(w)-s])
	writeLines(&b, "+ ", g[p:len(g)-s])
	writeLines(&b, "  ", w[len(w)-s:min(len(w), len(w)-s+diffContext)])
	return b.String()
}

// writeLines writes lines with prefix, at most diffMaxLines of them.
func writeLines(b *strings.Builder, prefix string, lines []string) {
	for i, l := range lines {
		if i == diffMaxLines {
			fmt.Fprintf(b, "%s... %d more lines\n", prefix, len(lines)-i)
			return
		}
		b.WriteString(prefix + l + "\n")
	}
}

// toolHeader names the tool that holds the first differing line, p, on each
// side: one name when they agree, both when a tool was inserted or renamed.
func toolHeader(w, g []string, p int) string {
	file, tools := toolAt(w[:min(p+1, len(w))]), toolAt(g[:min(p+1, len(g))])
	switch {
	case file == "" && tools == "":
		return ""
	case file == tools || tools == "":
		return ", tool " + file
	case file == "":
		return ", tool " + tools
	}
	return fmt.Sprintf(", tool %s in the file, %s in the tools", file, tools)
}

// toolAt returns the quoted name of the tool a line range ends in: the last
// line that starts with exactly four spaces and "name": is a tool's name,
// because properties named name sit deeper. It is empty when there is none.
func toolAt(lines []string) string {
	const key = "    \"name\": "
	for _, l := range slices.Backward(lines) {
		if name, ok := strings.CutPrefix(l, key); ok {
			return strings.TrimSuffix(name, ",")
		}
	}
	return ""
}
