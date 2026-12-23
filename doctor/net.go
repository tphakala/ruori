package doctor

import (
	"context"
	"crypto/tls"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/tphakala/ruori/redact"
)

// wantAddr is the detail for an address that cannot be dialed as it was meant:
// net.Dial takes one without a host as this machine.
const wantAddr = "want an address with a host and a port, such as example.com:443 or [2001:db8::1]:443"

// DNS returns a probe that looks host up and lists its addresses. host has no
// port. An IP address, with or without brackets, passes without a lookup.
//
// Leave it out when the server uses a proxy.
func DNS(host string) func(context.Context) (Status, string) {
	return func(ctx context.Context) (Status, string) {
		if isAddress(host) {
			return Pass, "an IP address, no lookup needed"
		}
		addrs, err := net.DefaultResolver.LookupHost(ctx, host)
		if err != nil {
			return Fail, redact.Reason(err)
		}
		return Pass, strings.Join(addrs, ", ")
	}
}

// isAddress reports whether host is an IP address, with or without brackets.
func isAddress(host string) bool {
	if inner, ok := strings.CutPrefix(host, "["); ok {
		if host, ok = strings.CutSuffix(inner, "]"); !ok {
			return false
		}
	}
	_, err := netip.ParseAddr(host)
	return err == nil
}

// TCP returns a probe that connects to addr, a host and a port, and names the
// address that answered. For a host with several addresses one is enough.
//
// It connects directly. Leave it out when the server uses a proxy.
func TCP(addr string) func(context.Context) (Status, string) {
	return func(ctx context.Context) (Status, string) {
		if !complete(addr) {
			return Fail, wantAddr
		}
		conn, err := new(net.Dialer).DialContext(ctx, "tcp", addr)
		if err != nil {
			return Fail, redact.Reason(err)
		}
		defer func() { _ = conn.Close() }()
		return Pass, "connected to " + conn.RemoteAddr().String()
	}
}

// TLS returns a probe that makes a TLS handshake with addr, a host and a port,
// and shows the TLS version and the day (UTC) the server's certificate expires.
// Pass the same settings as in the server's own HTTP client, so that the probe
// verifies what the client does; nil means the defaults. The result is a warning
// when the connection has no verified certificate chain, as with
// InsecureSkipVerify, also when a callback of the config checks the certificate.
// TLS copies the config when it is called, and leaves its session cache out, so
// that each run sees the certificate the server has now. Do not call it while a
// client with the same config makes its first request, because a
// [net/http.Transport] can change the config then.
//
// It connects directly. Leave it out when the server uses a proxy. With TLS 1.3
// it passes although the peer refuses a missing client certificate, because the
// handshake has ended here before the peer does.
func TLS(addr string, config *tls.Config) func(context.Context) (Status, string) {
	config = config.Clone() // nil stays nil
	if config != nil {
		config.ClientSessionCache = nil
	}
	return func(ctx context.Context) (Status, string) {
		if !complete(addr) {
			return Fail, wantAddr
		}
		conn, err := (&tls.Dialer{Config: config}).DialContext(ctx, "tcp", addr)
		if err != nil {
			return Fail, redact.Reason(err)
		}
		defer func() { _ = conn.Close() }()
		secure, ok := conn.(*tls.Conn)
		if !ok { // tls.Dialer always returns one (crypto/tls/tls.go:230, Go 1.27.5)
			return Fail, "no TLS connection"
		}
		state := secure.ConnectionState()
		return describe(&state)
	}
}

// describe is the result of TLS for the state of a successful handshake, which
// has the server's certificate. VerifiedChains has a chain when crypto/tls
// verified that certificate (crypto/tls/handshake_client.go:1193, Go 1.27.5).
func describe(state *tls.ConnectionState) (status Status, detail string) {
	version := tls.VersionName(state.Version)
	expires := "expires " + state.PeerCertificates[0].NotAfter.UTC().Format(time.DateOnly)
	if len(state.VerifiedChains) == 0 {
		return Warn, version + ", certificate not verified, " + expires
	}
	return Pass, version + ", certificate " + expires
}

func complete(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	return err == nil && host != "" && port != ""
}
