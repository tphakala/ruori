// Package sockerr holds the numbers of the socket errors ruori tells apart. The
// constants of package syscall with these names are other numbers than the ones
// Winsock returns (syscall/types_windows.go, Go 1.27.5).
package sockerr

import "syscall"

// The errors, for errors.Is: WSAECONNREFUSED, WSAECONNRESET, WSAEHOSTUNREACH,
// WSAENETUNREACH and WSAETIMEDOUT.
const (
	ErrRefused         = syscall.Errno(10061)
	ErrReset           = syscall.WSAECONNRESET
	ErrHostUnreachable = syscall.Errno(10065)
	ErrNetUnreachable  = syscall.Errno(10051)
	ErrTimedOut        = syscall.Errno(10060)
)
