package serve

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The tests bind relative paths in a directory of their own, because the path of
// a temporary directory can be longer than a socket path may be.
const socket = "mcp.sock"

// startUnix runs Unix on socket and returns once it accepts connections.
func startUnix(tb testing.TB, opts *HTTPOptions) *runner {
	tb.Helper()
	r := start(tb, func(ctx context.Context) error { return Unix(ctx, socket, opts) })
	for deadline := time.Now().Add(patience); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if conn, err := dialUnix(tb.Context(), "", ""); err == nil {
			_ = conn.Close()
			return r
		}
		if isClosed(r.ended) {
			tb.Fatalf("Unix returned %v", r.err)
		}
	}
	tb.Fatal("nothing listens on the socket")
	return nil
}

func dialUnix(ctx context.Context, _, _ string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", socket)
}

// leaveStale leaves a socket nobody listens on, as a process that died does.
func leaveStale(tb testing.TB, name string) {
	tb.Helper()
	ln, err := listenUnix(name)
	if err != nil {
		tb.Fatal(err)
	}
	if err := ln.Close(); err != nil {
		tb.Fatal(err)
	}
	if _, err := os.Lstat(name); err != nil {
		tb.Fatalf("no stale socket: %v", err)
	}
}

func TestUnix(t *testing.T) {
	t.Chdir(t.TempDir())
	leaveStale(t, socket)
	w := newWaiter()
	t.Cleanup(w.release)
	r := startUnix(t, &HTTPOptions{Server: always(w.server)})
	cs, _ := connect(t, "http://any-host/mcp", &http.Transport{DialContext: dialUnix})
	answer := call(t.Context(), w, cs)

	r.stop()
	<-time.After(10 * time.Millisecond) // the drain begins
	if err := Unix(t.Context(), socket, &HTTPOptions{Server: always(nil)}); err == nil || !strings.Contains(err.Error(), "another process is listening") {
		t.Errorf("a second start during the drain returned %v, want an error", err)
	}
	w.release()
	if got := receive(t, answer); got != "done" {
		t.Errorf("the call returned %q, want its answer", got)
	}
	if err := r.wait(t); err != nil {
		t.Errorf("the runner returned %v, want nil", err)
	}
	if _, err := os.Lstat(socket); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the socket after the stop: %v, want it gone", err)
	}
}

func TestUnixMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no file modes")
	}
	t.Chdir(t.TempDir())
	startUnix(t, &HTTPOptions{Server: always(nil)})
	info, err := os.Lstat(socket)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != socketPerm {
		t.Errorf("the mode of the socket is %v, want %v", got, socketPerm)
	}
	entries, err := os.ReadDir(".")
	if err != nil || len(entries) != 1 {
		t.Errorf("the directory holds %v, %v; want only the socket", entries, err)
	}
}

// socketPerm repeats the mode in bind.go, which Windows does not build.
const socketPerm fs.FileMode = 0o600

func TestUnixRefuses(t *testing.T) {
	tests := []struct {
		name string
		put  func(testing.TB) // makes the file at socket
		want string
	}{
		{"regular file", func(tb testing.TB) {
			tb.Helper()
			if err := os.WriteFile(socket, []byte("data"), socketPerm); err != nil {
				tb.Fatal(err)
			}
		}, "not a socket"},
		{"symlink to a stale socket", func(tb testing.TB) {
			tb.Helper()
			leaveStale(tb, "other.sock")
			if err := os.Symlink("other.sock", socket); err != nil {
				tb.Skip(err) // Windows needs a privilege for this
			}
		}, "not a socket"},
		{"socket this user cannot open", func(tb testing.TB) {
			tb.Helper()
			if runtime.GOOS == "windows" || os.Getuid() == 0 {
				tb.Skip("the mode of the socket does not keep this user out")
			}
			leaveStale(tb, socket)
			if err := os.Chmod(socket, 0); err != nil {
				tb.Fatal(err)
			}
		}, "cannot tell"},
		{"live server", func(tb testing.TB) {
			tb.Helper()
			startUnix(tb, &HTTPOptions{Server: always(nil)})
		}, "another process is listening"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			tt.put(t)
			before, err := os.Lstat(socket)
			if err != nil {
				t.Fatal(err)
			}
			err = Unix(t.Context(), socket, &HTTPOptions{Server: always(nil)})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Unix returned %v, want an error with %q", err, tt.want)
			}
			if after, err := os.Lstat(socket); err != nil || !os.SameFile(before, after) {
				t.Errorf("the file at the path changed (%v)", err)
			}
		})
	}
}

func TestUnixKeepsForeign(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a socket in use cannot be replaced on Windows")
	}
	t.Chdir(t.TempDir())
	r := startUnix(t, &HTTPOptions{Server: always(nil)})
	leaveStale(t, "other.sock")
	if err := os.Rename("other.sock", socket); err != nil {
		t.Fatal(err)
	}
	r.stop()
	if err := r.wait(t); err != nil {
		t.Error(err)
	}
	if _, err := os.Lstat(socket); err != nil {
		t.Errorf("the socket of another process is gone: %v", err)
	}
}

func TestBindFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bind does not rename on Windows")
	}
	t.Chdir(t.TempDir())
	if err := os.Mkdir("dir", 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := bind("dir"); err == nil { // a file cannot replace a directory
		t.Error("bind returned no error")
	}
	if entries, err := os.ReadDir("."); err != nil || len(entries) != 1 {
		t.Errorf("a failed bind left %v, %v", entries, err)
	}
}

func TestUnixPath(t *testing.T) {
	t.Chdir(t.TempDir())
	// A path that fits, in a directory that leaves no room for the temporary one.
	deep := strings.Repeat("d", maxSocketPath-3)
	if err := os.Mkdir(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	tests := []struct{ name, path, want string }{
		{"empty", "", "not a path"},
		{"abstract", "@mcp", "not a path"},
		{"too long", strings.Repeat("x", maxSocketPath+1), "too long"},
		{"no directory", filepath.Join("missing", "s"), "serve: "},
		{"below a file", filepath.Join("file", "s"), "serve: "},
	}
	if err := os.WriteFile("file", nil, socketPerm); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		tests = append(tests, struct{ name, path, want string }{"no room", filepath.Join(deep, "s"), "too long"})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Unix(t.Context(), tt.path, &HTTPOptions{Server: always(nil)})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Unix returned %v, want an error with %q", err, tt.want)
			}
		})
	}
	if entries, err := os.ReadDir(deep); err != nil || len(entries) != 0 {
		t.Errorf("a failed start left %v, %v", entries, err)
	}
}
