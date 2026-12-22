package serve

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// slowResult takes a second to marshal, which the SDK does after the handler has
// returned and before it writes the answer.
type slowResult struct{}

func (slowResult) MarshalJSON() ([]byte, error) {
	time.Sleep(time.Second)
	return []byte(`{"n":1}`), nil
}

// startSession serves s in memory and connects a client to it.
func startSession(tb testing.TB, s *mcp.Server, opts *StdioOptions, version string) (*runner, *mcp.ClientSession) {
	tb.Helper()
	serverSide, clientSide := mcp.NewInMemoryTransports()
	r := start(tb, func(ctx context.Context) error { return Stdio(ctx, s, on(serverSide, opts)) })
	c := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "v0"}, &mcp.ClientOptions{
		// With protocol 2026-07-28 this handler makes the client send
		// subscriptions/listen, a call that stays open.
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) {},
		ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			time.Sleep(time.Second)
			return &mcp.ElicitResult{Action: "accept"}, nil
		},
	})
	cs, err := c.Connect(tb.Context(), clientSide, &mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		tb.Fatal(err)
	}
	if got := cs.InitializeResult().ProtocolVersion; got != version {
		tb.Fatalf("protocol version = %s, want %s", got, version)
	}
	tb.Cleanup(func() { _ = cs.Close() })
	return r, cs
}

func TestStdioDrain(t *testing.T) {
	tests := []struct {
		version string
		elicit  bool // the tool asks the client, which only the older protocol can
		want    time.Duration
	}{
		{"2025-11-25", true, 3 * time.Second},
		{"2026-07-28", false, 2 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.version, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := mcp.NewServer(&mcp.Implementation{Name: "server", Version: "v0"}, nil)
				addTool(s, "slow", func(ctx context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					time.Sleep(time.Second)
					if tt.elicit {
						if _, err := r.Session.Elicit(ctx, &mcp.ElicitParams{Message: "sure?"}); err != nil {
							return nil, err
						}
					}
					return &mcp.CallToolResult{StructuredContent: slowResult{}}, nil
				})
				logger, log := newLog()
				r, cs := startSession(t, s, &StdioOptions{Logger: logger}, tt.version)
				answered := make(chan error, 1)
				go func() {
					res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "slow"})
					if err == nil {
						err = res.GetError()
					}
					answered <- err
				}()
				synctest.Wait()

				begin := time.Now()
				r.stop()
				if err := <-answered; err != nil {
					t.Errorf("the call that ran at the stop failed: %v", err)
				}
				if err := r.wait(t); err != nil {
					t.Errorf("the runner returned %v, want nil", err)
				}
				if got := time.Since(begin); got != tt.want {
					t.Errorf("the runner returned after %v, want %v", got, tt.want)
				}
				if log.warnings() != 0 {
					t.Errorf("unexpected warnings:\n%s", log)
				}
			})
		})
	}
}

func TestStdioIdle(t *testing.T) {
	for _, version := range []string{"2025-11-25", "2026-07-28"} {
		t.Run(version, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, _ := startSession(t, newWaiter().server, nil, version)
				synctest.Wait()
				begin := time.Now()
				r.stop()
				if err := r.wait(t); err != nil {
					t.Errorf("the runner returned %v, want nil", err)
				}
				if got := time.Since(begin); got != 0 {
					t.Errorf("an idle session took %v to stop", got)
				}
			})
		})
	}
}

func TestStdioDrainTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const timeout = 3 * time.Second
		w := newWaiter()
		defer w.release()
		late := 0
		addTool(w.server, "late", func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			late++
			return &mcp.CallToolResult{}, nil
		})
		logger, log := newLog()
		r, cs := startSession(t, w.server, &StdioOptions{DrainTimeout: timeout, Logger: logger}, "2025-11-25")
		call(t.Context(), w, cs)

		begin := time.Now()
		r.stop()
		synctest.Wait()
		if _, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "late"}); err == nil || !strings.Contains(err.Error(), "shutting down") {
			t.Errorf("a call after the stop returned %v, want a shutting down error", err)
		}
		if err := r.wait(t); err != nil {
			t.Errorf("the runner returned %v, want nil", err)
		}
		if got := time.Since(begin); got != timeout {
			t.Errorf("the runner returned after %v, want %v", got, timeout)
		}
		if log.warnings() != 1 {
			t.Errorf("want one warning, got:\n%s", log)
		}
		if late != 0 {
			t.Error("the handler of a call sent after the stop ran")
		}
	})
}

// A stop concerns its own session, not the others the server has.
func TestStdioSharedServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWaiter()
		first, _ := startSession(t, w.server, nil, "2025-11-25")
		second, cs := startSession(t, w.server, nil, "2025-11-25")
		answer := call(t.Context(), w, cs)

		begin := time.Now()
		first.stop()
		if err := first.wait(t); err != nil || time.Since(begin) != 0 {
			t.Errorf("the idle session returned %v after %v, want nil at once", err, time.Since(begin))
		}
		w.release()
		if got := receive(t, answer); got != "done" {
			t.Errorf("the call of the other session returned %q, want its answer", got)
		}
		if got := receive(t, call(t.Context(), w, cs)); got != "done" {
			t.Errorf("a later call of the other session returned %q, want its answer", got)
		}
		second.stop()
	})
}

func TestStdioClientLeaves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := mcp.NewServer(&mcp.Implementation{Name: "server", Version: "v0"}, nil)
		addTool(s, "obedient", func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
		r, client := startRaw(t, s, "obedient", nil)
		r.stop()
		synctest.Sleep(time.Second)
		if isClosed(r.ended) {
			t.Error("the runner returned while the call ran")
		}
		begin := time.Now()
		_ = client.Close()
		if err := r.wait(t); err != nil || time.Since(begin) != 0 {
			t.Errorf("the runner returned %v, %v after the client left; want nil at once", err, time.Since(begin))
		}
	})
}

// startRaw serves s in memory and calls a tool with raw messages, because Close of
// a go-sdk client waits for its own calls. It returns once the tool runs.
func startRaw(tb testing.TB, s *mcp.Server, tool string, opts *StdioOptions) (*runner, net.Conn) {
	tb.Helper()
	client, server := net.Pipe()
	r := start(tb, func(ctx context.Context) error {
		return Stdio(ctx, s, on(&mcp.IOTransport{Reader: server, Writer: server}, opts))
	})
	go func() { _, _ = io.Copy(io.Discard, client) }()
	for _, line := range []string{
		initialize,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"` + tool + `"}}`,
	} {
		send(tb, client, line)
	}
	synctest.Wait()
	return r, client
}

func send(tb testing.TB, client io.Writer, line string) {
	tb.Helper()
	if _, err := io.WriteString(client, line+"\n"); err != nil {
		tb.Fatal(err)
	}
}

// The SDK does not cancel the handler of a notification when the client leaves.
func TestStdioStuckNotification(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const timeout = 3 * time.Second
		release := make(chan struct{})
		defer close(release)
		s := mcp.NewServer(&mcp.Implementation{Name: "server", Version: "v0"}, &mcp.ServerOptions{
			InitializedHandler: func(context.Context, *mcp.InitializedRequest) { <-release },
		})
		r, client := startRaw(t, s, "none", &StdioOptions{DrainTimeout: timeout})
		begin := time.Now()
		_ = client.Close()
		if err := r.wait(t); err != nil || time.Since(begin) != timeout {
			t.Errorf("the runner returned %v after %v, want nil after %v", err, time.Since(begin), timeout)
		}
	})
}

// cancelled takes back the call that startRaw sends.
const cancelled = `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":2}}`

// The session breaks while a tool runs that ignores its context.
func TestStdioStuckTool(t *testing.T) {
	const timeout = 3 * time.Second
	tests := []struct {
		name     string
		line     string // sent first, if any
		open     bool   // stdin stays open
		then     func(*runner, *waiter)
		want     time.Duration
		ok       bool
		warnings int
	}{
		{"stdin closed", "", false, func(*runner, *waiter) {}, timeout, true, 1},
		{"call cancelled, then stdin closed", cancelled, false, func(*runner, *waiter) {}, timeout, true, 1},
		{"no message", "nonsense", true, func(*runner, *waiter) {}, timeout, false, 1},
		{"no message, then the tool returns", "nonsense", true, func(_ *runner, w *waiter) { w.release() }, time.Second, false, 0},
		{"stdin closed, then a stop", "", false, func(r *runner, _ *waiter) { r.stop() }, timeout, true, 1},
		{"stdin closed, then the tool returns", "", false, func(_ *runner, w *waiter) { w.release() }, time.Second, true, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWaiter()
				defer w.release()
				logger, log := newLog()
				r, client := startRaw(t, w.server, "wait", &StdioOptions{DrainTimeout: timeout, Logger: logger})
				defer func() { _ = client.Close() }()
				begin := time.Now()
				if tt.line != "" {
					send(t, client, tt.line)
					synctest.Wait()
				}
				if !tt.open {
					_ = client.Close()
				}
				time.AfterFunc(time.Second, func() { tt.then(r, w) })
				if err := r.wait(t); (err == nil) != tt.ok {
					t.Errorf("the runner returned %v, want ok %t", err, tt.ok)
				}
				if got := time.Since(begin); got != tt.want {
					t.Errorf("the runner returned after %v, want %v", got, tt.want)
				}
				if log.warnings() != tt.warnings {
					t.Errorf("want %d warnings, got:\n%s", tt.warnings, log)
				}
			})
		})
	}
}

// A client with keepalive closes a session that does not answer its ping.
func TestStdioPing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWaiter()
		defer w.release()
		r, cs := startSession(t, w.server, nil, "2025-11-25")
		answer := call(t.Context(), w, cs)
		r.stop()
		synctest.Wait()
		if err := cs.Ping(t.Context(), nil); err != nil {
			t.Errorf("a ping during the drain returned %v", err)
		}
		w.release()
		if got := receive(t, answer); got != "done" {
			t.Errorf("the call that ran at the stop returned %q, want its answer", got)
		}
	})
}

// A tool can wait for the progress its client reports.
func TestStdioNotification(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		heard := make(chan struct{})
		s := mcp.NewServer(&mcp.Implementation{Name: "server", Version: "v0"}, &mcp.ServerOptions{
			ProgressNotificationHandler: func(context.Context, *mcp.ProgressNotificationServerRequest) { close(heard) },
		})
		addTool(s, "listen", func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			text := "heard"
			select {
			case <-heard:
			case <-time.After(time.Second):
				text = "nothing heard"
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
		})
		r, cs := startSession(t, s, nil, "2025-11-25")
		answer := callTool(t.Context(), cs, "listen")
		synctest.Wait()
		r.stop()
		synctest.Wait()
		if err := cs.NotifyProgress(t.Context(), &mcp.ProgressNotificationParams{ProgressToken: 1, Progress: 1}); err != nil {
			t.Error(err)
		}
		if got := receive(t, answer); got != "heard" {
			t.Errorf("the call that ran at the stop returned %q, want it to hear of the progress", got)
		}
	})
}

// The transport Stdio reads from keeps the line limit of the one it was given.
func TestStdioLineLimit(t *testing.T) {
	in := io.NopCloser(strings.NewReader(initialize + "\n"))
	transport := &mcp.IOTransport{Reader: in, Writer: keepOpen{io.Discard}, MaxLineLength: 10}
	if err := Stdio(t.Context(), newWaiter().server, on(transport, nil)); err == nil {
		t.Error("a line over the limit is not an error")
	}
}

// brokenTransport fails to connect with dial, or else connects and fails to read
// with read.
type brokenTransport struct{ dial, read error }

func (b brokenTransport) Connect(context.Context) (mcp.Connection, error) { return b, b.dial }

func (b brokenTransport) Read(context.Context) (jsonrpc.Message, error) { return nil, b.read }

func (brokenTransport) Write(context.Context, jsonrpc.Message) error { return nil }

func (brokenTransport) Close() error { return nil }

func (brokenTransport) SessionID() string { return "" }

func TestStdioFails(t *testing.T) {
	broken := errors.New("broken")
	for name, transport := range map[string]brokenTransport{"connect": {dial: broken}, "read": {read: broken}} {
		t.Run(name, func(t *testing.T) {
			if err := Stdio(t.Context(), newWaiter().server, on(transport, nil)); !errors.Is(err, broken) {
				t.Errorf("Stdio returned %v, want the error of the transport", err)
			}
		})
	}
}

// startStdio runs Stdio on pipes that replace os.Stdin and os.Stdout, so a test
// that calls it cannot run in parallel. It returns the client's ends.
func startStdio(tb testing.TB, s *mcp.Server) (r *runner, client *os.File, answers *bufio.Reader) {
	tb.Helper()
	in, client := pipe(tb)
	read, out := pipe(tb)
	stdin, stdout := os.Stdin, os.Stdout
	tb.Cleanup(func() { os.Stdin, os.Stdout = stdin, stdout })
	os.Stdin, os.Stdout = in, out
	r = start(tb, func(ctx context.Context) error { return Stdio(ctx, s, nil) })
	return r, client, bufio.NewReader(read)
}

// wantAnswer reads the next line and checks that it answers the request with id.
func wantAnswer(tb testing.TB, answers *bufio.Reader, id string) {
	tb.Helper()
	line, err := answers.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, `{"jsonrpc":"2.0","id":`+id+`,"result":`) {
		tb.Fatalf("the next line on stdout is %q, %v; want the answer to request %s", line, err, id)
	}
}

func TestStdio(t *testing.T) {
	r, client, answers := startStdio(t, newWaiter().server)
	send(t, client, initialize)
	wantAnswer(t, answers, "1")
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.wait(t); err != nil {
		t.Errorf("the runner returned %v after the client closed stdin, want nil", err)
	}
	if _, err := os.Stdout.WriteString("bye\n"); err != nil {
		t.Errorf("the runner closed stdout: %v", err)
	}
}

// The other tests of a stop run on an in-memory transport.
func TestStdioStop(t *testing.T) {
	w := newWaiter()
	t.Cleanup(w.release)
	r, client, answers := startStdio(t, w.server)
	send(t, client, initialize)
	wantAnswer(t, answers, "1")
	send(t, client, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	send(t, client, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"wait"}}`)
	<-w.started
	r.stop()
	w.release()
	wantAnswer(t, answers, "2")
	if err := r.wait(t); err != nil {
		t.Errorf("the runner returned %v, want nil", err)
	}
}

// The default is written out here as the documentation states it.
func TestDefaultDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWaiter()
		defer w.release()
		logger, _ := newLog()
		r, _ := startRaw(t, w.server, "wait", &StdioOptions{Logger: logger})
		begin := time.Now()
		r.stop()
		<-r.ended
		if got := time.Since(begin); got != 8*time.Second {
			t.Errorf("the runner gave up after %v, want 8s", got)
		}
	})
}

func TestStdioNilServer(t *testing.T) {
	if err := Stdio(t.Context(), nil, nil); err == nil {
		t.Error("a nil server is not an error")
	}
}

// initialize is the first message of a session.
const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"client","version":"v0"}}}`

func pipe(tb testing.TB) (r, w *os.File) {
	tb.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		_ = r.Close()
		_ = w.Close()
	})
	return r, w
}
