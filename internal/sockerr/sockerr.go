//go:build !windows

// Package sockerr holds the numbers of the socket errors ruori tells apart. On
// Windows the constants of package syscall with these names are other numbers
// than the ones Winsock returns (syscall/types_windows.go, Go 1.27.5).
package sockerr

import "syscall"

// The errors, for errors.Is.
const (
	ErrRefused         = syscall.ECONNREFUSED
	ErrReset           = syscall.ECONNRESET
	ErrHostUnreachable = syscall.EHOSTUNREACH
	ErrNetUnreachable  = syscall.ENETUNREACH
	ErrTimedOut        = syscall.ETIMEDOUT
)
