//go:build !windows

package serve

import (
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

const (
	errRefused = syscall.ECONNREFUSED
	socketMode = 0o600
)

// bind listens on path with mode 0600 from the first moment the path exists. It
// binds in a directory only this user can enter and renames the socket, because
// the umask belongs to the whole process.
func bind(path string) (net.Listener, fs.FileInfo, error) {
	dir, err := os.MkdirTemp(filepath.Dir(path), ".s")
	if err != nil {
		return nil, nil, err
	}
	tmp := filepath.Join(dir, "s")
	defer func() {
		_ = os.Remove(tmp) // still there only after an error
		_ = os.Remove(dir)
	}()
	ln, err := listenUnix(tmp)
	if err != nil {
		return nil, nil, err
	}
	own, err := publish(tmp, path)
	if err != nil {
		_ = ln.Close()
		return nil, nil, err
	}
	return ln, own, nil
}

func publish(tmp, path string) (fs.FileInfo, error) {
	if err := os.Chmod(tmp, socketMode); err != nil {
		return nil, err
	}
	own, err := os.Lstat(tmp)
	if err != nil {
		return nil, err
	}
	return own, os.Rename(tmp, path)
}
