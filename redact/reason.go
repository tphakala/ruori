package redact

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"

	"github.com/tphakala/ruori/fence"
	"github.com/tphakala/ruori/internal/sockerr"
)

const unknownReason = "request failed"

// Reason describes an error of a request in fixed text, for a log or a tool
// result: "connection refused", "host name not found", "request timed out". It
// copies nothing out of err, whose text can hold a URL with a credential, so an
// error it does not know is "request failed". docs/design/redact.md lists the
// texts. A nil err is "".
//
// A server checks its own errors first, such as the status its API returned, and
// calls Reason for the rest.
func Reason(err error) (reason string) {
	if err == nil {
		return ""
	}
	defer func() {
		if recover() != nil { // an Is, As, Unwrap or Timeout method of the chain
			reason = unknownReason
		}
	}()
	// A nil pointer in the chain would panic in its own Unwrap.
	err = fence.Inspectable(err)
	for _, known := range reasons {
		if known.matches(err) {
			return known.text
		}
	}
	return unknownReason
}

// reasons is in order: the first match counts. What is specific comes before
// what wraps it.
var reasons = []struct {
	text    string
	matches func(error) bool
}{
	{"request cancelled", matches(context.Canceled)},
	{"host name not found", func(err error) bool {
		e, ok := errors.AsType[*net.DNSError](err)
		return ok && e.IsNotFound
	}},
	{"DNS lookup failed", holds[*net.DNSError]},
	{"TLS certificate signed by an unknown authority", holds[x509.UnknownAuthorityError]},
	{"TLS certificate is for another host name", holds[x509.HostnameError]},
	{"TLS certificate expired or not valid yet", func(err error) bool {
		e, ok := errors.AsType[x509.CertificateInvalidError](err)
		return ok && e.Reason == x509.Expired
	}},
	{"TLS certificate verification failed", holds[*tls.CertificateVerificationError]},
	{"the peer does not speak TLS", func(err error) bool {
		return holds[tls.RecordHeaderError](err) || errors.Is(err, http.ErrSchemeMismatch)
	}},
	{"the peer refused the TLS connection", func(err error) bool {
		e, ok := errors.AsType[*net.OpError](err)
		return ok && e.Op == "remote error" // a TLS alert (crypto/tls/conn.go, Go 1.27.5)
	}},
	{"request timed out", func(err error) bool {
		return timedOut(err) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, sockerr.ErrTimedOut)
	}},
	{"connection refused", matches(sockerr.ErrRefused)},
	{"connection reset", matches(sockerr.ErrReset)},
	{"host or network unreachable", matches(sockerr.ErrHostUnreachable, sockerr.ErrNetUnreachable)},
	{"connection closed early", matches(io.EOF, io.ErrUnexpectedEOF)},
	{"invalid URL", func(err error) bool {
		e, ok := errors.AsType[*url.Error](err)
		return ok && e.Op == "parse"
	}},
	{"network error", func(err error) bool { return holds[*url.Error](err) || holds[*net.OpError](err) }},
}

// timedOut reports whether a net.Error of the chain has Timeout. The first one,
// often a *url.Error, does not ask what is wrapped below its cause.
func timedOut(err error) bool {
	const most = 100 // of them in one chain; an As method can make up more
	for range most {
		e, ok := errors.AsType[net.Error](err)
		if !ok || e.Timeout() {
			return ok
		}
		err = fence.Inspectable(errors.Unwrap(e)) // a nil pointer can stand below e
	}
	return false
}

// matches reports whether an error is one of the targets.
func matches(targets ...error) func(error) bool {
	return func(err error) bool {
		return slices.ContainsFunc(targets, func(target error) bool { return errors.Is(err, target) })
	}
}

func holds[T error](err error) bool {
	_, ok := errors.AsType[T](err)
	return ok
}
