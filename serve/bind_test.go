//go:build !windows

package serve

import (
	"os"
	"testing"
)

// The mode is set before the socket gets its path. Here the rename fails.
func TestPublishMode(t *testing.T) {
	t.Chdir(t.TempDir())
	leaveStale(t, socket)
	if err := os.Chmod(socket, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir("dir", 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := publish(socket, "dir"); err == nil {
		t.Fatal("publish returned no error for a directory")
	}
	if info, err := os.Lstat(socket); err != nil || info.Mode().Perm() != socketPerm {
		t.Errorf("before the rename the socket is %v, %v; want mode %v", info, err, socketPerm)
	}
}

// The next process can get the same file number for its socket, so a second Close
// must not look at the path again. Here the file is the same one, moved aside
// during the first Close.
func TestSocketRemovedOnce(t *testing.T) {
	t.Chdir(t.TempDir())
	inner, own, err := bind(socket)
	if err != nil {
		t.Fatal(err)
	}
	ln := newSocketListener(inner, socket, own)
	if err := os.Rename(socket, "aside"); err != nil {
		t.Fatal(err)
	}
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename("aside", socket); err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
	if _, err := os.Lstat(socket); err != nil {
		t.Errorf("a second Close removed the file: %v", err)
	}
}

func TestBindFails(t *testing.T) {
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
