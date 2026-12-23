// Package redact keeps credentials out of logs, errors and tool results.
//
// A [Redactor] replaces the secrets it was made with, the user info of URLs
// and, when asked, addresses. [Redactor.Redact] does it for one text, for example
// as the transform of a fence, and [Redactor.ReplaceAttr] for the attributes a
// handler of log/slog writes. [Reason] describes an error in fixed text, without
// any of its own.
//
//	secrets := redact.New(cfg.Token)
//	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{ReplaceAttr: secrets.ReplaceAttr}))
//	data := fence.MustNew("inventory", "").WithTransform(secrets.Redact)
//
// It finds the exact value of a secret and the forms listed in
// docs/design/redact.md. A secret that was changed in another way, or that the
// Redactor was not given, is not found.
package redact

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/tphakala/ruori/internal/escape"
)

// The placeholders. None of them holds a character that ends the user info of a
// URL, and "[" and "]" stand only at the two ends, so two never overlap.
const (
	hidden      = "[REDACTED]"
	hiddenIP    = "[REDACTED_IP]"
	hiddenMAC   = "[REDACTED_MAC]"
	hiddenEmail = "[REDACTED_EMAIL]"
)

var placeholder = regexp.MustCompile(`\[REDACTED(?:_IP|_MAC|_EMAIL)?\]`)

// Redactor replaces secrets, and addresses when made with
// [Redactor.WithAddresses]. Make one with [New]. It never changes, is safe for
// concurrent use, and does not show its secrets when it is printed.
type Redactor struct {
	// forms returns the texts to replace. It is a function because fmt and other
	// printers show the content of a field, but only the address of a function.
	forms     func() []string
	addresses bool
}

// New returns a Redactor for the secrets. White space around a secret is ignored,
// except that its base64 is also looked for with it, as a header holds the value
// that was sent. A blank secret is skipped, because an optional setting is often
// empty. A short one is replaced like any other, also inside a longer word.
//
// HTTP Basic authentication sends "user:password" as one base64 text, so pass
// that pair as a secret of its own when a password is set. Without one it would
// be "user:" or ":", which New would replace everywhere.
func New(secrets ...string) *Redactor {
	var all []string
	for _, s := range secrets {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		all = append(all, formsOf(trimmed)...)
		if trimmed != s {
			all = append(all, base64Of(s)...)
		}
	}
	slices.Sort(all)
	all = slices.Compact(all)
	return &Redactor{forms: func() []string { return all }}
}

// WithAddresses returns a copy of r that also replaces IPv4, IPv6, MAC and email
// addresses, percent-encoded ones as in the query of a URL too. Loopback and
// unspecified addresses stay.
func (r *Redactor) WithAddresses() *Redactor {
	r.mustInit()
	return &Redactor{forms: r.forms, addresses: true}
}

// Redact returns s with every secret, the user info of URLs, the port that
// net/url quotes as invalid and, with [Redactor.WithAddresses], every address
// replaced by a placeholder. A second pass changes nothing: Redact(Redact(s)) is
// Redact(s).
func (r *Redactor) Redact(s string) string {
	r.mustInit()
	s = outside(s, r.hideSecrets)
	s = hideUnparsable(s)
	s = hideInvalidPort(s)
	s = hideUserInfo(s)
	if r.addresses {
		s = outside(s, hideEmails)
		s = outside(s, hideAddresses)
	}
	return s
}

func (r *Redactor) mustInit() {
	if r == nil || r.forms == nil {
		panic("redact: use of a Redactor that New did not make")
	}
}

// outside applies fn to the parts of s between the placeholders. That is what
// makes a second pass change nothing: fn only puts placeholders into a part, so
// the second pass sees pieces of the parts the first one has cleaned.
func outside(s string, fn func(string) string) string {
	if !strings.Contains(s, "[REDACTED") { // how every placeholder starts
		return fn(s)
	}
	var b strings.Builder
	done := 0
	for _, at := range placeholder.FindAllStringIndex(s, -1) {
		b.WriteString(fn(s[done:at[0]]))
		b.WriteString(s[at[0]:at[1]])
		done = at[1]
	}
	b.WriteString(fn(s[done:]))
	return b.String()
}

// hideSecrets replaces every run of overlapping or touching matches by one
// placeholder, so a secret inside or across another leaves no rest behind.
func (r *Redactor) hideSecrets(s string) string {
	type span struct{ start, end int }
	var found []span
	for _, form := range r.forms() {
		for from := 0; ; {
			i := strings.Index(s[from:], form)
			if i < 0 {
				break
			}
			found = append(found, span{from + i, from + i + len(form)})
			from += i + 1 // a match can overlap another one of the same form
		}
	}
	slices.SortFunc(found, func(a, b span) int { return cmp.Compare(a.start, b.start) })
	var b strings.Builder
	done := 0
	for i := 0; i < len(found); {
		start, end := found[i].start, found[i].end
		for ; i < len(found) && found[i].start <= end; i++ {
			end = max(end, found[i].end)
		}
		b.WriteString(s[done:start])
		b.WriteString(hidden)
		done = end
	}
	if done == 0 {
		return s
	}
	b.WriteString(s[done:])
	return b.String()
}

// schemeChars are the characters the scheme of a URL can hold.
const schemeChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789+-."

// maxEscapes is the number of backslashes in front of a quote in JSON that is
// three levels deep in strings of JSON.
const maxEscapes = 7

// hideUnparsable replaces the URL that url.Parse quotes in its error,
// `parse "...": reason` (net/url/url.go:40, Go 1.27.5), unless it is plain that it
// holds no user info. Where that ends cannot be told: a "/", "#" or "@" in the
// password can be what the parser failed on. The scheme stays.
func hideUnparsable(s string) string {
	return hideQuoted(s, "parse ", ": ", unparsedPart)
}

// hideInvalidPort replaces what net/url quotes as a port that is no number
// (net/url/url.go:562 and 631, Go 1.27.5). It can be the start of a password that
// has a "/" in it.
func hideInvalidPort(s string) string {
	return hideQuoted(s, "invalid port ", " after host", func(string) int { return 0 })
}

// hideQuoted replaces text that %q has quoted between before and after. from
// returns the offset in the quoted text of what to replace, up to its end.
func hideQuoted(s, before, after string, from func(quoted string) int) string {
	var b strings.Builder
	done := 0
	for i := 0; ; {
		at := strings.Index(s[i:], before)
		if at < 0 {
			break
		}
		i += at + len(before)
		rest := strings.TrimLeft(s[i:], `\`)
		escapes := len(s) - i - len(rest)
		if escapes > maxEscapes || escapes&(escapes+1) != 0 || !strings.HasPrefix(rest, `"`) {
			continue // JSON writes 0, 1, 3 or 7 backslashes in front of the quote
		}
		i += escapes + 1
		end := i + quoteEnd(s[i:], escapes)
		if end < i || !strings.HasPrefix(s[end+escapes+1:], after) {
			continue
		}
		if start := i + from(s[i:end]); start < end {
			b.WriteString(s[done:start])
			b.WriteString(hidden)
			done, i = end, end
		}
	}
	if done == 0 {
		return s
	}
	b.WriteString(s[done:])
	return b.String()
}

// quoteEnd returns the offset in s of the end of a text that %q has quoted, or -1.
// s starts behind the first quote. That quote has some escapes, the backslashes
// JSON puts in front of it: 2^n-1 of them n levels deep. The quote at the end has
// as many, a quote in the text 2^(n+1)-1, and each backslash of the text adds
// 2^(n+1) in front of either. With another number the string around the text ends.
func quoteEnd(s string, escapes int) int {
	const written = 2 // backslashes, that %q and JSON write for one
	run := 0
	for i := range len(s) {
		if s[i] == '\\' {
			run++
			continue
		}
		if s[i] == '"' {
			switch run % (written * (escapes + 1)) {
			case escapes:
				return i - escapes
			case written*escapes + 1: // a quote in the text
			default:
				return -1
			}
		}
		run = 0
	}
	return -1
}

// unparsedPart returns the offset of what to replace in a URL that url.Parse could
// not read: behind the "//", or 0 when more than a scheme stands in front of it,
// and the length of the URL when it holds no user info. White space and quotes in
// front of the scheme come from a settings file.
func unparsedPart(raw string) int {
	start, end, ok := nextAuthority(raw, 0)
	if !ok || !strings.Contains(raw, "@") && !notHostPort(raw[start:end]) {
		return len(raw)
	}
	before := strings.TrimLeft(strings.TrimRight(raw[:start], `/\`), ` "'\`)
	if scheme, colon := strings.CutSuffix(before, ":"); before != "" && (!colon || strings.Trim(scheme, schemeChars) != "") {
		return 0
	}
	return start
}

// hideUserInfo replaces what stands between "//" and the last "@" before the end
// of the authority, as net/url reads it (net/url/url.go:513, Go 1.27.5).
//
// An authority that does not end in a host, with or without a port, is the start
// of a user info with a raw "/", "?", "#" or "\" in it. Then the last "@" of the
// text up to a space, a control character or a quote counts.
func hideUserInfo(s string) string {
	var b strings.Builder
	done := 0
	var past pastAuthority
	for i := 0; ; {
		start, end, ok := nextAuthority(s, i)
		if !ok {
			break
		}
		i = end
		at := past.userInfoEnd(s, start, end)
		if at <= start {
			continue
		}
		b.WriteString(s[done:start])
		b.WriteString(hidden)
		done, i = at, max(i, at)
	}
	if done == 0 {
		return s
	}
	b.WriteString(s[done:])
	return b.String()
}

// nextAuthority returns where the authority behind the next "//" in s[i:] starts
// and ends. The slashes may be escaped as in the JSON text `https:\/\/`. More of
// them are read over: net/http quotes "https:///user:pw@host" in its error.
func nextAuthority(s string, i int) (start, end int, ok bool) {
	for i < len(s) {
		slash := strings.IndexByte(s[i:], '/')
		if slash < 0 {
			break
		}
		i += slash + 1
		for i < len(s) && s[i] == '\\' {
			i++
		}
		if i == len(s) || s[i] != '/' {
			continue
		}
		start = i + slashes(s[i:])
		for end = start; end < len(s); {
			n := authorityLen(s[end:])
			if n == 0 {
				break
			}
			end += n
		}
		return start, end, true
	}
	return 0, 0, false
}

// slashes returns the length of the slashes at the start of s, with the backslashes
// in front of each.
func slashes(s string) (end int) {
	for i := range len(s) {
		switch s[i] {
		case '/':
			end = i + 1
		case '\\':
		default:
			return end
		}
	}
	return end
}

// authorityLen returns the length of the character at the start of s, which JSON
// can write as \uXXXX, or 0 when it ends an authority.
func authorityLen(s string) int {
	const written = len(`\u0000`)
	if len(s) >= written && strings.HasPrefix(s, `\u`) {
		if r, err := strconv.ParseUint(s[len(`\u`):written], 16, 16); err == nil && (r > unicode.MaxASCII || !endsAuthority(byte(r))) {
			return written
		}
	}
	if endsAuthority(s[0]) {
		return 0
	}
	return 1
}

// pastAuthority is the text read past an authority that cannot be a host and a
// port: where it ends, and the offset of its last "@". Every start before that
// end has the same two, so no text is read twice.
type pastAuthority struct{ end, at int }

// userInfoEnd returns the offset of the "@" that ends the user info of the
// authority s[start:end], or of what a raw "/", "?", "#" or "\" in a password has
// split off it. Without a user info the offset is not behind start.
func (p *pastAuthority) userInfoEnd(s string, start, end int) int {
	at := start + strings.LastIndexByte(s[start:end], '@')
	if !notHostPort(s[at+1 : end]) {
		return at
	}
	if start >= p.end {
		for p.end = end; p.end < len(s) && !endsText(s[p.end]); {
			p.end++
		}
		p.at = start + strings.LastIndexByte(s[start:p.end], '@')
	}
	return p.at
}

// notHostPort reports whether the authority a cannot be a host and a port: what
// follows its first ":" outside "[...]" is not a number. The brackets are counted,
// so that a placeholder inside them leaves them open.
func notHostPort(a string) bool {
	open := 0
	for i := range len(a) {
		switch a[i] {
		case '[':
			open++
		case ']':
			open = max(open-1, 0)
		case ':':
			if open == 0 {
				return strings.TrimLeft(a[i+1:], "0123456789") != ""
			}
		}
	}
	return false
}

// endsAuthority reports whether c ends the authority of a URL, or the URL itself
// in the text around it.
func endsAuthority(c byte) bool {
	return endsText(c) || strings.IndexByte("/\\?#", c) >= 0
}

// endsText reports whether c ends a URL in the text around it.
func endsText(c byte) bool {
	return c <= ' ' || c == 0x7f || strings.IndexByte("\"<>`", c) >= 0
}

// formsOf returns s and the encoded forms of it that an error or a log line of a
// server holds. docs/design/redact.md says where each one comes from. For a
// secret of letters and digits they are s itself and its base64.
func formsOf(s string) []string {
	inJSON := unquote(marshal(s, false))
	php := strings.ReplaceAll(inJSON, "/", `\/`)
	inHTML := html.EscapeString(s)
	var inXML bytes.Buffer
	_ = xml.EscapeText(&inXML, []byte(s)) // a bytes.Buffer does not fail
	return append(base64Of(s),
		s,
		string([]rune(s)), // U+FFFD for each invalid byte, as json.Marshal does
		inJSON,
		unquote(marshal(s, true)),
		php,
		escape.ASCII(php),
		unquote(strconv.Quote(s)),
		url.QueryEscape(s),
		url.PathEscape(s),
		(&url.URL{Path: s}).EscapedPath(),
		url.User(s).String(),
		inHTML,
		strings.NewReplacer("&#34;", "&quot;", "&#39;", "&#039;").Replace(inHTML),
		strings.NewReplacer("&#34;", "&quot;", "&#39;", "&apos;").Replace(inHTML),
		strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s),
		inXML.String(),
	)
}

// base64Of returns s in both alphabets of base64, without padding.
func base64Of(s string) []string {
	return []string{base64.RawStdEncoding.EncodeToString([]byte(s)), base64.RawURLEncoding.EncodeToString([]byte(s))}
}

func unquote(s string) string { return s[1 : len(s)-1] }

// marshal returns the JSON of a string.
func marshal(s string, escapeHTML bool) string {
	b, err := encode(s, escapeHTML)
	if err != nil {
		panic("redact: cannot marshal a string")
	}
	return string(b)
}

func encode(v any, escapeHTML bool) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(escapeHTML)
	err := e.Encode(v)
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), err
}
