package redact_test

import "syscall"

// The numbers Winsock returns: WSAEHOSTUNREACH, WSAENETUNREACH and WSAETIMEDOUT.
const (
	errSystemHostUnreachable = syscall.Errno(10065)
	errSystemNetUnreachable  = syscall.Errno(10051)
	errSystemTimedOut        = syscall.Errno(10060)
)
