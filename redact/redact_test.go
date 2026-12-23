package redact_test

import (
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tphakala/ruori/redact"
)

func TestRedactSecrets(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		secrets []string
		in      string
		want    string
	}{
		{"every occurrence", []string{"hunter2"}, "hunter2, xhunter2y", "[REDACTED], x[REDACTED]y"},
		{"blank secrets are skipped", []string{"", " \t\n"}, "a b", "a b"},
		{"space around a secret is ignored", []string{" hunter2\n"}, "is hunter2.", "is [REDACTED]."},
		{"a short secret", []string{"a"}, "banana", "b[REDACTED]n[REDACTED]n[REDACTED]"},
		{"a secret inside another", []string{"pass", "my-password"}, "my-password pass", "[REDACTED] [REDACTED]"},
		{"secrets that overlap", []string{"abcd", "cdef"}, "xabcdefx", "x[REDACTED]x"},
		{"a secret that overlaps itself", []string{"aba"}, "xababax", "x[REDACTED]x"},
		{"secrets that touch", []string{"abc", "def"}, "abcdef", "[REDACTED]"},
		{"a secret that is part of a placeholder", []string{"REDACTED", "[", "IP"}, "[x] IP [REDACTED_IP]", "[REDACTED]x] [REDACTED] [REDACTED_IP]"},
		{"invalid UTF-8, as it is and after json.Marshal", []string{"caf\xe9\"!"}, "caf\xe9\"! caf\ufffd\"!", "[REDACTED] [REDACTED]"},
		{"Basic authentication", []string{"user:hunter2"}, "Basic dXNlcjpodW50ZXIy", "Basic [REDACTED]"},
		{"Basic authentication with a password that ends in a space", []string{"user:pw "}, "Basic dXNlcjpwdyA=", "Basic [REDACTED]="},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := redact.New(tc.secrets...).Redact(tc.in); got != tc.want {
				t.Errorf("Redact(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestRedactForms pins the closed list of encoded forms.
func TestRedactForms(t *testing.T) {
	t.Parallel()
	const (
		awkward = "p@ss/w:rd \"x\"&<y>\\z'\u00e4\U0001f600"
		lines   = "a\"\n\x01b"
		slashes = ">>>???"
	)
	var xmlLines strings.Builder
	if err := xml.EscapeText(&xmlLines, []byte(lines)); err != nil {
		t.Fatal(err)
	}
	marshaled, err := json.Marshal(awkward)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, secret, form string }{
		{"JSON", awkward, string(marshaled[1 : len(marshaled)-1])},
		{"JSON without HTML escapes", awkward, "p@ss/w:rd \\\"x\\\"&<y>\\\\z'\u00e4\U0001f600"},
		{"JSON from PHP, unescaped Unicode", awkward, "p@ss\\/w:rd \\\"x\\\"&<y>\\\\z'\u00e4\U0001f600"},
		{"JSON from PHP", awkward, `p@ss\/w:rd \"x\"&<y>\\z'\u00e4\ud83d\ude00`},
		{"%q", lines, strings.Trim(fmt.Sprintf("%q", lines), `"`)},
		{"query", awkward, url.Values{"k": {awkward}}.Encode()[len("k="):]},
		{"path segment", awkward, url.PathEscape(awkward)},
		{"path", awkward, (&url.URL{Path: awkward}).EscapedPath()},
		{"user info", awkward, url.User(awkward).String()},
		{"base64", slashes, base64.StdEncoding.EncodeToString([]byte(slashes))},
		{"base64 for a URL", slashes, base64.URLEncoding.EncodeToString([]byte(slashes))},
		{"HTML", lines, html.EscapeString(lines)},
		{"HTML from PHP", awkward, `p@ss/w:rd &quot;x&quot;&amp;&lt;y&gt;\z&#039;` + "\u00e4\U0001f600"},
		{"XML with names", awkward, `p@ss/w:rd &quot;x&quot;&amp;&lt;y&gt;\z&apos;` + "\u00e4\U0001f600"},
		{"XML with raw quotes", awkward, `p@ss/w:rd "x"&amp;&lt;y&gt;\z'` + "\u00e4\U0001f600"},
		{"XML", lines, xmlLines.String()},
	}
	for _, tc := range cases {
		if got := redact.New(tc.secret).Redact(tc.form); got != "[REDACTED]" {
			t.Errorf("%s: Redact(%q) = %q", tc.name, tc.form, got)
		}
	}
}

// A Redactor that is missing must not turn into no redaction.
func TestWrongUsePanics(t *testing.T) {
	t.Parallel()
	for name, use := range map[string]func(){
		"nil Redactor":                 func() { (*redact.Redactor)(nil).Redact("x") },
		"zero Redactor":                func() { new(redact.Redactor).Redact("x") },
		"zero Redactor with addresses": func() { new(redact.Redactor).WithAddresses() },
		"ReplaceAttr of a zero Redactor": func() {
			new(redact.Redactor).ReplaceAttr(nil, slog.Int("n", 1))
		},
	} {
		func() {
			defer func() {
				if p, ok := recover().(string); !ok || !strings.HasPrefix(p, "redact: ") {
					t.Errorf("%s: recovered %v, want a panic of the package", name, p)
				}
			}()
			use()
		}()
	}
}

func TestRedactUserInfo(t *testing.T) {
	t.Parallel()
	cases := []struct{ in, want string }{
		{"https://user:pw@example.com/a", "https://[REDACTED]@example.com/a"},
		{"https://token@example.com", "https://[REDACTED]@example.com"},
		{"https://user:p@w@example.com", "https://[REDACTED]@example.com"},
		{`{"url":"https:\/\/user:pw@example.com\/a@b"}`, `{"url":"https:\/\/[REDACTED]@example.com\/a@b"}`},
		{"https://example.com?mail=a@b", "https://example.com?mail=a@b"},
		{"https://example.com/a@b https://example.com#a@b", "https://example.com/a@b https://example.com#a@b"},
		{`"https://example.com","a@b"`, `"https://example.com","a@b"`},
		{"<https://example.com>a@b https://example.com<a@b> `https://example.com`,a@b", "<https://example.com>a@b https://example.com<a@b> `https://example.com`,a@b"},
		{`https://example.com\a@b`, `https://example.com\a@b`},
		{"https://@example.com", "https://@example.com"},
		{"https://x:hunter2@example.com", "https://[REDACTED]@example.com"},
		{"user:pw@example.com", "user:pw@example.com"}, // not matched: see Limits
		// A raw "/", "?", "#" or "\" in a password: "svc:ab" is no host and port.
		{"postgres://svc:ab/cd+ef@db.example.com/app", "postgres://[REDACTED]@db.example.com/app"},
		{"x://svc:ab?cd@h x://svc:ab#cd@h x://svc:ab\\cd@h", "x://[REDACTED]@h x://[REDACTED]@h x://[REDACTED]@h"},
		{`{"dsn":"postgres:\/\/svc:ab\/cd@h\/app"}`, `{"dsn":"postgres:\/\/[REDACTED]@h\/app"}`},
		{"x://svc:[REDACTED]/cd@h", "x://[REDACTED]@h"},
		{"x://a:b//c@d x://svc:ab/c@d@h", "x://[REDACTED]@d x://[REDACTED]@h"},
		{"https://example.com:x/p?mail=a@b.example", "https://[REDACTED]@b.example"}, // too much of a broken URL
		// A user name with an "@": "corp.example:Pa55" is no host and port.
		{"smtp://alerts@corp.example:Pa55/w0rd@smtp.corp.example:587", "smtp://[REDACTED]@smtp.corp.example:587"},
		{"smtp://alerts@corp.example:Pa55@smtp.corp.example:587/a@b", "smtp://[REDACTED]@smtp.corp.example:587/a@b"},
		// JSON writes some characters as an escape. "/", "<" and the like end the authority in that form too.
		{`{"proxy":"https://R\u0026D:Pa55w0rd@h/x","p":"https://j\u00e4rvi:2024\u0026Pa55@h"}`, `{"proxy":"https://[REDACTED]@h/x","p":"https://[REDACTED]@h"}`},
		{`"https://\u0026D:Pa55w0rd@h https://h\u002fa@b https://h\u003ca@b https://h\u00zza@b"`, `"https://[REDACTED]@h https://h\u002fa@b https://h\u003ca@b https://h\u00zza@b"`},
		// The "@" of another word or value is not taken.
		{"x://svc:ab/c d@h x://svc:ab/\na@h", "x://svc:ab/c d@h x://svc:ab/\na@h"},
		{"x://a:b/c\n d@h x://a:b/\"a@h <x://a:b/>a@h x://a:b/<a@h `x://a:b/`a@h", "x://a:b/c\n d@h x://a:b/\"a@h <x://a:b/>a@h x://a:b/<a@h `x://a:b/`a@h"},
		// A host and a port, or a host alone.
		{"https://[2001:db8::1]:8080/p?mail=a@example.com", "https://[2001:db8::1]:8080/p?mail=a@example.com"},
		{"https://db.example.com:8080/p?mail=a@example.com", "https://db.example.com:8080/p?mail=a@example.com"},
		{"https://db.example.com:/p?mail=a@example.com", "https://db.example.com:/p?mail=a@example.com"},
		{"https://db.example.com/users/a@example.com", "https://db.example.com/users/a@example.com"},
		// A URL without a host parses, and net/http quotes it.
		{`Get "https:///user:pw@h/a": http: no Host in request URL`, `Get "https:///[REDACTED]@h/a": http: no Host in request URL`},
		{`"https:\/\/\/user:pw@h" ////user@h`, `"https:\/\/\/[REDACTED]@h" ////[REDACTED]@h`},
		{"file:///etc/a@b file:///C:/a@b /// a@b", "file:///etc/a@b file:///C:/a@b /// a@b"},
		{"a@b x:///", "a@b x:///"},
		// A URL that url.Parse cannot read, and other texts of that form.
		{`{"e":"parse \"x:\/\/a:pw\": y"}`, `{"e":"parse \"x:\/\/[REDACTED]\": y"}`},
		{`parse "svc:Pa55//w0rd@h": y, parse "//a:b": y`, `parse "[REDACTED]": y, parse "//[REDACTED]": y`},
		{`parse "tok//en@h": y, parse "PGPASSWORD=S3cret DATABASE_URL=x://a@h": y`, `parse "[REDACTED]": y, parse "[REDACTED]": y`},
		{`parse "x://h/\\": y, parse "x://a:b\\": y`, `parse "x://h/\\": y, parse "x://[REDACTED]": y`},
		{`parse "x://h parse \"y://a:b\": z" z`, `parse "x://h parse \"y://[REDACTED]\": z" z`},
		{`parse "x://h/ parse \"y://a:b\": z": w`, `parse "x://h/ parse \"y://[REDACTED]\": z": w`},
		// No such error, or one without a URL.
		{`{"a":"parse \"x://a","b":"c@d\": y"}`, `{"a":"parse \"x://a","b":"c@d\": y"}`}, // the string ends first
		{`cannot parse "https://h/a@b" as a date, parse "mod@v1.2.3": y`, `cannot parse "https://h/a@b" as a date, parse "mod@v1.2.3": y`},
		{`parse ": x`, `parse ": x`},
		{`parse "https://tok en@h/a": net/url: invalid userinfo`, `parse "https://[REDACTED]": net/url: invalid userinfo`},
		{`parse "http://local host/a": invalid character " " in host name`, `parse "http://local host/a": invalid character " " in host name`},
		{`parse "https://h:80/%zz": x, parse "https://[::1]:80/%zz": x`, `parse "https://h:80/%zz": x, parse "https://[::1]:80/%zz": x`},
		{`parsing time "a@b" as "2006": cannot parse "a@b" as "2006"`, `parsing time "a@b" as "2006": cannot parse "a@b" as "2006"`},
		// The port net/url quotes, also in JSON.
		{`parse "x://h": invalid port ":a b\"c" after host`, `parse "x://h": invalid port "[REDACTED]" after host`},
		{`{"e":"invalid port \":ab\" after host","f":"invalid port \":cd\" after host"}`, `{"e":"invalid port \"[REDACTED]\" after host","f":"invalid port \"[REDACTED]\" after host"}`},
	}
	r := redact.New("hunter2")
	for _, tc := range cases {
		if got := r.Redact(tc.in); got != tc.want {
			t.Errorf("Redact(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// Where the user info ends in a URL that url.Parse cannot read is not known, so
// nothing behind its "//" is left. The texts come from net/url: a new wording in a
// later version of Go fails the test.
func TestRedactURLThatDoesNotParse(t *testing.T) {
	t.Parallel()
	parts := []string{"/", "?", "#", "[", "]", "\\", "%", " ", "\n", `"`, `": `, `\": `, "<", ">", "`", "/x@", "@x:y/", "@x:y#", "/x@y#", "#x@", "//"}
	for _, part := range parts {
		for _, scheme := range []string{"postgres:", " postgres:", "\tpostgres:", `"postgres:`} { // a settings file can leave white space and quotes
			_, err := url.Parse(scheme + "//svc:Pa55" + part + "w0rd@db.example.com/app")
			if err == nil {
				t.Errorf("url.Parse took a password with %q", part)
				continue
			}
			in, start := err.Error(), "parse "+strconv.Quote(scheme+"//[REDACTED]")+": "
			for level := range 4 { // of JSON in JSON
				got := redact.New().Redact(in)
				if !strings.HasPrefix(got, start) || len(got) == len(start) || strings.Contains(got, "Pa55") || strings.Contains(got, "w0rd") {
					t.Errorf("level %d: Redact(%s) = %s, want %s and the reason", level, in, got, start)
				}
				in, start = inJSON(t, in), inJSON(t, start)
			}
		}
	}
}

// inJSON returns s as the inside of a JSON string.
func inJSON(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b[1 : len(b)-1])
}

// Long texts that a quadratic search takes far too long for: many starts of a
// user info in one run without an "@", and many addresses behind a "%3A", whose
// offsets are turned back into those of the text.
func TestRedactLongTexts(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		strings.Repeat("//a:b", 200_000):         strings.Repeat("//a:b", 200_000),
		strings.Repeat("%3A192.0.2.1 ", 100_000): strings.Repeat("%3A[REDACTED_IP] ", 100_000),
	} {
		if got := redact.New().WithAddresses().Redact(in); got != want {
			t.Errorf("Redact(%.40q) = %.80q", in, got)
		}
	}
}

func TestRedactAddresses(t *testing.T) {
	t.Parallel()
	const ip, mac, mail = "[REDACTED_IP]", "[REDACTED_MAC]", "[REDACTED_EMAIL]"
	same := "" // the text stays
	cases := []struct{ in, want string }{
		// IPv4
		{"192.0.2.1:443", ip + ":443"},
		{"192.0.2.0/24", ip + "/24"},
		{"192.0.2.1-192.0.2.9", ip + "-" + ip},
		{"192.0.2.1-9", ip + "-9"},
		{"at 192.0.2.1.", "at " + ip + "."},
		{"db_192.0.2.1_x db-192.0.2.1", "db_" + ip + "_x db-" + ip},
		{"192.0.2.1.example.com", ip + ".example.com"},
		{`gw\n192.0.2.1`, `gw\n` + ip},
		{`gw\t192.0.2.1 gw\r192.0.2.1`, `gw\t` + ip + ` gw\r` + ip},
		{`gw\n::ffff:c000:201 x%20%3A%3Affff%3Ac000%3A201`, `gw\n` + ip + " x%20" + ip},
		{"192.000.002.001", ip},
		{`gw\u003e192.0.2.1\u003c v1.2.3.4`, `gw\u003e` + ip + `\u003c v1.2.3.4`},
		{"1.3.6.1.4.1.9 .1.3.6.1.4", same},
		{"192.0.2.256 192.0.2 1192.0.2.1 192.0.2.0001", same},
		{"127.0.0.1:80 0.0.0.0", same},
		// IPv6
		{"2001:db8::1", ip},
		{"[2001:db8::1]:443", "[" + ip + "]:443"},
		{"fe80::1%eth0/64", ip + "%eth0/64"},
		{"dial 2001:db8::1: refused", "dial " + ip + ": refused"},
		{"2001:db8:0:0:0:0:0:1:443", ip + ":443"},
		{"2001:db8::1-2001:db8::9", ip + "-" + ip},
		{"source:2001:db8::1", "source:" + ip},
		{`gw\n2001:db8::1`, `gw\n` + ip},
		{"::ffff:192.0.2.1 64:ff9b::192.0.2.1", ip + " " + ip},
		{"host:192.0.2.1:2001:db8::", "host:" + ip + ":" + ip},
		{"2001:db8::.1.2.3", ip + ".1.2.3"},
		{"std::string std::dec a::string 1.2.3.4.5a::b", same},
		{"12:34:56 12:34:56.789", same},
		{"::1 [::]:80 ::ffff:127.0.0.1", same},
		// MAC
		{"00:00:5e:00:53:01, 00-00-5E-00-53-01", mac + ", " + mac},
		{"0000.5e00.5301.", mac + "."},
		{"00:00:5e:00:53:01: up", mac + ": up"},
		{"00:00:5e:00:53:01:02 00:00:5e:ef:10:00:00:01", mac + " " + mac},
		{"00-00-5e-00-53-01-02 00-00-5e-ef-10-00-00-01", mac + " " + mac},
		{"00-00-5e-00-53-01-192.0.2.1 00-00-5e-00-53-01-10.5", mac + "-" + ip + " " + mac + "-10.5"},
		{"00:00:5e:00:53:01:443", mac + ":443"},
		{"00:00:5e:00:53", same},
		{"00:00:5e:00:53:01:02:03:04:05", same}, // a certificate fingerprint is longer still
		{"550e8400-e29b-41d4-a716-446655440000 2026-12-23", same},
		// A label in front
		{"10:00-00-5e-00-53-01", "10:" + mac},
		{"node 2:00:00:5e:00:53:01", "node 2:" + mac},
		// With the MAC address gone, the groups in front of it are an address.
		{"1:2:3:4:5:6:7::00-00-5e-00-53-01", ip + mac},
		// Email
		{"<a.b+tag@example.com>.", "<" + mail + ">."},
		{"mail=jörg@exämple.com, x", "mail=" + mail + ", x"},
		{"bob@192.0.2.1.example.com", mail},
		{"jane-doe@my-corp.example jane_doe@example.com o'brien@example.com", mail + " " + mail + " " + mail},
		{"jose\u0301@example.com", mail},
		{"pkg@1.2.3 git@localhost a@b.c @example.com", same},
		// Percent-encoded, as in the query of a URL
		{"ip%3D10.0.0.1", "ip%3D" + ip},
		{"WHERE=ip%3D%2710.0.0.1%27", "WHERE=ip%3D%27" + ip + "%27"},
		{"192.0.2.1%3A443 192.0.2.0%2F24", ip + "%3A443 " + ip + "%2F24"},
		{"%272001%3adb8%3a%3a1%27", "%27" + ip + "%27"},
		{"q=%5B2001%3Adb8%3A%3A1%5D%3A443", "q=%5B" + ip + "%5D%3A443"},
		{"ip%3D2001%3Adb8%3A%3A1%26x", "ip%3D" + ip + "%26x"},
		{"source%3A2001%3Adb8%3A%3A1 %3A%3Affff%3A192.0.2.1", "source%3A" + ip + " " + ip},
		{"%2700%3A00%3A5e%3A00%3A53%3A01%27", "%27" + mac + "%27"},
		{"%3D00-00-5E-00-53-01%26 %3D0000.5e00.5301", "%3D" + mac + "%26 %3D" + mac},
		{"fe80::1%25eth0/64 fe80%3A%3A1%25eth0", ip + "%25eth0/64 " + ip + "%25eth0"},
		{"mail=a%40example.com&x=1", "mail=" + mail + "&x=1"},
		{"%27a%40example.com%27", mail + "%27"},
		// A "%" in front of an address is not always an escape.
		{"%192.0.2.1 %00:00:5e:00:53:01", "%" + ip + " %" + mac},
		{"ip%3D%3A%3A1 %3D%3A%3A x%3D127.0.0.1", same},
		{"10%2E0%2E0%2E1 2001%253Adb8%253A%253A1 a%2540example.com", same},
		// Together
		{"https://bob@example.com@192.0.2.1/", "https://[REDACTED]@" + ip + "/"},
	}
	r := redact.New().WithAddresses()
	for _, tc := range cases {
		if tc.want == same {
			tc.want = tc.in
		}
		if got := r.Redact(tc.in); got != tc.want {
			t.Errorf("Redact(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRedactorHidesItsSecrets(t *testing.T) {
	t.Parallel()
	type config struct {
		R *redact.Redactor
		v redact.Redactor
	}
	r := redact.New("hunter2").WithAddresses()
	// A value that ReplaceAttr has wrapped does not show what it holds either.
	attr := r.ReplaceAttr(nil, slog.Any("a", struct{ Password string }{"hunter2"}))
	var text, line strings.Builder
	for _, v := range []any{r, *r, config{r, *r}, attr, attr.Value.Any(), struct{ a slog.Attr }{attr}} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
			fmt.Fprintf(&text, verb, v)
		}
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		text.Write(b)
		slog.New(slog.NewTextHandler(&line, nil)).Info("x", "r", v)
		slog.New(slog.NewJSONHandler(&line, nil)).Info("x", "r", v)
	}
	out := text.String() + line.String()
	for _, form := range []string{"hunter2", "68756e74657232", "104 117 110"} {
		if strings.Contains(out, form) {
			t.Errorf("printing shows %q: %s", form, out)
		}
	}
}

// pieces are what FuzzRedact builds texts from. Random bytes rarely make an
// address, and the hard cases are addresses that touch.
var pieces = []string{
	"a", "f", "g", "0", "1", "00", "5e", "abcd", "0000", "12345", "256", "com", "x.yy",
	"192.0.2.1", "127.0.0.1", "2001:db8::1", "::1", "::ffff:", "1:2:3:4:5:6:7", "a@b.cc",
	"00:00:5e:00:53:01", "00-00-5e-00-53-01", "0000.5e00.5301",
	":", "::", ".", "-", "_", "@", "/", "//", `\/\/`, `\`, `\n`, "?", " ", "\xff", "\u00e9",
	"[REDACTED]", "[REDACTED_IP]", "REDACTED", "[", "]",
	"%", "%20", "%3A", "%3a", "%3D", "%40", "%25",
	"//a:", ":b", ":80", `invalid port "`, `" after host`,
}

var anyPlaceholder = regexp.MustCompile(`\[REDACTED(_IP|_MAC|_EMAIL)?\]`)

func FuzzRedact(f *testing.F) {
	f.Add("dial tcp 192.0.2.1:443: https://user:hunter2@example.com/?a=b@c", []byte{}, "hunter2", "ter2@")
	f.Add("[REDACTED_IP] a[REDACTED]b [REDACTED", []byte{40, 0, 41}, "REDACTED", "[")
	f.Add("aababaa 1:2:3:4:5:6:7::192.0.2.1 a::0000.5e00.5301", []byte{17, 13, 21, 24}, "aba", "IP]")
	f.Add("00-00-5e-00-53-01-192.0.2.1::1:2 0000.5e00.5301.abcd::", []byte{22, 25, 7, 24}, ":", ".")
	f.Add("0000.5e00.5301a::a", []byte{}, "", "")
	// What a later step replaces must not change what an earlier one finds.
	f.Add(`invalid port ":a" after hosta@b.cc" after host`, []byte{}, "", "")
	f.Add(`//h[a%40b.cc:ba\/\/@`, []byte{}, "", "")
	f.Add("1:2:3:4:5:6:7::00-00-5e-00-53-01", []byte{}, "", "")
	f.Add(`parse "x://a:b//c:d": invalid port ":b" after host parse \"x://a:b\": invalid port`, []byte{}, "", "")
	// A quote that one step takes away must not have stopped another one.
	f.Add(`parse "//@invalid port \""\" after host": `, []byte{}, "", "")
	f.Add(`parse "@parse \"//\\"@\": ": `, []byte{}, "", "")
	f.Add(`parse " x://a:b\": c@d": y parse \" x:\/\/a:b\\\": c@d\": z" parse "\"//a:b": `, []byte{}, "x", `\"`)
	f.Add(`parse "x://a:P@x:ss/w": y, parse \"x://a:b\": z" parse "//192.0.2.1:8": a@b.cc": `, []byte{}, "x:", "a:b")
	f.Add(`parse "x://svc:ab/cd+ef@db.example.com/app": invalid port ":ab" after host`, []byte{}, "hunter2", "port")
	f.Add("x://a:b//c:d?e@f//[::1]:80//x:y#@z \\\":a\\\" after host", []byte{}, "80", ":")
	f.Add(`x://svc:ab/invalid port \":x://a:b/c@d\" after host@e`, []byte{}, "after", "a:b")
	f.Add("hunter2[REDACTED]192.0.2.1[REDACTED_IP]a@b.cc[REDACTED_EMAIL]00:00:5e:00:53:01[REDACTED_MAC]//u@[REDACTED]@h%3D[REDACTED]10.0.0.1hunter2", []byte{}, "hunter2", "REDACTED")
	f.Add("a:b:g::5e.00:00:5e:00:53:01 5e00.5301abcd::1", []byte{21, 16, 13}, "0", "\"/<")
	f.Fuzz(func(t *testing.T, s string, picks []byte, a, b string) {
		text := []byte(s)
		for _, p := range picks {
			text = append(text, pieces[int(p)%len(pieces)]...)
		}
		s = string(text)
		for _, r := range []*redact.Redactor{redact.New(a, b), redact.New(a, b).WithAddresses(), redact.New().WithAddresses()} {
			once := r.Redact(s)
			if twice := r.Redact(once); twice != once {
				t.Fatalf("Redact(%q) = %q, and again = %q", s, once, twice)
			}
		}
		out := redact.New(a, b).WithAddresses().Redact(s)
		left := anyPlaceholder.Split(out, -1)
		for _, secret := range []string{a, b} {
			if secret = strings.TrimSpace(secret); secret == "" {
				continue
			}
			quoted := fmt.Sprintf("%q", secret)
			for _, form := range []string{secret, quoted[1 : len(quoted)-1], url.QueryEscape(secret)} {
				if slices.ContainsFunc(left, func(part string) bool { return strings.Contains(part, form) }) {
					t.Fatalf("Redact(%q) = %q, which holds %q", s, out, form)
				}
			}
		}
	})
}
