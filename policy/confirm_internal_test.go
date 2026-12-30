package policy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/fence"
)

// Copies of one retry that arrive together must not find the question open more
// than once.
func TestAQuestionIsTakenOnce(t *testing.T) {
	t.Parallel()
	qs := &questions{open: map[string]*question{}}
	q := &question{}
	key := qs.add(q)

	// A copy that waited for the lock for over a millisecond and then misses it
	// makes the mutex pass from each waiter to the next (internal/sync/mutex.go:33-53,
	// Go 1.27.5). So if take let go of the lock between the look-up and the
	// removal, the next copy would look too. A wait that is too short on a busy
	// machine only makes the test weaker, it does not fail it.
	const starve = 5 * time.Millisecond
	var taken atomic.Int64
	var wg sync.WaitGroup
	qs.mu.Lock()
	for range 8 {
		wg.Go(func() {
			if _, ok := qs.take(key, q.call); ok {
				taken.Add(1)
			}
		})
	}
	time.Sleep(starve)
	qs.mu.Unlock()
	qs.mu.Lock()
	time.Sleep(starve)
	qs.mu.Unlock()
	wg.Wait()
	if n := taken.Load(); n != 1 {
		t.Errorf("%d copies found the question open, want 1", n)
	}
}

// go-sdk has parsed the arguments before the gate sees them, so no client can
// send these. A call the gate cannot read is refused all the same.
func TestArgumentsThatAreNoJSONAreRefused(t *testing.T) {
	t.Parallel()
	req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage("{")}}
	c, _, err := (&gate{tool: "purge"}).answer(req)
	if c != nil || !errors.Is(err, ErrNotConfirmed) || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("answer = %+v, %v, want ErrNotConfirmed with the cause", c, err)
	}
	if !strings.Contains(err.Error(), refusedNotShown) {
		t.Errorf("the refusal is %q, want %q in it", err, refusedNotShown)
	}
}

// go-sdk resolves a *jsonschema.Schema as it is, and a copy made through JSON can
// differ from it: the decoder of jsonschema-go refuses this limit. A tool that
// registers without Confirm must register with it.
func TestConfirmTakesASchemaPointerAsItIs(t *testing.T) {
	t.Parallel()
	var g gate
	if err := g.setSchema(nil, json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}}}`)); err != nil {
		t.Fatal(err)
	}
	schema := g.defaults.Schema() // the pointer, without an import of its package
	limit := math.MaxInt32
	limit++ // a constant would not compile where int has 32 bits
	schema.Properties["name"].MaxLength = &limit

	f, err := fence.New("test", "")
	if err != nil {
		t.Fatal(err)
	}
	for name, confirm := range map[string][]Class{"asked": {Delete}, "not asked": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, err := NewRegistrar(&Policy{Classes: []Class{Delete}, Confirm: confirm}, f)
			if err != nil {
				t.Fatal(err)
			}
			tool := &mcp.Tool{Name: "purge", Annotations: AnnotateDelete("Purge"), InputSchema: schema}
			AddTool(r, Delete, tool, func(context.Context, *mcp.CallToolRequest, any) (*mcp.CallToolResult, any, error) {
				return nil, nil, nil
			})
		})
	}
}

// Questions that nobody answered must not cost a user an open one.
func TestExpiredQuestionsMakeRoomFirst(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		qs := &questions{open: map[string]*question{}}
		for i := range maxQuestions {
			qs.add(&question{user: strconv.Itoa(i)})
		}
		time.Sleep(questionTTL)
		oldest := &question{user: "alice"}
		key := qs.add(oldest)
		for range 9 {
			qs.add(&question{user: "alice"})
		}
		if n := len(qs.open); n != 10 {
			t.Errorf("the table holds %d questions, want the 10 open ones", n)
		}
		if _, ok := qs.take(key, oldest.call); !ok {
			t.Error("the oldest open question is gone")
		}
	})
}

// The monotonic clock can stop while the machine sleeps, and an hour must not
// last longer then.
func TestAQuestionExpiresByTheWallClock(t *testing.T) {
	t.Parallel()
	q := &question{}
	(&questions{open: map[string]*question{}}).add(q)
	if s := q.expires.String(); strings.Contains(s, " m=") {
		t.Errorf("expires = %s, want no monotonic clock reading", s)
	}
}
