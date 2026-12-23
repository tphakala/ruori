package serve

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/tphakala/ruori/internal/sockerr"
)

const (
	dialTimeout = time.Second

	// maxSocketPath is the longest path the kernel takes, without the final NUL.
	maxSocketPath = len(syscall.RawSockaddrUnix{}.Path) - 1
)

// Unix is [HTTP] on a unix socket at path, which only the user of the process can
// open. The mode of the file is the access control, so Token is not required. On
// Windows the ACL of the directory is.
//
// A socket left behind by a process that died is replaced. A path that holds a
// live server or anything but a socket is an error. The file is removed on
// return, unless another process has replaced it.
func Unix(ctx context.Context, path string, opts *HTTPOptions) error {
	o, err := opts.resolve()
	if err != nil {
		return err
	}
	if err := checkName(path); err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	if err := checkFree(ctx, path); err != nil {
		return unlessStopped(ctx, fmt.Errorf("serve: %w", err))
	}
	ln, own, err := bind(path)
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	o.AllowNoToken = true // the mode of the file decides who can connect
	return o.run(ctx, newSocketListener(ln, path, own))
}

// socketListener removes its file when it is closed.
type socketListener struct {
	net.Listener

	remove func()
}

// newSocketListener takes over ln, whose file at path is own.
func newSocketListener(ln net.Listener, path string, own fs.FileInfo) *socketListener {
	return &socketListener{ln, sync.OnceFunc(func() {
		if now, err := os.Lstat(path); err == nil && os.SameFile(own, now) {
			_ = os.Remove(path)
		}
	})}
}

// Close removes the file first. As long as somebody listens on it, no other Unix
// takes the path, so the file that was checked is the one that is removed. A
// later Close leaves the path alone, which can belong to another process by then.
func (l *socketListener) Close() error {
	l.remove()
	return l.Listener.Close()
}

// checkName returns an error for a name no client could dial as a file.
func checkName(name string) error {
	if name == "" || name[0] == '@' { // net reads @ as an abstract socket, which has no mode
		return fmt.Errorf("%q is not a path for a socket", name)
	}
	if len(name) > maxSocketPath {
		return fmt.Errorf("the socket path is too long: %s has %d bytes, the limit is %d", name, len(name), maxSocketPath)
	}
	return nil
}

// checkFree returns an error unless path is absent or a socket nobody listens on.
func checkFree(ctx context.Context, path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode().Type() != fs.ModeSocket {
		return fmt.Errorf("%s exists and is not a socket", path)
	}
	d := net.Dialer{Timeout: dialTimeout}
	conn, err := d.DialContext(ctx, "unix", path)
	if err == nil {
		_ = conn.Close()
		return fmt.Errorf("another process is listening on %s", path)
	}
	if !abandoned(err) {
		return fmt.Errorf("cannot tell whether %s is in use: %w", path, err)
	}
	return nil
}

// abandoned reports whether a failed dial shows that nobody listens: it was
// refused, or a process that was stopping has just removed the file.
func abandoned(dialErr error) bool {
	return errors.Is(dialErr, sockerr.ErrRefused) || errors.Is(dialErr, fs.ErrNotExist)
}

// listenUnix binds name. The caller removes the file.
func listenUnix(name string) (*net.UnixListener, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: name, Net: "unix"})
	if err != nil {
		return nil, err
	}
	ln.SetUnlinkOnClose(false)
	return ln, nil
}
