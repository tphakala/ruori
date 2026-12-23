package doctor

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

// TestTLS makes each connection of the table with an HTTP client too, to check
// that the probe verifies what that client does with the same config.
func TestTLS(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate()) // for 127.0.0.1 and example.com, until 2084-01-29

	tests := []struct {
		name   string
		config *tls.Config
		status Status
		detail string
	}{
		{"trusted", &tls.Config{RootCAs: roots}, Pass, "TLS 1.3, certificate expires 2084-01-29"},
		{"own server name", &tls.Config{RootCAs: roots, ServerName: "example.com"}, Pass, "TLS 1.3, certificate expires 2084-01-29"},
		{"another server name", &tls.Config{RootCAs: roots, ServerName: "example.net"}, Fail, "TLS certificate is for another host name"},
		{"no config", nil, Fail, "TLS certificate signed by an unknown authority"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, detail := TLS(addr, tt.config)(t.Context())
			if status != tt.status || detail != tt.detail {
				t.Errorf("TLS = %s %q, want %s %q", status, detail, tt.status, tt.detail)
			}
			transport := &http.Transport{TLSClientConfig: tt.config}
			defer transport.CloseIdleConnections()
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+addr, http.NoBody)
			if err != nil {
				t.Fatal(err)
			}
			res, err := transport.RoundTrip(req)
			if err == nil {
				_ = res.Body.Close()
			}
			if (err == nil) != (status != Fail) {
				t.Errorf("the probe says %s, the HTTP client %v", status, err)
			}
		})
	}

	// crypto/tls leaves VerifiedChains empty when it did not verify the
	// certificate, so clearing the field gives the state of such a handshake.
	t.Run("not verified", func(t *testing.T) {
		conn, err := (&tls.Dialer{Config: &tls.Config{RootCAs: roots}}).DialContext(t.Context(), "tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		secure, ok := conn.(*tls.Conn)
		if !ok {
			t.Fatalf("a %T, want a *tls.Conn", conn)
		}
		state := secure.ConnectionState()
		const verified, not = "TLS 1.3, certificate expires 2084-01-29", "TLS 1.3, certificate not verified, expires 2084-01-29"
		if status, detail := describe(&state); status != Pass || detail != verified {
			t.Errorf("describe = %s %q, want pass %q", status, detail, verified)
		}
		state.VerifiedChains = nil
		if status, detail := describe(&state); status != Warn || detail != not {
			t.Errorf("describe without a verified chain = %s %q, want warn %q", status, detail, not)
		}
	})
}

// noSessions is a session cache that must not be asked for a session.
type noSessions struct{ t *testing.T }

func (c noSessions) Get(string) (*tls.ClientSessionState, bool) {
	c.t.Error("the probe looked for a session to resume")
	return nil, false
}

func (noSessions) Put(string, *tls.ClientSessionState) {}

// A resumed session would show the certificate of an earlier handshake.
func TestTLSResumesNothing(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	cache := noSessions{t}
	config := &tls.Config{RootCAs: roots, ClientSessionCache: cache}
	if status, detail := TLS(srv.Listener.Addr().String(), config)(t.Context()); status != Pass {
		t.Errorf("TLS = %s %q, want pass", status, detail)
	}
	if config.ClientSessionCache != cache {
		t.Error("the probe changed the config it was given")
	}
}

func TestTCP(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	addr := srv.Listener.Addr().String()
	if status, detail := TCP(addr)(t.Context()); status != Pass || detail != "connected to "+addr {
		t.Errorf("TCP(%q) = %s %q, want pass and the address", addr, status, detail)
	}
	// The detail names the address that answered. It prints differently from this
	// IPv4-mapped form of it.
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	mapped := net.JoinHostPort("::ffff:127.0.0.1", port)
	if status, detail := TCP(mapped)(t.Context()); status != Pass || detail != "connected to "+addr {
		t.Errorf("TCP(%q) = %s %q, want pass and %q", mapped, status, detail, addr)
	}
	srv.Close()
	if status, detail := TCP(addr)(t.Context()); status != Fail || detail != "connection refused" {
		t.Errorf("TCP on a closed port = %s %q, want fail and connection refused", status, detail)
	}
}

// TCP and TLS give their context to the dialer.
func TestCancelled(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for name, probe := range map[string]func(context.Context) (Status, string){"TCP": TCP(addr), "TLS": TLS(addr, nil)} {
		if status, detail := probe(ctx); status != Fail || detail != "request cancelled" {
			t.Errorf("%s with a cancelled context = %s %q, want fail and request cancelled", name, status, detail)
		}
	}
}

// TestAddress has addresses that must not be dialed. net.Dial takes the first as a
// port of this machine, so a forgotten setting could pass.
func TestAddress(t *testing.T) {
	for _, addr := range []string{":443", "127.0.0.1:", "127.0.0.1"} {
		for name, probe := range map[string]func(context.Context) (Status, string){"TCP": TCP(addr), "TLS": TLS(addr, nil)} {
			if status, detail := probe(t.Context()); status != Fail || detail != wantAddr {
				t.Errorf("%s(%q) = %s %q, want fail and %q", name, addr, status, detail, wantAddr)
			}
		}
	}
}

// answerDNS answers one query on conn with 192.0.2.1 for A and 2001:db8::1 for
// AAAA. conn is a stream, so each message has its length in front.
func answerDNS(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	var length uint16
	if binary.Read(conn, binary.BigEndian, &length) != nil {
		return
	}
	query := make([]byte, length)
	if _, err := io.ReadFull(conn, query); err != nil {
		return
	}
	// The question follows the 12 bytes of the header: a name that ends in a
	// zero byte, then the type and the class.
	end := 12 + bytes.IndexByte(query[12:], 0) + 5
	kind := query[end-3]
	rdlength, address := byte(4), "192.0.2.1"
	if kind == 28 { // AAAA
		rdlength, address = 16, "2001:db8::1"
	}
	data := append([]byte{0, rdlength}, netip.MustParseAddr(address).AsSlice()...)
	msg := slices.Concat(
		[]byte{query[0], query[1], 0x81, 0x80, 0, 1, 0, 1, 0, 0, 0, 0},
		query[12:end],
		[]byte{0xc0, 12, 0, kind, 0, 1, 0, 0, 0, 60}, // the name, type, class and TTL
		data)
	size := uint16(len(msg) & math.MaxUint16)
	_, _ = conn.Write(append(binary.BigEndian.AppendUint16(nil, size), msg...))
}

func TestDNS(t *testing.T) {
	// Every query goes to answerDNS, so the test needs no network and no entry in
	// a hosts file, and a broken check asks nothing outside this process.
	resolver := net.DefaultResolver
	t.Cleanup(func() { net.DefaultResolver = resolver })
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		if err := ctx.Err(); err != nil {
			return nil, err // as a dialer does
		}
		client, server := net.Pipe()
		go answerDNS(server)
		return client, nil
	}}

	const literal = "an IP address, no lookup needed"
	for host, want := range map[string]Result{
		"192.0.2.1":     {Status: Pass, Detail: literal},
		"[2001:db8::1]": {Status: Pass, Detail: literal},
		"":              {Status: Fail, Detail: "host name not found"}, // no lookup either
		"[2001:db8::1":  {Status: Fail, Detail: "host name not found"},
	} {
		if status, detail := DNS(host)(t.Context()); status != want.Status || detail != want.Detail {
			t.Errorf("DNS(%q) = %s %q, want %s %q", host, status, detail, want.Status, want.Detail)
		}
	}

	status, detail := DNS("api.example.com")(t.Context())
	addrs := strings.Split(detail, ", ")
	slices.Sort(addrs) // the resolver orders them by what this machine can reach
	if status != Pass || !slices.Equal(addrs, []string{"192.0.2.1", "2001:db8::1"}) {
		t.Errorf("DNS(api.example.com) = %s %q, want pass and both addresses", status, detail)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if status, detail := DNS("api.example.com")(ctx); status != Fail || detail != "request cancelled" {
		t.Errorf("DNS with a cancelled context = %s %q, want fail and request cancelled", status, detail)
	}
}
