package policy

import (
	"context"
	"log/slog"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// lockProbe is the writer behind a server's logger. On every write it records
// whether the registry's write lock was free at that moment.
type lockProbe struct {
	reg     *registry
	writes  int
	blocked int
}

func (p *lockProbe) Write(b []byte) (int, error) {
	p.writes++
	if p.reg.mu.TryLock() {
		p.reg.mu.Unlock()
	} else {
		p.blocked++
	}
	return len(b), nil
}

// Install calls into the caller's server, which runs the server's logger. A
// logger that reaches back into the registrar (Finish takes the write lock)
// would deadlock if Install still held the registry lock there.
func TestInstallCallsIntoTheServerWithoutTheLock(t *testing.T) {
	r, err := NewRegistrar(&Policy{Classes: []Class{Read}})
	if err != nil {
		t.Fatalf("NewRegistrar: %v", err)
	}
	// The SDK accepts this name but logs it as invalid through the server's
	// logger (go-sdk v1.8.0 mcp/server.go:316-318, v1.9.1 :339-341), so the
	// logger runs while Install adds the tool.
	AddTool(r, Read, &mcp.Tool{Name: "list hosts", Annotations: AnnotateRead("Hosts")},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{}, nil, nil
		})
	if err := r.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}

	probe := &lockProbe{reg: r.registry()}
	s := mcp.NewServer(&mcp.Implementation{Name: "probe", Version: "v0"},
		&mcp.ServerOptions{Logger: slog.New(slog.NewTextHandler(probe, nil))})
	r.Install(s)

	if probe.writes == 0 {
		t.Fatal("the server logged nothing during Install, so the lock was never probed")
	}
	if probe.blocked != 0 {
		t.Fatalf("the registry lock was held during %d of %d calls into the server", probe.blocked, probe.writes)
	}
}
