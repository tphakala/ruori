//go:build !windows

package redact_test

import "syscall"

// The numbers the system gives for these errors, apart from internal/sockerr.
const (
	errSystemHostUnreachable = syscall.EHOSTUNREACH
	errSystemNetUnreachable  = syscall.ENETUNREACH
	errSystemTimedOut        = syscall.ETIMEDOUT
)
