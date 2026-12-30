package policy

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/fence"
	"github.com/tphakala/ruori/internal/escape"
)

// ErrNotConfirmed is in the error of a call that [Policy].Confirm kept from
// running: the user did not agree to it, or could not be asked. A [CallHook]
// finds it with
//
//	errors.Is(res.GetError(), policy.ErrNotConfirmed)
//
// The result holds no [*HandlerError], because the handler did not run.
var ErrNotConfirmed = errors.New("policy: the call was not confirmed")

const (
	// questionTTL is how long the user can take to answer.
	questionTTL = time.Hour
	// maxQuestions bounds the open questions of one registrar.
	maxQuestions = 1000
	// maxQuestion is the longest question in bytes. A yes counts for arguments
	// the user could read, so a longer one is refused and not cut.
	maxQuestion = 16 << 10
	// roundMark begins the key that a tool's own round comes back with. It tells
	// that the tool has run, also when the table no longer has the key.
	roundMark = "round."

	// confirmField names the question among the input requests of a result, and
	// the one property of its form.
	confirmField = "confirm"
	confirmTitle = "Run this call"
	confirmForm  = `{"type":"object","properties":{"confirm":{"type":"boolean","title":"` + confirmTitle + `","default":false}},"required":["confirm"]}`

	// mayIgnore follows an argument that the tool's schema does not name.
	mayIgnore = " (the tool may ignore this)"
)

// Why a call does not run or cannot go on; see [call.refuse].
const (
	refusedDeclined = "the user declined it. Do not call it again unless the user asks for it."
	refusedClosed   = "the user closed the question without an answer. Do not call it again unless the user asks for it."
	refusedNotSet   = `the answer came back without "` + confirmTitle + `" set. Do not call it again unless the user asks for it.`
	refusedFailed   = "it needs the user's confirmation, and asking the user failed. Calling it again may not help."
	refusedNoForm   = "it needs the user's confirmation, and the server cannot ask the user through this client. Calling it again does not help."
	refusedNotShown = "it needs the user's confirmation, and its arguments cannot be shown. Calling it again does not help."
	refusedTooLong  = "it needs the user's confirmation, and its arguments are too long to show. Calling it again with the same arguments does not help."
	refusedLost     = "the server no longer knows this call. Calling it again starts over."
	refusedBusy     = "the server is busy. Calling it again starts over."
)

// gate asks the user before a tool runs. Every server Install fills shares it. It
// works on the JSON of a call, so no code of the tool runs for it.
type gate struct {
	tool      string
	title     string               // may be empty
	schema    map[string]any       // the input schema, or nil for one the SDK derives
	defaults  *jsonschema.Resolved // the same schema, for fill
	questions *questions
}

// confirmed returns h, the handler of t, behind a gate: h runs only for a call
// the user agreed to, and once for each yes. It goes around the handler
// markFailures returned, so a refusal is not marked as a failure of the handler.
// The annotations of t are not nil, and schema is the JSON of its input schema.
// confirmed panics on a schema it cannot resolve, as [mcp.AddTool] does.
func confirmed[In, Out any](t *mcp.Tool, schema json.RawMessage, qs *questions, h mcp.ToolHandlerFor[In, Out]) mcp.ToolHandlerFor[In, Out] {
	g := &gate{tool: t.Name, title: cmp.Or(t.Title, t.Annotations.Title), questions: qs}
	if err := g.setSchema(t.InputSchema, schema); err != nil {
		panic(fmt.Sprintf("policy: AddTool %q: input schema: %v", t.Name, err))
	}
	return func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		var none Out
		setAsking(ctx, nil)
		c, q, err := g.answer(req)
		if err != nil {
			return nil, none, err
		}
		if q == nil {
			question, err := g.ask(req, c)
			setAsking(ctx, c)
			return question, none, err
		}
		res, out, err := h(ctx, q.request(req), in)
		if err != nil || res == nil {
			return res, out, err
		}
		res, err = g.keepOpen(res, c, q)
		return res, out, err
	}
}

// setSchema gives g the input schema of its tool; schema is the JSON of input.
// When the SDK derives the schema, input is nil and there are no defaults.
func (g *gate) setSchema(input any, schema json.RawMessage) error {
	if err := json.Unmarshal(schema, &g.schema); err != nil || g.schema == nil {
		return err
	}
	// From here on as the SDK does it (go-sdk v1.9.1 mcp/server.go:574-593): only
	// a schema of another type goes through JSON.
	s, ok := input.(*jsonschema.Schema)
	if !ok {
		if err := json.Unmarshal(schema, &s); err != nil {
			return err
		}
	}
	var err error
	g.defaults, err = s.Resolve(&jsonschema.ResolveOptions{ValidateDefaults: true})
	return err
}

// call is one call of a confirmed tool.
type call struct {
	id      [sha256.Size]byte // differs for another tool, another user and other arguments
	tool    string
	user    string         // empty when the request carries no user
	args    map[string]any // as the client sent them
	started bool           // the tool has run, and this is a later round of its own
}

// describe returns the call of req, or a refusal when the arguments are no JSON,
// which the SDK has ruled out before.
func (g *gate) describe(req *mcp.CallToolRequest) (*call, error) {
	c := &call{tool: g.tool, args: map[string]any{}, started: strings.HasPrefix(req.Params.RequestState, roundMark)}
	if req.Extra != nil && req.Extra.TokenInfo != nil {
		c.user = req.Extra.TokenInfo.UserID
	}
	if len(req.Params.Arguments) > 0 {
		d := json.NewDecoder(bytes.NewReader(req.Params.Arguments))
		d.UseNumber() // a float64 does not hold every ID
		var sent map[string]any
		if err := d.Decode(&sent); err != nil {
			return nil, c.refuse(refusedNotShown, err)
		}
		maps.Copy(c.args, sent)
	}
	c.id = sha256.Sum256(compact([]any{c.tool, c.user, c.args}))
	return c, nil
}

// refuse returns the error for a call that ends here. The client sees why, and
// only the server sees the cause, which may be nil. When the tool has run before,
// that is a failure of the tool and not a call that was not confirmed.
func (c *call) refuse(why string, cause error) error {
	cause = fence.Inspectable(cause) // a hook can walk it, and it can hold a nil pointer
	if c.started {
		return markError(errors.Join(fence.Refuse(c.tool+" cannot go on and may have done some of its work: "+why), cause))
	}
	return errors.Join(ErrNotConfirmed, fence.Refuse(c.tool+" did not run: "+why), cause)
}

// answer returns the call of req and the question that req answers with a yes, or
// a nil question when the user has to be asked. err says why the call ends here.
func (g *gate) answer(req *mcp.CallToolRequest) (*call, *question, error) {
	c, err := g.describe(req)
	if err != nil {
		return nil, nil, err
	}
	q, open := g.questions.take(req.Params.RequestState, c.id)
	if !open && c.started {
		return nil, nil, c.refuse(refusedLost, nil)
	}
	if !open {
		return c, nil, nil
	}
	if !q.agreed { // otherwise the answers in req are for the tool
		answer, _ := req.Params.InputResponses[confirmField].(*mcp.ElicitResult)
		if answer == nil {
			return c, nil, nil
		}
		if why := objection(answer); why != "" {
			return nil, nil, c.refuse(why, nil)
		}
	}
	return c, q, nil
}

// objection returns why answer is not a yes, or "" when it is one.
func objection(answer *mcp.ElicitResult) string {
	yes, _ := answer.Content[confirmField].(bool)
	switch {
	case answer.Action == "accept" && yes:
		return ""
	case answer.Action == "accept":
		return refusedNotSet
	case answer.Action == "cancel":
		return refusedClosed
	default:
		return refusedDeclined
	}
}

// ask adds the defaults of the schema to the arguments of c and returns the result
// that puts the question about c to the user. It returns a refusal when the client
// cannot show the question, when the defaults cannot be added, and when the
// question would take too long to read.
func (g *gate) ask(req *mcp.CallToolRequest, c *call) (*mcp.CallToolResult, error) {
	if !canShowForm(req.ClientCapabilities()) {
		return nil, c.refuse(refusedNoForm, nil)
	}
	if err := g.fill(c.args); err != nil {
		return nil, c.refuse(refusedNotShown, err)
	}
	text := g.text(c.args)
	if len(text) > maxQuestion {
		return nil, c.refuse(refusedTooLong, nil)
	}
	return &mcp.CallToolResult{
		InputRequests: mcp.InputRequestMap{confirmField: &mcp.ElicitParams{
			Message:         text,
			RequestedSchema: json.RawMessage(confirmForm),
		}},
		RequestState: g.questions.add(&question{call: c.id, user: c.user}),
	}, nil
}

// keepOpen returns what the client gets for res, the result of the tool. A tool
// that asks for input itself goes on without a second question to the user: the
// state in the copy of res is a key of the table, where the tool's own state waits
// for the next round. An empty set of requests and no state means that the tool is
// busy and the client should start the call again later. The user is then asked
// again, so after an earlier round of the tool that is an error.
func (g *gate) keepOpen(res *mcp.CallToolResult, c *call, q *question) (*mcp.CallToolResult, error) {
	switch {
	case len(res.InputRequests) > 0 || res.RequestState != "":
		next := *q
		next.agreed = true
		next.state = res.RequestState
		out := *res
		out.RequestState = g.questions.add(&next)
		return &out, nil
	case res.InputRequests != nil && c.started:
		return nil, c.refuse(refusedBusy, nil)
	default:
		return res, nil
	}
}

// text returns the question about args: the tool and the number of arguments, then
// a line for each. The arguments the tool may ignore come last, and otherwise the
// short lines first, so that a client that shows only the top shows as many as it
// can.
func (g *gate) text(args map[string]any) string {
	head := g.tool
	if g.title != "" {
		head += " (" + shown(g.title) + ")"
	}
	lines := make([]string, 0, len(args))
	for name, arg := range args {
		line := shown(name) + ": " + shown(arg)
		if !named(map[string]any{name: arg}, g.schema) {
			line += mayIgnore
		}
		lines = append(lines, line)
	}
	last := func(line string) int { // a value never ends like the note
		if strings.HasSuffix(line, mayIgnore) {
			return 1
		}
		return 0
	}
	slices.SortFunc(lines, func(a, b string) int {
		return cmp.Or(last(a)-last(b), len(a)-len(b), strings.Compare(a, b))
	})
	switch len(lines) {
	case 0:
		return head + " will run without arguments if you agree."
	case 1:
		return head + " will run with this argument if you agree:\n" + lines[0]
	default:
		return fmt.Sprintf("%s will run with these %d arguments if you agree:\n%s", head, len(lines), strings.Join(lines, "\n"))
	}
}

// fill adds to args the defaults of the input schema, as the SDK does before it
// decodes them for the handler (go-sdk v1.9.1 mcp/tool.go:125). The SDK does not
// hand the result out, so fill makes the same call.
func (g *gate) fill(args map[string]any) error {
	if g.defaults == nil {
		return nil
	}
	var v any = args
	return g.defaults.ApplyDefaults(&v)
}

// named reports whether schema names every property in v, at any depth, going by
// properties, items and additionalProperties. It also says yes for an object whose
// schema lists no properties, and for anything under a schema with a keyword that
// can name some elsewhere.
func named(v any, schema map[string]any) bool {
	for _, keyword := range []string{
		"$ref", "allOf", "anyOf", "oneOf", "if", "dependentSchemas", "dependencies",
		"patternProperties", "unevaluatedProperties", "prefixItems", "contains",
	} {
		if _, ok := schema[keyword]; ok {
			return true
		}
	}
	switch v := v.(type) {
	case []any:
		items, _ := schema["items"].(map[string]any)
		return !slices.ContainsFunc(v, func(item any) bool { return !named(item, items) })
	case map[string]any:
		properties, closed := schema["properties"].(map[string]any)
		others, open := schema["additionalProperties"]
		for name, value := range v {
			p, ok := properties[name]
			if !ok && closed && !open {
				return false
			}
			if !ok {
				p = others
			}
			if property, _ := p.(map[string]any); !named(value, property) {
				return false
			}
		}
	}
	return true
}

// askingKey is the context key under which [unanswered] learns that a question
// is out.
type askingKey struct{}

// setAsking notes that the gate has asked the user about c and waits, or with nil
// that it does not.
func setAsking(ctx context.Context, c *call) {
	if asking, ok := ctx.Value(askingKey{}).(*atomic.Pointer[call]); ok {
		asking.Store(c)
	}
}

// unanswered is middleware between the call hooks and the SDK. The SDK puts the
// question to a client of an older protocol within the call. When that fails,
// because the client returns an error or an answer the form does not allow, the
// call ends with the SDK's error (go-sdk v1.9.1 mcp/mrtr.go:172-175) and the gate
// does not see it. unanswered turns that error into a refusal.
func unanswered(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		var asking atomic.Pointer[call]
		res, err := next(context.WithValue(ctx, askingKey{}, &asking), method, req)
		if c := asking.Load(); err != nil && c != nil {
			refused := &mcp.CallToolResult{}
			refused.SetError(c.refuse(refusedFailed, nil))
			// The first call wrote the text, so go-sdk does not read this one, and
			// the Error method of err can be anyone's.
			refused.SetError(c.refuse(refusedFailed, err))
			return refused, nil
		}
		return res, err
	}
}

// canShowForm reports whether a client with these capabilities can show a form.
// ServerSession.Elicit applies the same test (go-sdk v1.9.1
// mcp/server.go:1992-2003): form is assumed when neither mode is declared.
func canShowForm(caps *mcp.ClientCapabilities) bool {
	return caps != nil && caps.Elicitation != nil &&
		(caps.Elicitation.Form != nil || caps.Elicitation.URL == nil)
}

// shown returns v as a question shows it: compact JSON on one line, escaped as
// the fence escapes it.
func shown(v any) string { return string(escape.JSON(compact(v))) }

// compact returns the JSON of a value that was decoded from JSON.
func compact(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		// json.Marshal does not fail on one.
		panic("policy: cannot marshal a call")
	}
	return b
}

// questions is the table of a registrar's open questions. A client gets only
// the random key of its question, and the key works once.
type questions struct {
	mu   sync.Mutex
	open map[string]*question
}

type question struct {
	call    [sha256.Size]byte // the id of the call it is about
	user    string
	expires time.Time
	agreed  bool   // the user agreed, and the tool then asked for input itself
	state   string // the tool's own request state in that case
}

// request returns a copy of req for the tool, with its own state and the answers
// to its own questions, and nothing of the gate's.
func (q *question) request(req *mcp.CallToolRequest) *mcp.CallToolRequest {
	params := *req.Params
	params.RequestState = q.state
	if !q.agreed {
		params.InputResponses = nil
	}
	out := *req
	out.Params = &params
	return &out
}

// add puts q in the table and returns its key. It first drops the questions that
// have expired. When the table is still full, it drops one of the user who has
// the most, the one that expires first.
func (qs *questions) add(q *question) string {
	key := rand.Text()
	if q.agreed {
		key = roundMark + key
	}
	// Round drops the monotonic clock, which can stop while the machine sleeps
	// (time/time.go:54-59, Go 1.27.5).
	now := time.Now().Round(0)
	q.expires = now.Add(questionTTL)
	qs.mu.Lock()
	defer qs.mu.Unlock()
	maps.DeleteFunc(qs.open, func(_ string, q *question) bool { return !now.Before(q.expires) })
	if len(qs.open) >= maxQuestions {
		count := map[string]int{}
		for _, q := range qs.open {
			count[q.user]++
		}
		delete(qs.open, slices.MinFunc(slices.Collect(maps.Keys(qs.open)), func(a, b string) int {
			x, y := qs.open[a], qs.open[b]
			return cmp.Or(count[y.user]-count[x.user], x.expires.Compare(y.expires))
		}))
	}
	qs.open[key] = q
	return key
}

// take removes the question with this key, and returns it when it is about the
// call with this id and has not expired. The key is used up either way.
func (qs *questions) take(key string, id [sha256.Size]byte) (*question, bool) {
	qs.mu.Lock()
	defer qs.mu.Unlock()
	q, ok := qs.open[key]
	delete(qs.open, key)
	return q, ok && q.call == id && time.Now().Before(q.expires)
}
