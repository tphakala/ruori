package serve

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"syscall"
)

// errRefused is WSAECONNREFUSED. syscall.ECONNREFUSED is another value here.
const errRefused = syscall.Errno(10061)

// bind listens on path. Windows has no file modes to set.
func bind(path string) (net.Listener, fs.FileInfo, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}
	ln, err := listenUnix(path)
	if err != nil {
		return nil, nil, err
	}
	own, err := os.Lstat(path)
	if err != nil {
		_ = ln.Close()
		return nil, nil, err
	}
	return ln, own, nil
}
