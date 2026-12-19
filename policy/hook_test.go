package policy_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/fence"
	"github.com/tphakala/ruori/mcptest"
	"github.com/tphakala/ruori/policy"
)

// trace collects what hooks and handlers report, in order.
type trace struct {
	mu    sync.Mutex
	items []string
}

func (tr *trace) add(s string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.items = append(tr.items, s)
}

func (tr *trace) get() []string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return slices.Clone(tr.items)
}

// recorder is a hook that records the CallInfo of every call it runs for.
type recorder struct {
	mu    sync.Mutex
	infos []policy.CallInfo
}

func (rec *recorder) hook(ctx context.Context, req *mcp.CallToolRequest, info policy.CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
	rec.mu.Lock()
	rec.infos = append(rec.infos, info)
	rec.mu.Unlock()
	return next(ctx, req)
}

func (rec *recorder) got() []policy.CallInfo {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return slices.Clone(rec.infos)
}

// passThrough is a hook that only calls next.
func passThrough(ctx context.Context, req *mcp.CallToolRequest, _ policy.CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
	return next(ctx, req)
}

// firstText returns the text of the first content block of res.
func firstText(tb testing.TB, res *mcp.CallToolResult) string {
	tb.Helper()
	if len(res.Content) == 0 {
		tb.Fatal("result has no content")
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		tb.Fatalf("content is %T, want text", res.Content[0])
	}
	return tc.Text
}

// addRead registers a read tool with h on r.
func addRead[In, Out any](r *policy.Registrar, name string, h mcp.ToolHandlerFor[In, Out]) {
	policy.AddTool(r, policy.Read, fixtureTool(name, policy.AnnotateRead(name)), h)
}

// fail returns a handler that fails with err.
func fail(err error) mcp.ToolHandlerFor[struct{}, any] {
	return func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		return nil, nil, err
	}
}

// finishedRead returns a finished registrar at AccessRead after add has
// registered tools on it.
func finishedRead(t *testing.T, add func(r *policy.Registrar)) *policy.Registrar {
	t.Helper()
	r := newRegistrar(t, &policy.Policy{Classes: policy.AccessRead.Classes()})
	add(r)
	if err := r.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	return r
}

func TestHookRunsForEveryExposedCallWithNameAndClass(t *testing.T) {
	t.Parallel()
	// The policy hides the two delete tools; "operate" is on.
	r := newRegistrar(t, &policy.Policy{Classes: append(policy.AccessWrite.Classes(), operate)})
	var rec recorder
	c := calls{}
	for i, d := range fixtureTools {
		policy.AddTool(scope(r, d.toolset), d.class, fixtureTool(d.name, d.ann(d.name)), c.handlerFor(d.name))
		if i == 0 {
			r.Use(rec.hook) // after one tool, before the rest
		}
	}
	if err := r.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if got, want := r.Hidden(), []string{"dns_delete", "ipam_delete"}; !slices.Equal(got, want) {
		t.Fatalf("Hidden() = %v, want %v", got, want)
	}

	s := installed(r)
	var direct directTools
	direct.typed(s, "delete_zone") // under a name the policy does not expose
	cs := mcptest.Connect(t, s)
	for _, name := range r.Exposed() {
		if err := callError(t, cs, name); err != nil {
			t.Errorf("CallTool(%s) = %v, want nil", name, err)
		}
	}
	for _, name := range []string{"ipam_delete", "dns_delete", "delete_zone", "no_such_tool"} {
		if err := callError(t, cs, name); err == nil || !strings.Contains(err.Error(), "unknown tool") {
			t.Errorf("CallTool(%s) = %v, want an unknown tool error", name, err)
		}
	}

	exposed := r.Exposed()
	want := make([]policy.CallInfo, 0, len(exposed))
	for _, name := range exposed {
		class, _ := r.ClassOf(name)
		want = append(want, policy.CallInfo{Name: name, Class: class})
	}
	got := rec.got()
	slices.SortFunc(got, func(a, b policy.CallInfo) int { return strings.Compare(a.Name, b.Name) })
	if !slices.Equal(got, want) {
		t.Errorf("hook saw %v, want one call for each exposed tool: %v", got, want)
	}
	if n := direct.n.Load(); n != 0 {
		t.Errorf("the direct tool under an unexposed name ran %d times, want 0", n)
	}
}

// A tool added straight to a server under an exposed name replaces the
// registered one: the seal lets it through, and the hook runs for it with the
// registered class.
func TestHookRunsForDirectToolUnderExposedName(t *testing.T) {
	t.Parallel()
	var rec recorder
	r := finishedRead(t, func(r *policy.Registrar) {
		r.Use(rec.hook)
		addRead(r, "doctor", fail(nil))
	})
	s := installed(r)
	var replacement directTools
	replacement.typed(s, "doctor")
	if err := callError(t, mcptest.Connect(t, s), "doctor"); err != nil {
		t.Fatalf("CallTool(doctor) = %v, want nil", err)
	}
	if got, want := rec.got(), []policy.CallInfo{{Name: "doctor", Class: policy.Read}}; !slices.Equal(got, want) {
		t.Errorf("hook saw %v for the replaced tool, want %v", got, want)
	}
	if n := replacement.n.Load(); n != 1 {
		t.Errorf("the replacement handler ran %d times, want 1", n)
	}
}

func TestHooksRunInUseOrder(t *testing.T) {
	t.Parallel()
	var tr trace
	around := func(label string) policy.CallHook {
		return func(ctx context.Context, req *mcp.CallToolRequest, _ policy.CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
			tr.add(label + ">")
			defer tr.add("<" + label)
			return next(ctx, req)
		}
	}
	r := finishedRead(t, func(r *policy.Registrar) {
		r.Use(around("a"))
		addRead(r, "tool", func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			tr.add("h")
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil, nil
		})
		r.Use(around("b"))
	})
	if err := callError(t, mcptest.Connect(t, installed(r)), "tool"); err != nil {
		t.Fatalf("CallTool = %v, want nil", err)
	}
	if got, want := tr.get(), []string{"a>", "b>", "h", "<b", "<a"}; !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestHookReturnIsFenced(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		hook     policy.CallHook
		wantText string
	}{
		{
			"a refusal",
			func(context.Context, *mcp.CallToolRequest, policy.CallInfo, mcp.ToolHandler) (*mcp.CallToolResult, error) {
				return nil, fence.Refuse("credential expired")
			},
			"credential expired",
		},
		{
			"an upstream error",
			func(context.Context, *mcp.CallToolRequest, policy.CallInfo, mcp.ToolHandler) (*mcp.CallToolResult, error) {
				return nil, errors.New(forged)
			},
			testFence.Text(forged),
		},
		{
			"an error result with plain text",
			func(context.Context, *mcp.CallToolRequest, policy.CallInfo, mcp.ToolHandler) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: forged}}}, nil
			},
			testFence.Text(forged),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := calls{}
			r := finishedRead(t, func(r *policy.Registrar) {
				r.Use(tc.hook)
				addRead(r, "tool", c.handlerFor("tool"))
			})
			text, isError := callText(t, mcptest.Connect(t, installed(r)), "tool", nil)
			if !isError || text != tc.wantText {
				t.Errorf("tool = %q (isError %v), want an error result with %q", text, isError, tc.wantText)
			}
			if n := c.count("tool"); n != 0 {
				t.Errorf("handler ran %d times, want 0", n)
			}
		})
	}
}

func TestHookRefusalWithDetail(t *testing.T) {
	t.Parallel()
	const reason = "the upstream refused the field values"
	detail := map[string]string{"messages": forged}
	r := finishedRead(t, func(r *policy.Registrar) {
		r.Use(func(context.Context, *mcp.CallToolRequest, policy.CallInfo, mcp.ToolHandler) (*mcp.CallToolResult, error) {
			return nil, fence.RefuseWith(reason, detail)
		})
		addRead(r, "tool", calls{}.handlerFor("tool"))
	})
	res, err := mcptest.Connect(t, installed(r)).CallTool(t.Context(), &mcp.CallToolParams{Name: "tool"})
	if err != nil {
		t.Fatalf("CallTool = %v, want a result", err)
	}
	fenced, err := testFence.JSON(detail)
	if err != nil {
		t.Fatalf("JSON(detail) = %v", err)
	}
	var got []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			got = append(got, tc.Text)
		}
	}
	if want := []string{reason, fenced}; !res.IsError || !slices.Equal(got, want) {
		t.Errorf("tool = %q (isError %v), want an error result with the reason unfenced, then the fenced detail: %q", got, res.IsError, want)
	}
}

type counter struct {
	N int `json:"n"`
}

func TestHookNoticeIsLeftAsWritten(t *testing.T) {
	t.Parallel()
	const notice = "NOTICE: the credential expires soon"
	addNotice := func(ctx context.Context, req *mcp.CallToolRequest, _ policy.CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
		res, err := next(ctx, req)
		if err != nil {
			return res, err
		}
		out := *res
		out.Content = append(slices.Clone(res.Content), &mcp.TextContent{Text: notice})
		return &out, nil
	}
	r := finishedRead(t, func(r *policy.Registrar) {
		r.Use(addNotice)
		addRead(r, "fenced", func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return testFence.Result(map[string]int{"n": 3})
		})
		addRead(r, "structured", func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, counter, error) {
			return nil, counter{N: 3}, nil
		})
	})
	cs := mcptest.Connect(t, installed(r))
	texts := func(res *mcp.CallToolResult) []string {
		out := make([]string, 0, len(res.Content))
		for _, c := range res.Content {
			tc, ok := c.(*mcp.TextContent)
			if !ok {
				t.Fatalf("content %T, want text", c)
			}
			out = append(out, tc.Text)
		}
		return out
	}

	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "fenced"})
	if err != nil {
		t.Fatalf("CallTool(fenced) = %v", err)
	}
	fenced, _, err := testFence.Result(map[string]int{"n": 3})
	if err != nil {
		t.Fatalf("fence.Result: %v", err)
	}
	if got, want := texts(res), []string{firstText(t, fenced), notice}; res.IsError || !slices.Equal(got, want) {
		t.Errorf("fenced = %q (isError %v), want the fenced block and the notice: %q", got, res.IsError, want)
	}

	res, err = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "structured"})
	if err != nil {
		t.Fatalf("CallTool(structured) = %v", err)
	}
	if got, want := texts(res), []string{`{"n":3}`, notice}; res.IsError || !slices.Equal(got, want) {
		t.Errorf("structured = %q (isError %v), want the JSON copy and the notice: %q", got, res.IsError, want)
	}
	if sc, err := json.Marshal(res.StructuredContent); err != nil || string(sc) != `{"n":3}` {
		t.Errorf("structured content = %s (%v), want %s", sc, err, `{"n":3}`)
	}
}

// seen is what a hook got back from next.
type seen struct {
	res *mcp.CallToolResult
	err error
}

// outcomeRow is a call and the check of what the hook got back from next. wrong
// returns what is wrong with it, or "".
type outcomeRow struct {
	tool  string
	args  any
	wrong func(got seen) string
}

func outcomeRows(errSentinel error, needsNameRan *atomic.Bool) []outcomeRow {
	return append(handlerErrorRows(errSentinel), sdkRows(needsNameRan)...)
}

func handlerErrorRows(errSentinel error) []outcomeRow {
	return []outcomeRow{
		{"wraps_sentinel", nil, func(got seen) string {
			if got.err != nil || got.res == nil || !got.res.IsError || !errors.Is(got.res.GetError(), errSentinel) {
				return "want an error result that unwraps to the handler's error, and a nil error"
			}
			return ""
		}},
		{"refuses", nil, func(got seen) string {
			if got.err != nil || got.res == nil {
				return "want an error result and a nil error"
			}
			if _, ok := errors.AsType[*fence.RefusalError](got.res.GetError()); !ok {
				return fmt.Sprintf("GetError() = %v, want a *fence.RefusalError", got.res.GetError())
			}
			return ""
		}},
		{"protocol_error", nil, func(got seen) string {
			if _, ok := errors.AsType[*jsonrpc.Error](got.err); !ok || got.res != nil {
				return "want no result and a *jsonrpc.Error"
			}
			return ""
		}},
	}
}

func sdkRows(needsNameRan *atomic.Bool) []outcomeRow {
	return []outcomeRow{
		{"needs_name", map[string]any{"name": 7}, func(got seen) string {
			switch {
			case got.err != nil || got.res == nil || !got.res.IsError || got.res.GetError() == nil:
				return "want an error result that records the argument error, and a nil error"
			case needsNameRan.Load():
				return "the handler ran for an argument the SDK rejects"
			}
			return ""
		}},
		{"raw_error", nil, func(got seen) string {
			if got.err == nil || got.res != nil {
				return "want the plain error and no result for a handler added with Server.AddTool"
			}
			return ""
		}},
		{"raw_nil", nil, func(got seen) string {
			if got.err != nil || got.res == nil || got.res.IsError {
				return "want a non-nil result and a nil error for a handler that returned neither"
			}
			return ""
		}},
	}
}

func TestHookSeesHandlerOutcome(t *testing.T) {
	t.Parallel()
	errSentinel := errors.New("sentinel")
	var mu sync.Mutex
	got := map[string]seen{}
	hook := func(ctx context.Context, req *mcp.CallToolRequest, info policy.CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
		if info.Name == "answers_itself" {
			var none *mcp.CallToolResult
			return none, nil
		}
		res, err := next(ctx, req)
		mu.Lock()
		got[info.Name] = seen{res, err}
		mu.Unlock()
		return res, err
	}
	handled := calls{}
	var needsNameRan atomic.Bool
	r := finishedRead(t, func(r *policy.Registrar) {
		r.Use(hook)
		addRead(r, "wraps_sentinel", fail(fmt.Errorf("wrapped: %w", errSentinel)))
		addRead(r, "refuses", fail(fence.Refuse("not today")))
		addRead(r, "protocol_error", fail(&jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "bare protocol error"}))
		addRead(r, "needs_name", func(context.Context, *mcp.CallToolRequest, nameInput) (*mcp.CallToolResult, any, error) {
			needsNameRan.Store(true)
			return &mcp.CallToolResult{}, nil, nil
		})
		addRead(r, "raw_nil", fail(nil))
		addRead(r, "raw_error", fail(nil))
		addRead(r, "answers_itself", handled.handlerFor("answers_itself"))
	})
	s := installed(r)
	// Tools added straight to the server under exposed names: raw_error returns
	// a plain error, raw_nil returns no result and no error.
	s.AddTool(&mcp.Tool{Name: "raw_error", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return nil, errors.New("raw failure")
		})
	s.AddTool(&mcp.Tool{Name: "raw_nil", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var none *mcp.CallToolResult
			return none, nil
		})
	cs := mcptest.Connect(t, s)

	rows := outcomeRows(errSentinel, &needsNameRan)
	for _, row := range rows {
		_, _ = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: row.tool, Arguments: row.args})
		mu.Lock()
		g := got[row.tool]
		mu.Unlock()
		if msg := row.wrong(g); msg != "" {
			t.Errorf("%s: hook got result %+v and error %v: %s", row.tool, g.res, g.err, msg)
		}
	}

	// A hook that answers with no result and no error, without calling next.
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "answers_itself"})
	if err != nil || res.IsError || len(res.Content) != 0 {
		t.Errorf("answers_itself = %+v, %v, want a result with no content and no error", res, err)
	}
	if n := handled.count("answers_itself"); n != 0 {
		t.Errorf("handler ran %d times, want 0", n)
	}
}

func TestHookRecoversHandlerPanic(t *testing.T) {
	t.Parallel()
	recovering := func(ctx context.Context, req *mcp.CallToolRequest, _ policy.CallInfo, next mcp.ToolHandler) (res *mcp.CallToolResult, err error) {
		defer func() {
			if v := recover(); v != nil {
				res, err = nil, fence.Refuse("internal error")
			}
		}()
		return next(ctx, req)
	}
	r := finishedRead(t, func(r *policy.Registrar) {
		r.Use(recovering)
		addRead(r, "panics", func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			panic("upstream blew up: " + forged)
		})
	})
	text, isError := callText(t, mcptest.Connect(t, installed(r)), "panics", nil)
	if !isError || text != "internal error" {
		t.Errorf("panics = %q (isError %v), want the refusal %q", text, isError, "internal error")
	}
}

// retarget returns a hook that passes next a copy of the request for name, or
// no request when copyFor is false.
func retarget(name string, copyFor bool) policy.CallHook {
	return func(ctx context.Context, req *mcp.CallToolRequest, _ policy.CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
		if !copyFor {
			var none *mcp.CallToolRequest
			return next(ctx, none)
		}
		forged := *req
		params := *req.Params
		params.Name = name
		forged.Params = &params
		return next(ctx, &forged)
	}
}

func TestHookCannotRedirectACall(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		hook     policy.CallHook
		wantWire string // the protocol error message, or empty for an error result
	}{
		{"a tool under a name the policy does not expose", retarget("delete_zone", true), `unknown tool "delete_zone"`},
		{"no request", retarget("", false), `unknown tool ""`},
		{"another exposed tool", retarget("other", true), ""},
	}
	// The rewriting hook runs alone, so its next is the guard in front of the
	// tool, and ahead of a second hook, so its next is the guard in front of
	// that hook.
	for _, tc := range cases {
		for _, withSecond := range []bool{false, true} {
			name := tc.name + ", sole hook"
			if withSecond {
				name = tc.name + ", before a second hook"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				var tr trace
				c := calls{}
				r := finishedRead(t, func(r *policy.Registrar) {
					r.Use(tc.hook)
					if withSecond {
						r.Use(func(ctx context.Context, req *mcp.CallToolRequest, _ policy.CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
							tr.add("second hook")
							return next(ctx, req)
						})
					}
					addRead(r, "target", c.handlerFor("target"))
					addRead(r, "other", c.handlerFor("other"))
				})
				s := installed(r)
				var direct directTools
				direct.typed(s, "delete_zone")
				cs := mcptest.Connect(t, s)

				res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "target"})
				if tc.wantWire != "" {
					wire, ok := errors.AsType[*jsonrpc.Error](err)
					if !ok || wire.Message != tc.wantWire {
						t.Errorf("CallTool(target) error = %v, want a protocol error with message %q", err, tc.wantWire)
					}
				} else {
					if err != nil || !res.IsError {
						t.Fatalf("CallTool(target) = %v, %v, want an error result", res, err)
					}
					if text := firstText(t, res); !strings.Contains(text, "<untrusted-data") {
						t.Errorf("error text %q is not fenced", text)
					}
				}
				if got := tr.get(); len(got) != 0 {
					t.Errorf("the second hook ran for a rewritten request: %v", got)
				}
				if c.count("target") != 0 || c.count("other") != 0 || direct.n.Load() != 0 {
					t.Errorf("a handler ran: target %d, other %d, direct %d, want none", c.count("target"), c.count("other"), direct.n.Load())
				}
			})
		}
	}
}

func TestInstallTwiceHooksOnceWithTheSameView(t *testing.T) {
	t.Parallel()
	var tr trace
	hook := func(ctx context.Context, req *mcp.CallToolRequest, _ policy.CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
		res, err := next(ctx, req)
		if err != nil || res == nil || len(res.Content) == 0 {
			tr.add(fmt.Sprintf("unexpected %v, %v", res, err))
			return res, err
		}
		tr.add(firstText(t, res))
		return res, err
	}
	r := finishedRead(t, func(r *policy.Registrar) {
		r.Use(hook)
		addRead(r, "fail", fail(errors.New("upstream")))
	})
	s := newServer()
	r.Install(s)
	r.Install(s)
	text, isError := callText(t, mcptest.Connect(t, s), "fail", nil)
	if want := testFence.Text("upstream"); !isError || text != want {
		t.Errorf("fail = %q (isError %v), want the error fenced once: %q", text, isError, want)
	}
	if got, want := tr.get(), []string{"upstream"}; !slices.Equal(got, want) {
		t.Errorf("the hook saw %q, want one call with the handler's own text %q", got, want)
	}
}

// Two registrars installed on one server each keep their own seal and hooks:
// the mark that makes the stack of an earlier Install pass a call through is
// per registrar.
func TestInstallTwoRegistrarsOnOneServer(t *testing.T) {
	t.Parallel()
	var tr trace
	label := func(l string) policy.CallHook {
		return func(ctx context.Context, req *mcp.CallToolRequest, _ policy.CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
			tr.add(l)
			return next(ctx, req)
		}
	}
	registrar := func(l string, c calls) *policy.Registrar {
		return finishedRead(t, func(r *policy.Registrar) {
			r.Use(label(l))
			addRead(r, "shared", c.handlerFor("shared"))
			addRead(r, "only_"+l, c.handlerFor("only_"+l))
		})
	}
	ca, cb := calls{}, calls{}
	s := newServer()
	registrar("a", ca).Install(s)
	registrar("b", cb).Install(s)
	cs := mcptest.Connect(t, s)

	if got, want := listedNames(t, s), []string{"shared"}; !slices.Equal(got, want) {
		t.Errorf("tools/list = %v, want only what both registrars expose: %v", got, want)
	}
	if err := callError(t, cs, "shared"); err != nil {
		t.Fatalf("CallTool(shared) = %v, want nil", err)
	}
	got := tr.get()
	slices.Sort(got)
	if want := []string{"a", "b"}; !slices.Equal(got, want) {
		t.Errorf("hooks ran %v, want each registrar's hook once: %v", got, want)
	}
	// The later Install replaced the tool, so its handler runs.
	if ca.count("shared") != 0 || cb.count("shared") != 1 {
		t.Errorf("shared handlers ran a=%d b=%d, want a=0 b=1", ca.count("shared"), cb.count("shared"))
	}

	// only_b is exposed by the later registrar and installed on the server,
	// so only the earlier registrar's seal can refuse it.
	for _, name := range []string{"only_a", "only_b"} {
		if err := callError(t, cs, name); err == nil || !strings.Contains(err.Error(), "unknown tool") {
			t.Errorf("CallTool(%s) = %v, want an unknown tool error", name, err)
		}
	}
	if ca.count("only_a") != 0 || cb.count("only_b") != 0 {
		t.Errorf("a handler ran for a tool the other registrar hides: only_a %d, only_b %d", ca.count("only_a"), cb.count("only_b"))
	}
}
