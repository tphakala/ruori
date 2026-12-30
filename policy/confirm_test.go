package policy_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/fence"
	"github.com/tphakala/ruori/mcptest"
	"github.com/tphakala/ruori/policy"
)

// The two ways go-sdk puts a question to the client: a call of its own under
// the older protocol, and a result the client answers with a retry under the
// newer.
const (
	elicitingProtocol = "2025-11-25"
	retryingProtocol  = "2026-07-28"
)

// connectAs connects a client with opts to s under protocol version.
func connectAs(tb testing.TB, s *mcp.Server, version string, opts *mcp.ClientOptions) *mcp.ClientSession {
	tb.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "confirm-test", Version: "v0"}, opts)
	return mcptest.ConnectClient(tb, s, client, &mcp.ClientSessionOptions{ProtocolVersion: version})
}

// asksForDelete returns a registrar that exposes every built-in class and asks
// about the delete tools, not yet finished.
func asksForDelete(t *testing.T) *policy.Registrar {
	t.Helper()
	return newRegistrar(t, &policy.Policy{Classes: policy.AccessFull.Classes(), Confirm: []policy.Class{policy.Delete}})
}

type purgeInput struct {
	Name string   `json:"name"`
	Tags []string `json:"tags,omitempty"`
}

// addPurge registers a delete tool that counts its runs in ran and fails for the
// name "broken".
func addPurge(r *policy.Registrar, name string, ran *atomic.Int64) {
	policy.AddTool(r, policy.Delete, fixtureTool(name, policy.AnnotateDelete("Purge")),
		func(_ context.Context, _ *mcp.CallToolRequest, in purgeInput) (*mcp.CallToolResult, any, error) {
			ran.Add(1)
			if in.Name == "broken" {
				return nil, nil, errors.New(forged)
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "purged"}}}, nil, nil
		})
}

// Refusals of the tool purge that several tests expect.
const (
	refusedNotSet = `purge did not run: the answer came back without "Run this call" set. Do not call it again unless the user asks for it.`
	refusedNoForm = "purge did not run: it needs the user's confirmation, and the server cannot ask the user through this client. Calling it again does not help."
	refusedFailed = "purge did not run: it needs the user's confirmation, and asking the user failed. Calling it again may not help."
	cannotGoOn    = "purge cannot go on and may have done some of its work: the server no longer knows this call. Calling it again starts over."
)

func TestConfirmRunsACallOnlyAfterYes(t *testing.T) {
	t.Parallel()
	const (
		invalid  = "validating" // in the SDK's text for a refused argument
		declined = "purge did not run: the user declined it. Do not call it again unless the user asks for it."
		closed   = "purge did not run: the user closed the question without an answer. Do not call it again unless the user asks for it."
	)
	urlOnly := &mcp.ClientCapabilities{Elicitation: &mcp.ElicitationCapabilities{URL: &mcp.URLElicitationCapabilities{}}}
	formAndURL := &mcp.ClientCapabilities{Elicitation: &mcp.ElicitationCapabilities{
		Form: &mcp.FormElicitationCapabilities{}, URL: &mcp.URLElicitationCapabilities{},
	}}
	cases := []struct {
		name      string
		answer    *mcp.ElicitResult // nil for a client that has no way to ask
		caps      *mcp.ClientCapabilities
		arg       any
		wantText  string
		wantRuns  int64
		wantAsked int64
	}{
		{"yes", agree(), nil, "a", "purged", 1, 1},
		{"yes, and the tool fails", agree(), nil, "broken", testFence.Text(forged), 1, 1},
		{"the form sent without a yes", &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirm": false}}, nil, "a", refusedNotSet, 0, 1},
		{"the form sent empty", &mcp.ElicitResult{Action: "accept"}, nil, "a", refusedNotSet, 0, 1},
		{"no", &mcp.ElicitResult{Action: "decline"}, nil, "a", declined, 0, 1},
		{"no, with a yes in the form", &mcp.ElicitResult{Action: "decline", Content: map[string]any{"confirm": true}}, nil, "a", declined, 0, 1},
		{"the question closed", &mcp.ElicitResult{Action: "cancel"}, nil, "a", closed, 0, 1},
		{"a client that cannot ask", nil, nil, "a", refusedNoForm, 0, 0},
		{"a client that can only open a URL", &mcp.ElicitResult{Action: "accept"}, urlOnly, "a", refusedNoForm, 0, 0},
		{"a client that can also open a URL", agree(), formAndURL, "a", "purged", 1, 1},
		{"an argument the SDK refuses", &mcp.ElicitResult{Action: "accept"}, nil, 7, invalid, 0, 0},
		{"a call a hook refuses", &mcp.ElicitResult{Action: "accept"}, nil, "blocked", "refused by the hook", 0, 0},
	}
	for _, version := range []string{elicitingProtocol, retryingProtocol} {
		for _, tc := range cases {
			t.Run(version+" "+tc.name, func(t *testing.T) {
				t.Parallel()
				var ran, asked atomic.Int64
				var notConfirmed, handlerFailed atomic.Bool
				r := asksForDelete(t)
				r.Use(func(ctx context.Context, req *mcp.CallToolRequest, _ policy.CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
					if strings.Contains(string(req.Params.Arguments), "blocked") {
						return nil, fence.Refuse("refused by the hook")
					}
					res, err := next(ctx, req)
					if err == nil {
						_, failed := errors.AsType[*policy.HandlerError](res.GetError())
						handlerFailed.Store(failed)
						notConfirmed.Store(errors.Is(res.GetError(), policy.ErrNotConfirmed))
					}
					return res, err
				})
				addPurge(r, "purge", &ran)
				finish(t, r)

				opts := &mcp.ClientOptions{Capabilities: tc.caps}
				if tc.answer != nil {
					opts.ElicitationHandler = func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
						asked.Add(1)
						return tc.answer, nil
					}
				}
				text, isError := callText(t, connectAs(t, installed(r), version, opts), "purge", map[string]any{"name": tc.arg})
				if text != tc.wantText && (tc.wantText != invalid || !strings.Contains(text, invalid)) {
					t.Errorf("purge = %q, want %q", text, tc.wantText)
				}
				failed := tc.arg == "broken"
				if isError != (failed || tc.wantRuns == 0) || ran.Load() != tc.wantRuns || asked.Load() != tc.wantAsked {
					t.Errorf("isError %v, ran %d times, asked %d times, want %d and %d", isError, ran.Load(), asked.Load(), tc.wantRuns, tc.wantAsked)
				}
				refusal := strings.HasPrefix(tc.wantText, "purge did not run")
				if notConfirmed.Load() != refusal || handlerFailed.Load() != failed {
					t.Errorf("the hook saw ErrNotConfirmed %v and a HandlerError %v, want %v and %v", notConfirmed.Load(), handlerFailed.Load(), refusal, failed)
				}
			})
		}
	}
}

// Under an older protocol go-sdk asks the user within the call. A client that
// fails to show the question, or answers with something the form does not allow,
// then makes the call a refusal like the others, with the cause for the server,
// and also below a hook that drops its context.
func TestConfirmRefusesWhenAskingFails(t *testing.T) {
	t.Parallel()
	noTerminal := func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		return nil, errors.New("no terminal")
	}
	aString := func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirm": "true"}}, nil
	}
	same := func(ctx context.Context) context.Context { return ctx }
	for name, tc := range map[string]struct {
		ctxFor func(context.Context) context.Context // nil for no hook
		answer func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error)
		cause  string
	}{
		"no hook":                       {nil, noTerminal, ""},
		"a hook":                        {same, noTerminal, "no terminal"},
		"a hook that drops the context": {func(context.Context) context.Context { return exampleCtx }, noTerminal, "no terminal"},
		"a string for yes":              {same, aString, "does not match requested schema"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var ran atomic.Int64
			var seen trace
			r := asksForDelete(t)
			if tc.ctxFor != nil {
				r.Use(func(ctx context.Context, req *mcp.CallToolRequest, _ policy.CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
					res, err := next(tc.ctxFor(ctx), req)
					if err != nil || !errors.Is(res.GetError(), policy.ErrNotConfirmed) || !strings.Contains(res.GetError().Error(), tc.cause) {
						seen.add(fmt.Sprintf("%v, %v", res, err))
					}
					return res, err
				})
			}
			addPurge(r, "purge", &ran)
			finish(t, r)
			cs := connectAs(t, installed(r), elicitingProtocol, &mcp.ClientOptions{ElicitationHandler: tc.answer})
			text, isError := callText(t, cs, "purge", map[string]any{"name": "a"})
			if !isError || text != refusedFailed || ran.Load() != 0 {
				t.Errorf("purge = %q (isError %v) after %d runs, want %q and no run", text, isError, ran.Load(), refusedFailed)
			}
			if got := seen.get(); len(got) != 0 {
				t.Errorf("the hook saw %q, want ErrNotConfirmed with the cause", got)
			}
		})
	}
}

// unwritable is an output that cannot be marshaled.
type unwritable struct{}

func (unwritable) MarshalJSON() ([]byte, error) { return nil, errors.New("no JSON") }

// A failure after the tool has run is no failure to ask, and nothing may say that
// the tool did not run. Under an older protocol both happen within one call.
func TestConfirmReportsAFailureAfterTheRun(t *testing.T) {
	t.Parallel()
	r := asksForDelete(t)
	policy.AddTool(r, policy.Delete, fixtureTool("purge", policy.AnnotateDelete("Purge")),
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, unwritable, error) {
			return nil, unwritable{}, nil
		})
	finish(t, r)
	cs := connectAs(t, installed(r), elicitingProtocol, &mcp.ClientOptions{
		ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) { return agree(), nil },
	})
	if text, isError := callText(t, cs, "purge", nil); !isError || !strings.Contains(text, "marshaling output") {
		t.Errorf("purge = %q (isError %v), want the SDK's error about the output", text, isError)
	}
}

// Middleware that a server had before Install can lose the question too, with an
// error whose methods panic.
func TestConfirmRefusesWhenMiddlewareLosesTheQuestion(t *testing.T) {
	t.Parallel()
	for name, lost := range map[string]error{
		"holds a nil pointer": errors.Join(errors.New("lost"), (*nilTrapError)(nil)),
		"has no text":         panicError{},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var ran atomic.Int64
			r := asksForDelete(t)
			r.Use(func(ctx context.Context, req *mcp.CallToolRequest, _ policy.CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
				res, err := next(ctx, req)
				if err != nil || errors.Is(res.GetError(), errNotInChain) || !errors.Is(res.GetError(), policy.ErrNotConfirmed) {
					t.Errorf("the hook saw %v, want a refusal it can inspect", err)
				}
				return res, err
			})
			addPurge(r, "purge", &ran)
			finish(t, r)
			s := newServer()
			s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
				return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
					res, err := next(ctx, method, req)
					if asked, ok := res.(*mcp.CallToolResult); ok && len(asked.InputRequests) > 0 {
						return nil, lost
					}
					return res, err
				}
			})
			r.Install(s)
			cs := connectAs(t, s, retryingProtocol, &mcp.ClientOptions{
				ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) { return agree(), nil },
			})
			if text, isError := callText(t, cs, "purge", map[string]any{"name": "a"}); !isError || text != refusedFailed || ran.Load() != 0 {
				t.Errorf("purge = %q (isError %v) after %d runs, want %q and no run", text, isError, ran.Load(), refusedFailed)
			}
		})
	}
}

// A stateless server gets no capabilities from a client of an older protocol, and
// neither server here has a user for its requests.
func TestConfirmOverHTTP(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		stateless     bool
		version, want string
	}{
		"a session":                             {false, "", "purged"},
		"a server per request":                  {true, "", "purged"},
		"a server per request, an older client": {true, elicitingProtocol, refusedNoForm},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var ran atomic.Int64
			r := asksForDelete(t)
			addPurge(r, "purge", &ran)
			finish(t, r)
			srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return installed(r) },
				&mcp.StreamableHTTPOptions{Stateless: tc.stateless}))
			t.Cleanup(srv.Close)
			client := mcp.NewClient(&mcp.Implementation{Name: "confirm-test", Version: "v0"}, &mcp.ClientOptions{
				ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) { return agree(), nil },
			})
			cs, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: srv.URL}, &mcp.ClientSessionOptions{ProtocolVersion: tc.version})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cs.Close() })
			if text, _ := callText(t, cs, "purge", map[string]any{"name": "a"}); text != tc.want {
				t.Errorf("purge = %q, want %q", text, tc.want)
			}
		})
	}
}

// rawSession finishes r and connects a client that does not answer questions
// itself, so a test writes the retry.
func rawSession(t *testing.T, r *policy.Registrar) *mcp.ClientSession {
	t.Helper()
	finish(t, r)
	return connectAs(t, installed(r), retryingProtocol, &mcp.ClientOptions{
		MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
		Capabilities:   &mcp.ClientCapabilities{Elicitation: &mcp.ElicitationCapabilities{}},
	})
}

// questionText returns the text of the question res puts to the user.
func questionText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	question, ok := res.InputRequests["confirm"].(*mcp.ElicitParams)
	if !ok {
		t.Fatalf("result = %+v, want a question", res)
	}
	return question.Message
}

// agree is the answer of a user who says yes.
func agree() *mcp.ElicitResult {
	return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirm": true}}
}

// A yes runs the call it was given for: once, for an hour, on any server of the
// registrar. Any other retry is asked about again.
func TestConfirmBindsTheAnswerToTheCall(t *testing.T) {
	t.Parallel()
	const asked, purged = "", "purged"
	cases := []struct {
		name   string
		wait   time.Duration
		change func(p *mcp.CallToolParams) // of a retry that says yes to the question
		want   string                      // the text of the result, empty for a new question
	}{
		{"the same call at the last moment", time.Hour - 1, func(*mcp.CallToolParams) {}, purged},
		{"the same call spelled differently", 0, func(p *mcp.CallToolParams) { p.Arguments = json.RawMessage(`{ "name": "\u0061" }`) }, purged},
		{"too late", time.Hour, func(*mcp.CallToolParams) {}, asked},
		{"no question before", 0, func(p *mcp.CallToolParams) { p.RequestState = "" }, asked},
		{"another state", 0, func(p *mcp.CallToolParams) { p.RequestState = "confirm" }, asked},
		{"another tool", 0, func(p *mcp.CallToolParams) { p.Name = "purge_all" }, asked},
		{"another argument", 0, func(p *mcp.CallToolParams) { p.Arguments = map[string]any{"name": "b"} }, asked},
		// The JSON of the handler's input leaves an empty list out.
		{"an argument the input type leaves out", 0, func(p *mcp.CallToolParams) {
			p.Arguments = map[string]any{"name": "a", "tags": []string{}}
		}, asked},
		{"another user", 0, func(p *mcp.CallToolParams) { p.Meta = mcp.Meta{"user": "bob"} }, asked},
		{"no answer", 0, func(p *mcp.CallToolParams) { p.InputResponses = nil }, asked},
		{"a string for yes", 0, func(p *mcp.CallToolParams) {
			p.InputResponses = mcp.InputResponseMap{"confirm": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirm": "true"}}}
		}, refusedNotSet},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var ran atomic.Int64
				first, second := purgeServers(t, &ran)
				params := &mcp.CallToolParams{Name: "purge", Arguments: map[string]any{"name": "a"}}
				params.Meta = mcp.Meta{"user": "alice"}
				params.RequestState = mustAsk(t, first, params)
				params.InputResponses = mcp.InputResponseMap{"confirm": agree()}
				original := *params
				tc.change(params)
				time.Sleep(tc.wait)

				wantRuns := int64(0)
				if tc.want == asked {
					mustAsk(t, second, params)
					if params.RequestState == original.RequestState {
						mustAsk(t, second, &original) // the key came back once, so it is used up
					}
				} else {
					if res, err := second.CallTool(t.Context(), params); err != nil || firstText(t, res) != tc.want {
						t.Errorf("retry = %+v, %v, want %q", res, err, tc.want)
					}
					if tc.want == purged {
						wantRuns = 1
					}
				}
				if n := ran.Load(); n != wantRuns {
					t.Errorf("the handler ran %d times, want %d", n, wantRuns)
				}
			})
		})
	}
}

// purgeServers returns clients of two servers of one registrar, whose requests
// carry the user their Meta names.
func purgeServers(t *testing.T, ran *atomic.Int64) (first, second *mcp.ClientSession) {
	t.Helper()
	r := asksForDelete(t)
	r.Use(func(ctx context.Context, req *mcp.CallToolRequest, _ policy.CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
		as := *req
		user, _ := req.Params.Meta["user"].(string)
		as.Extra = &mcp.RequestExtra{TokenInfo: &auth.TokenInfo{UserID: user}}
		return next(ctx, &as)
	})
	addPurge(r, "purge", ran)
	addPurge(r, "purge_all", ran)
	return rawSession(t, r), rawSession(t, r)
}

// mustAsk calls a tool, fails the test unless the call is answered with a new
// question, and returns the state of that question.
func mustAsk(t *testing.T, cs *mcp.ClientSession, params *mcp.CallToolParams) string {
	t.Helper()
	res, err := cs.CallTool(t.Context(), params)
	if err != nil {
		t.Fatalf("CallTool = %v, want a question", err)
	}
	if len(res.InputRequests) != 1 || res.RequestState == "" || res.RequestState == params.RequestState {
		t.Fatalf("CallTool = %+v, want one question with a state of its own", res)
	}
	return res.RequestState
}

func TestConfirmRunsOnceForManyRetries(t *testing.T) {
	t.Parallel()
	const retries = 8
	var ran atomic.Int64
	first, second := purgeServers(t, &ran)
	params := mcp.CallToolParams{Name: "purge", Arguments: map[string]any{"name": "a"}}
	params.RequestState = mustAsk(t, first, &params)
	params.InputResponses = mcp.InputResponseMap{"confirm": agree()}
	done := make(chan error, retries)
	for range retries {
		go func() {
			p := params
			_, err := second.CallTool(t.Context(), &p)
			done <- err
		}()
	}
	for range retries {
		if err := <-done; err != nil {
			t.Errorf("retry: %v", err)
		}
	}
	if n := ran.Load(); n != 1 {
		t.Errorf("the handler ran %d times for one yes, want 1", n)
	}
}

// One user who leaves many questions open must not cost the others theirs.
func TestConfirmFullTableDropsTheOldestQuestionOfTheBusiestUser(t *testing.T) {
	t.Parallel()
	const tableSize = 1000
	synctest.Test(t, func(t *testing.T) {
		var ran atomic.Int64
		cs, _ := purgeServers(t, &ran)
		ask := func(user string) *mcp.CallToolParams {
			params := &mcp.CallToolParams{Name: "purge", Arguments: map[string]any{"name": "a"}}
			params.Meta = mcp.Meta{"user": user}
			params.RequestState = mustAsk(t, cs, params)
			params.InputResponses = mcp.InputResponseMap{"confirm": agree()}
			time.Sleep(time.Millisecond)
			return params
		}
		oldest := ask("bob")
		busy := make([]*mcp.CallToolParams, tableSize)
		for i := range busy {
			busy[i] = ask("alice")
		}
		for name, kept := range map[string]*mcp.CallToolParams{"bob's only": oldest, "alice's second": busy[1]} {
			ran.Store(0)
			if _, err := cs.CallTool(t.Context(), kept); err != nil || ran.Load() != 1 {
				t.Errorf("yes to %s question: %v, the handler ran %d times, want 1", name, err, ran.Load())
			}
		}
		mustAsk(t, cs, busy[0])
	})
}

// addOwnSchema registers a delete tool that comes with its own schema and passes
// its input to got.
func addOwnSchema(r *policy.Registrar, name, title, schema string, got func(in any)) {
	tool := fixtureTool(name, policy.AnnotateDelete(title))
	tool.InputSchema = json.RawMessage(schema)
	policy.AddTool(r, policy.Delete, tool, func(_ context.Context, _ *mcp.CallToolRequest, in any) (*mcp.CallToolResult, any, error) {
		got(in)
		return nil, nil, nil
	})
}

func TestConfirmShowsEveryArgument(t *testing.T) {
	t.Parallel()
	r := asksForDelete(t)
	// go-sdk's client always sends arguments. Another one may leave out empty ones.
	r.Use(func(ctx context.Context, req *mcp.CallToolRequest, _ policy.CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
		if string(req.Params.Arguments) != "{}" {
			return next(ctx, req)
		}
		params := *req.Params
		params.Arguments = nil
		as := *req
		as.Params = &params
		return next(ctx, &as)
	})
	addOwnSchema(r, "purge", "Purge a host", `{"type":"object","properties":{
		"name":{"type":"string"}, "id":{"type":"integer"}, "note":{"type":"string"},
		"force":{"type":"boolean","default":false},
		"scope":{"type":"object","properties":{"all":{"type":"boolean","default":true}}},
		"hosts":{"type":"array","items":{"type":"object","properties":{"site":{"type":"string"}}}},
		"labels":{"type":"object","properties":{"team":{}},"additionalProperties":{"type":"string"}},
		"sites":{"type":"object","additionalProperties":{"type":"object","properties":{"zone":{}}}}
	}}`, func(any) {})
	addOwnSchema(r, "drop", "", `{"type":"object"}`, func(any) {})
	addOwnSchema(r, "stop", "Stop\nit", `{"type":"object","properties":{}}`, func(any) {})
	cs := rawSession(t, r)

	const long = "web-1.production.eu-north-1.example.com"
	for _, tc := range []struct{ tool, args, want string }{
		{
			// The name is there twice, with invisible characters, the start of an
			// HTML comment and a line break. The note is long and starts with an
			// escape the question does not need. A float64 does not hold the ID.
			"purge",
			`{"note":"\u00e5` + strings.Repeat("\u00e5", 299) + `","id":9007199254740993,"name":"web-2","name":"web` + "\u202e1" + `<!--\u200b\"\n\"keep\": 1","scope":{}}`,
			`purge ("Purge a host") will run with these 5 arguments if you agree:
"force": false
"scope": {"all":true}
"id": 9007199254740993
"name": "web\u202e1\u003c!--\u200b\"\n\"keep\": 1"
"note": "` + strings.Repeat("\u00e5", 300) + `"`,
		},
		{
			// The schema has no dry_run, no Force and no sites. It leaves the
			// names of labels open.
			"purge",
			`{"name":"` + long + `","dry_run":true,"Force":false,"hosts":[{"site":"a"},{"sites":"b"}],"labels":{"team":"x","env":"y"}}`,
			`purge ("Purge a host") will run with these 7 arguments if you agree:
"force": false
"scope": {"all":true}
"labels": {"env":"y","team":"x"}
"name": "` + long + `"
"Force": false (the tool may ignore this)
"dry_run": true (the tool may ignore this)
"hosts": [{"site":"a"},{"sites":"b"}] (the tool may ignore this)`,
		},
		{
			// Any name is good for a site, but its properties are listed.
			"purge",
			`{"sites":{"hel":{"zone":"a"},"tre":{"zones":"b"}}}`,
			`purge ("Purge a host") will run with these 3 arguments if you agree:
"force": false
"scope": {"all":true}
"sites": {"hel":{"zone":"a"},"tre":{"zones":"b"}} (the tool may ignore this)`,
		},
		{"purge", "null", `purge ("Purge a host") will run with these 2 arguments if you agree:
"force": false
"scope": {"all":true}`},
		{"drop", `{"d":1,"b":1,"a":1,"c":1,"a\": 1\n\"path":"/srv"}`, `drop will run with these 5 arguments if you agree:
"a": 1
"b": 1
"c": 1
"d": 1
"a\": 1\n\"path": "/srv"`},
		{"drop", `{"path":"/srv"}`, "drop will run with this argument if you agree:\n" + `"path": "/srv"`},
		{"drop", `{}`, "drop will run without arguments if you agree."},
		{"stop", `{"now":true}`, `stop ("Stop\nit") will run with this argument if you agree:
"now": true (the tool may ignore this)`},
	} {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: json.RawMessage(tc.args)})
		if err != nil {
			t.Fatalf("CallTool(%s) = %v", tc.args, err)
		}
		if got := questionText(t, res); got != tc.want {
			t.Errorf("question = %s\nwant %s", got, tc.want)
		}
	}
}

// A schema can name properties in other places than its properties. The question
// must not play down an argument that one of them can name.
func TestConfirmMarksNoArgumentTheSchemaCanName(t *testing.T) {
	t.Parallel()
	const force = `{"name":"a","force":true}`
	for name, tc := range map[string]struct{ schema, args string }{
		"allOf":                 {`"properties":{"name":{}},"allOf":[{"properties":{"force":{}}}]`, force},
		"anyOf":                 {`"properties":{"name":{}},"anyOf":[{"properties":{"force":{}}}]`, force},
		"oneOf":                 {`"properties":{"name":{}},"oneOf":[{"properties":{"force":{}}}]`, force},
		"then":                  {`"properties":{"name":{}},"if":{},"then":{"properties":{"force":{}}}`, force},
		"dependentSchemas":      {`"properties":{"name":{}},"dependentSchemas":{"name":{"properties":{"force":{}}}}`, force},
		"dependencies":          {`"properties":{"name":{}},"dependencies":{"name":{"properties":{"force":{}}}}`, force},
		"patternProperties":     {`"properties":{"name":{}},"patternProperties":{"^f":{}}`, force},
		"unevaluatedProperties": {`"properties":{"name":{}},"unevaluatedProperties":{}`, force},
		"$ref":                  {`"properties":{"name":{}},"$ref":"#/$defs/more","$defs":{"more":{"properties":{"force":{}}}}`, force},
		"a pattern before additionalProperties": {
			`"patternProperties":{"^f":{"properties":{"hard":{}}}},"additionalProperties":{"properties":{"soft":{}}}`,
			`{"force":{"hard":true}}`,
		},
		"allOf above the object": {
			`"properties":{"force":{"properties":{"soft":{}}}},"allOf":[{"properties":{"force":{"properties":{"hard":{}}}}}]`,
			`{"force":{"hard":true}}`,
		},
		"prefixItems": {`"properties":{"force":{"prefixItems":[{"properties":{"hard":{}}}],"items":{"properties":{"soft":{}}}}}`, `{"force":[{"hard":true}]}`},
		"contains":    {`"properties":{"force":{"contains":{"properties":{"hard":{}}},"items":{"properties":{"soft":{}}}}}`, `{"force":[{"hard":true}]}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := asksForDelete(t)
			addOwnSchema(r, "purge", "", `{"type":"object",`+tc.schema+`}`, func(any) {})
			res, err := rawSession(t, r).CallTool(t.Context(), &mcp.CallToolParams{Name: "purge", Arguments: json.RawMessage(tc.args)})
			if err != nil {
				t.Fatal(err)
			}
			if got := questionText(t, res); strings.Contains(got, "ignore") {
				t.Errorf("question = %s\nwant no note", got)
			}
		})
	}
}

// The gate decodes the arguments and fills in the defaults itself, so the question
// has to be compared with what the SDK gives the handler.
func TestConfirmShowsTheDefaultsTheToolGets(t *testing.T) {
	t.Parallel()
	const scope = `"scope":{"type":"object","properties":{"all":{"default":true},"site":{}}}`
	for name, tc := range map[string]struct{ schema, args, want string }{
		"not sent":             {`"zone":{"default":"lab"},"n":{"default":1.5},"any":true`, `{}`, `{"n":1.5,"zone":"lab"}`},
		"sent":                 {`"zone":{"default":"lab"}`, `{"zone":"dmz"}`, `{"zone":"dmz"}`},
		"sent as null":         {`"zone":{"default":"lab"}`, `{"zone":null}`, `{"zone":null}`},
		"sent twice":           {scope, `{"scope":{"site":"a"},"scope":{"all":true,"all":false}}`, `{"scope":{"all":false}}`},
		"in a sent object":     {scope, `{"scope":{"site":"a"}}`, `{"scope":{"all":true,"site":"a"}}`},
		"in an unsent object":  {scope, `{}`, `{"scope":{"all":true}}`},
		"in a default object":  {`"scope":{"default":{"site":"a"},"properties":{"all":{"default":true},"site":{}}}`, `{}`, `{"scope":{"all":true,"site":"a"}}`},
		"two levels down":      {`"a":{"properties":{"b":{"properties":{"c":{"default":[1]}}}}}`, `{}`, `{"a":{"b":{"c":[1]}}}`},
		"in a required object": {scope + `},"required":["scope"],"$defs":{`, `{"scope":{}}`, `{"scope":{}}`},
		"in a list":            {`"hosts":{"items":{"properties":{"all":{"default":true}}}}`, `{"hosts":[{}]}`, `{"hosts":[{}]}`},
		"behind a reference":   {`"scope":{"$ref":"#/$defs/s"}},"$defs":{"s":{"properties":{"all":{"default":true}}}`, `{"scope":{}}`, `{"scope":{}}`},

		"of a reference":                  {`"all":{"$ref":"#/$defs/a"}},"$defs":{"a":{"default":true}`, `{}`, `{"all":true}`},
		"of a reference, sent":            {`"all":{"$ref":"#/$defs/a"}},"$defs":{"a":{"default":true}`, `{"all":false}`, `{"all":false}`},
		"of a reference and its own":      {`"all":{"$ref":"#/$defs/a","default":false}},"$defs":{"a":{"default":true}`, `{}`, `{"all":false}`},
		"of a reference in a sent object": {`"scope":{"properties":{"all":{"$ref":"#/$defs/a"}}}},"$defs":{"a":{"default":true}`, `{"scope":{}}`, `{"scope":{"all":true}}`},
		"of a reference by anchor":        {`"all":{"$ref":"#a"}},"$defs":{"x":{"$anchor":"a","default":true}`, `{}`, `{"all":true}`},
		"of a reference by $id":           {`"all":{"$ref":"https://example.com/a"}},"$defs":{"x":{"$id":"https://example.com/a","default":true}`, `{}`, `{"all":true}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var got any
			r := asksForDelete(t)
			addOwnSchema(r, "purge", "Purge", `{"type":"object","properties":{`+tc.schema+`}}`, func(in any) { got = in })
			cs := rawSession(t, r)
			params := &mcp.CallToolParams{Name: "purge", Arguments: json.RawMessage(tc.args)}
			res, err := cs.CallTool(t.Context(), params)
			if err != nil {
				t.Fatal(err)
			}
			_, lines, _ := strings.Cut(questionText(t, res), "\n")
			var shown any
			if err := json.Unmarshal([]byte("{"+strings.ReplaceAll(lines, "\n", ",")+"}"), &shown); err != nil {
				t.Fatalf("question = %s: %v", lines, err)
			}
			params.RequestState = res.RequestState
			params.InputResponses = mcp.InputResponseMap{"confirm": agree()}
			if _, err := cs.CallTool(t.Context(), params); err != nil {
				t.Fatal(err)
			}
			var want any
			if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(shown, want) || !reflect.DeepEqual(got, want) {
				t.Errorf("the user was shown %v and the tool got %v, want %v", shown, got, want)
			}
		})
	}
}

func TestConfirmPanicsOnASchemaItCannotResolve(t *testing.T) {
	t.Parallel()
	for name, schema := range map[string]string{
		"a reference to nothing":    `{"type":"object","properties":{"all":{"$ref":"#/$defs/a"}}}`,
		"a default it rules out":    `{"type":"object","properties":{"all":{"type":"boolean","default":"yes"}}}`,
		"a keyword of a wrong type": `{"type":"object","properties":{"all":{"type":7}}}`,
		"not an object":             `["object"]`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := asksForDelete(t)
			mustPanic(t, `AddTool "purge": input schema`, func() {
				addOwnSchema(r, "purge", "Purge", schema, func(any) {})
			})
		})
	}
}

// touchy is an input that reads the clock when it is decoded and must not be
// marshaled.
type touchy struct{ at time.Time }

var touchyDecoded atomic.Int64

func (in *touchy) UnmarshalJSON([]byte) error {
	touchyDecoded.Add(1)
	in.at = time.Now()
	return nil
}

func (touchy) MarshalJSON() ([]byte, error) { panic("touchy: MarshalJSON was called") }

// The gate reads the arguments and not the handler's input, whose type can do
// anything. The SDK decodes that once for each request.
func TestConfirmLeavesTheInputAlone(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var ran atomic.Int64
		before := touchyDecoded.Load() // the test can run more than once
		r := asksForDelete(t)
		tool := fixtureTool("purge", policy.AnnotateDelete("Purge"))
		tool.InputSchema = json.RawMessage(`{"type":"object"}`)
		policy.AddTool(r, policy.Delete, tool, func(context.Context, *mcp.CallToolRequest, touchy) (*mcp.CallToolResult, any, error) {
			ran.Add(1)
			return nil, nil, nil
		})
		cs := rawSession(t, r)
		params := &mcp.CallToolParams{Name: "purge", Arguments: map[string]any{"until": "now"}}
		params.RequestState = mustAsk(t, cs, params)
		params.InputResponses = mcp.InputResponseMap{"confirm": agree()}
		time.Sleep(time.Minute)
		if _, err := cs.CallTool(t.Context(), params); err != nil || ran.Load() != 1 {
			t.Errorf("a yes after a minute: %v, the handler ran %d times, want 1", err, ran.Load())
		}
		if n := touchyDecoded.Load() - before; n != 2 {
			t.Errorf("the input was decoded %d times for 2 requests", n)
		}
	})
}

// The form has one box the user has to tick.
func TestConfirmForm(t *testing.T) {
	t.Parallel()
	var ran atomic.Int64
	cs, _ := purgeServers(t, &ran)
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "purge", Arguments: map[string]any{"name": "a"}})
	if err != nil {
		t.Fatal(err)
	}
	question, ok := res.InputRequests["confirm"].(*mcp.ElicitParams)
	if !ok || question.Mode != "form" {
		t.Fatalf("result = %+v, want a form", res)
	}
	want := map[string]any{
		"type":       "object",
		"properties": map[string]any{"confirm": map[string]any{"type": "boolean", "title": "Run this call", "default": false}},
		"required":   []any{"confirm"},
	}
	if !reflect.DeepEqual(question.RequestedSchema, want) {
		t.Errorf("form = %v, want %v", question.RequestedSchema, want)
	}
}

func TestConfirmKeepsATypedOutput(t *testing.T) {
	t.Parallel()
	r := asksForDelete(t)
	policy.AddTool(r, policy.Delete, fixtureTool("purge", policy.AnnotateDelete("Purge")),
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, counter, error) {
			return nil, counter{N: 3}, nil
		})
	finish(t, r)
	cs := connectAs(t, installed(r), retryingProtocol, &mcp.ClientOptions{
		ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) { return agree(), nil },
	})
	if text, isError := callText(t, cs, "purge", nil); isError || text != `{"n":3}` {
		t.Errorf("purge = %q (isError %v), want the output", text, isError)
	}
}

// A yes must not count for something the user was not shown, so a question that
// is too long to read is refused and not cut.
func TestConfirmRefusesAQuestionThatIsTooLong(t *testing.T) {
	t.Parallel()
	const limit = 16 << 10
	var ran atomic.Int64
	r := asksForDelete(t)
	addPurge(r, "purge", &ran)
	cs := rawSession(t, r)
	call := func(nameLen int) *mcp.CallToolResult {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "purge", Arguments: map[string]any{"name": strings.Repeat("a", nameLen)}})
		if err != nil {
			t.Fatalf("CallTool = %v", err)
		}
		return res
	}
	longest := limit - len(questionText(t, call(0)))
	if got := len(questionText(t, call(longest))); got != limit {
		t.Errorf("the longest question has %d bytes, want %d", got, limit)
	}
	res := call(longest + 1)
	if want := "purge did not run: it needs the user's confirmation, and its arguments are too long to show. Calling it again with the same arguments does not help."; !res.IsError || firstText(t, res) != want {
		t.Errorf("one byte more = %+v, want the refusal %q", res, want)
	}
}

// askWhy returns what a tool asks for itself. It names its request as the
// question is named.
func askWhy() mcp.InputRequestMap {
	return mcp.InputRequestMap{"confirm": &mcp.ElicitParams{
		Message:         "Why?",
		RequestedSchema: json.RawMessage(`{"type":"object","properties":{"reason":{"type":"string"}}}`),
	}}
}

// A confirmed tool can ask for input itself: the user is asked once whether to
// run it, and the tool sees its own state and answers only, and the same input in
// every round.
func TestConfirmToolThatAsksForInput(t *testing.T) {
	t.Parallel()
	const question = `purge ("Purge") will run with these 2 arguments if you agree:
"name": "a"
"tags": ["x"]`
	for name, tc := range map[string]struct {
		requests           mcp.InputRequestMap
		state              string
		wantAsked, wantSaw []string
	}{
		"requests and a state": {askWhy(), "waiting", []string{question, "Why?"}, []string{`"" 0 [x]`, `"waiting" 1 [x]`}},
		"requests only":        {askWhy(), "", []string{question, "Why?"}, []string{`"" 0 [x]`, `"" 1 [x]`}},
		"a state only":         {nil, "waiting", []string{question}, []string{`"" 0 [x]`, `"waiting" 0 [x]`}},
	} {
		for _, version := range []string{elicitingProtocol, retryingProtocol} {
			t.Run(name+" "+version, func(t *testing.T) {
				t.Parallel()
				var asked, saw trace
				own := &mcp.CallToolResult{InputRequests: tc.requests, RequestState: tc.state}
				r := asksForDelete(t)
				r.Use(func(ctx context.Context, req *mcp.CallToolRequest, _ policy.CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
					before := *req.Params
					res, err := next(ctx, req)
					if !reflect.DeepEqual(*req.Params, before) {
						t.Errorf("the hook's request changed from %+v to %+v", before, *req.Params)
					}
					return res, err
				})
				policy.AddTool(r, policy.Delete, fixtureTool("purge", policy.AnnotateDelete("Purge")),
					func(_ context.Context, req *mcp.CallToolRequest, in purgeInput) (*mcp.CallToolResult, any, error) {
						saw.add(fmt.Sprintf("%q %d %s", req.Params.RequestState, len(req.Params.InputResponses), in.Tags))
						in.Tags[0] = "changed" // the next round must not see this
						if len(saw.get()) == 1 {
							return own, nil, nil
						}
						return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "purged"}}}, nil, nil
					})
				finish(t, r)
				cs := connectAs(t, installed(r), version, &mcp.ClientOptions{
					ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
						asked.add(req.Params.Message)
						if req.Params.Message == "Why?" {
							return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"reason": "old"}}, nil
						}
						return agree(), nil
					},
				})
				args := map[string]any{"name": "a", "tags": []string{"x"}}
				if text, isError := callText(t, cs, "purge", args); isError || text != "purged" {
					t.Errorf("purge = %q (isError %v), want it to run", text, isError)
				}
				if got := asked.get(); !slices.Equal(got, tc.wantAsked) {
					t.Errorf("the user was asked %q, want %q", got, tc.wantAsked)
				}
				if got := saw.get(); !slices.Equal(got, tc.wantSaw) {
					t.Errorf("the tool saw the states, answers and tags %q, want %q", got, tc.wantSaw)
				}
				if own.RequestState != tc.state {
					t.Errorf("the tool's own result now has the state %q, want %q", own.RequestState, tc.state)
				}
			})
		}
	}
}

// The yes covers the later rounds of the tool only for the same call. By then the
// tool has run, so nothing may say that it did not.
func TestConfirmHoldsInTheRoundsOfTheTool(t *testing.T) {
	t.Parallel()
	var ran trace
	r := asksForDelete(t)
	policy.AddTool(r, policy.Delete, fixtureTool("purge", policy.AnnotateDelete("Purge")),
		func(_ context.Context, _ *mcp.CallToolRequest, in purgeInput) (*mcp.CallToolResult, any, error) {
			ran.add(in.Name)
			return &mcp.CallToolResult{RequestState: "waiting"}, nil, nil
		})
	cs := rawSession(t, r)
	params := &mcp.CallToolParams{Name: "purge", Arguments: map[string]any{"name": "a"}}
	params.RequestState = mustAsk(t, cs, params)
	params.InputResponses = mcp.InputResponseMap{"confirm": agree()}
	res, err := cs.CallTool(t.Context(), params)
	if err != nil || res.RequestState == "" || res.InputRequests != nil {
		t.Fatalf("purge = %+v, %v, want the tool to go on", res, err)
	}
	params.RequestState, params.InputResponses = res.RequestState, nil
	params.Arguments = map[string]any{"name": "b"}
	if res, err = cs.CallTool(t.Context(), params); err != nil || firstText(t, res) != cannotGoOn {
		t.Errorf("a round with another argument = %+v, %v, want %q", res, err, cannotGoOn)
	}
	if got := ran.get(); !slices.Equal(got, []string{"a"}) {
		t.Errorf("the tool ran for %q, want only a", got)
	}
}

// The answer to a tool's own question can come when its state is gone. A hook
// then sees a failure of the tool, not a call that did not run.
func TestConfirmToolThatCannotGoOn(t *testing.T) {
	t.Parallel()
	for _, version := range []string{elicitingProtocol, retryingProtocol} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var ran atomic.Int64
				var failures trace
				r := asksForDelete(t)
				r.Use(func(ctx context.Context, req *mcp.CallToolRequest, _ policy.CallInfo, next mcp.ToolHandler) (*mcp.CallToolResult, error) {
					res, err := next(ctx, req)
					if err == nil && res.IsError {
						_, failed := errors.AsType[*policy.HandlerError](res.GetError())
						failures.add(fmt.Sprintf("HandlerError %v, ErrNotConfirmed %v", failed, errors.Is(res.GetError(), policy.ErrNotConfirmed)))
					}
					return res, err
				})
				policy.AddTool(r, policy.Delete, fixtureTool("purge", policy.AnnotateDelete("Purge")),
					func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
						ran.Add(1)
						return &mcp.CallToolResult{InputRequests: askWhy()}, nil, nil
					})
				finish(t, r)
				cs := connectAs(t, installed(r), version, &mcp.ClientOptions{
					ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
						if req.Params.Message == "Why?" {
							time.Sleep(time.Hour)
							return &mcp.ElicitResult{Action: "accept"}, nil
						}
						return agree(), nil
					},
				})
				if text, isError := callText(t, cs, "purge", nil); !isError || text != cannotGoOn || ran.Load() != 1 {
					t.Errorf("purge = %q (isError %v) after %d runs, want %q after 1", text, isError, ran.Load(), cannotGoOn)
				}
				if got, want := failures.get(), []string{"HandlerError true, ErrNotConfirmed false"}; !slices.Equal(got, want) {
					t.Errorf("the hook saw %q, want %q", got, want)
				}
			})
		})
	}
}

// A tool that reports it is busy in a later round has done some of its work. The
// client must not start the call again by itself, because the user can then say no
// and would read that the tool did not run.
func TestConfirmToolThatIsBusyInALaterRound(t *testing.T) {
	t.Parallel()
	for _, version := range []string{elicitingProtocol, retryingProtocol} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			var ran, asked atomic.Int64
			r := asksForDelete(t)
			policy.AddTool(r, policy.Delete, fixtureTool("purge", policy.AnnotateDelete("Purge")),
				func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
					if ran.Add(1) == 1 {
						return &mcp.CallToolResult{RequestState: "half"}, nil, nil
					}
					return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{}}, nil, nil
				})
			finish(t, r)
			cs := connectAs(t, installed(r), version, &mcp.ClientOptions{
				ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
					asked.Add(1)
					return agree(), nil
				},
			})
			const want = "purge cannot go on and may have done some of its work: the server is busy. Calling it again starts over."
			if text, isError := callText(t, cs, "purge", nil); !isError || text != want || ran.Load() != 2 || asked.Load() != 1 {
				t.Errorf("purge = %q (isError %v) after %d runs and %d questions, want %q after 2 and 1", text, isError, ran.Load(), asked.Load(), want)
			}
		})
	}
}

// A confirmed tool can report that it is busy, which is a request for input that
// asks for nothing. The gate must not turn it into a round of the tool, which
// go-sdk would repeat at once.
func TestConfirmToolThatIsBusy(t *testing.T) {
	t.Parallel()
	var ran atomic.Int64
	r := asksForDelete(t)
	policy.AddTool(r, policy.Delete, fixtureTool("purge", policy.AnnotateDelete("Purge")),
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			ran.Add(1)
			return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{}}, nil, nil
		})
	finish(t, r)
	cs := connectAs(t, installed(r), elicitingProtocol, &mcp.ClientOptions{
		ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			return agree(), nil
		},
	})
	if text, isError := callText(t, cs, "purge", nil); !isError || !strings.Contains(text, "the server is busy, retry later") || ran.Load() != 1 {
		t.Errorf("purge = %q (isError %v) after %d runs, want go-sdk's busy error after 1", text, isError, ran.Load())
	}
}

// A built-in class in Confirm covers the custom classes on it, and a custom
// class only itself.
func TestConfirmCoversClasses(t *testing.T) {
	t.Parallel()
	purge := policy.Custom("purge", policy.Delete)
	p := &policy.Policy{
		Classes: append(policy.AccessFull.Classes(), operate, purge),
		Confirm: []policy.Class{policy.Delete, operate},
	}
	r := newRegistrar(t, p)
	p.Confirm[0] = policy.Read // the registrar has its own copy
	tools := map[string]policy.Class{"list": policy.Read, "update": policy.Write, "restart": operate, "delete": policy.Delete, "purge": purge}
	for name, class := range tools {
		ann := policy.AnnotateDelete(name)
		if class == policy.Read {
			ann = policy.AnnotateRead(name)
		}
		policy.AddTool(r, class, fixtureTool(name, ann), calls{}.handlerFor(name))
	}
	cs := rawSession(t, r)
	var asked []string
	for _, name := range slices.Sorted(maps.Keys(tools)) {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name})
		if err != nil {
			t.Fatalf("CallTool(%s) = %v", name, err)
		}
		if res.NeedsInput() {
			asked = append(asked, name)
		}
	}
	if want := []string{"delete", "purge", "restart"}; !slices.Equal(asked, want) {
		t.Errorf("asked about %v, want %v", asked, want)
	}
}
