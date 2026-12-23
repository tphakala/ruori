package redact

import (
	"net/netip"
	"regexp"
	"strings"
)

// email is a local part, "@", written "%40" in a URL, and a domain whose last
// label starts with two letters. It looks at nothing outside the match, so a
// text without a match has none after a part of it was cut out.
var email = regexp.MustCompile(`[\pL\pM\pN._%+'-]+(?:@|%40)(?:[\pL\pM\pN-]+\.)+\pL{2}[\pL\pM\pN-]*`)

func hideEmails(s string) string {
	if strings.IndexByte(s, '@') < 0 && !strings.Contains(s, "%40") {
		return s
	}
	return email.ReplaceAllLiteralString(s, hiddenEmail)
}

const (
	minMAC, maxMAC = 6, 8 // groups: EUI-48, the 7 some vendors print, EUI-64
	macGroup       = 2
	ciscoGroup     = 4
	ciscoGroups    = 3
	maxHexGroup    = 4
	octets         = 4
	maxOctetDigits = 3
)

// hideAddresses replaces IPv4, IPv6 and MAC addresses in one scan from the left.
// Each step reads one unit and goes on behind it. What it decides about the unit
// stays the same when a later one becomes a placeholder, so a second pass decides
// the same.
//
// The scan reads a copy of s with ":" for each "%3A". The offsets in it are
// turned into those of s to replace a unit.
func hideAddresses(s string) string {
	// url.QueryEscape writes "%3A"; neither replacement copies a text without one.
	plain := strings.ReplaceAll(strings.ReplaceAll(s, "%3A", ":"), "%3a", ":")
	at := offsets{s: s}
	var b strings.Builder
	done := 0 // in s
	word := 0 // a word that is still open began here or later in plain
	for p := 0; p < len(plain); {
		c := plain[p]
		if n := escapeLen(plain[p:]); n > 0 {
			p += n
			word = p
			continue
		}
		if c != ':' && !isAlnum(c) {
			p++
			continue
		}
		end, mark := unit(plain, p, p > word && isAlnum(plain[p-1]))
		if mark != "" {
			b.WriteString(s[done:at.of(p)])
			b.WriteString(mark)
			done, word = at.of(end), end
		}
		p = end
	}
	if done == 0 {
		return s
	}
	b.WriteString(s[done:])
	return b.String()
}

// offsets turns offsets in the copy of s that hideAddresses scans into offsets
// in s.
type offsets struct {
	s           string
	plain, real int
}

// of returns the offset in s of the offset i. No call may ask for an offset
// before the one of the call before it.
func (o *offsets) of(i int) int {
	for ; o.plain < i; o.plain++ {
		if rest := o.s[o.real:]; strings.HasPrefix(rest, "%3A") || strings.HasPrefix(rest, "%3a") {
			o.real += len("%3A")
		} else {
			o.real++
		}
	}
	return o.real
}

// unit returns the end of the unit at s[p:], which is a ":" or a letter or digit,
// and the placeholder when the unit is an address. inWord says that a letter or a
// digit stands in front of it.
func unit(s string, p int, inWord bool) (end int, mark string) {
	if end, mark = colonUnit(s, p, inWord); end > p {
		return end, mark
	}
	if end, n := groups(s, p, '-', macGroup, maxMAC); n >= minMAC {
		return end, hiddenMAC
	}
	if end, n := groups(s, p, '.', ciscoGroup, ciscoGroups); n == ciscoGroups {
		return end, hiddenMAC
	}
	if startsNumber(s, p) {
		end, a := dotted(s, p)
		if mark := markFor(a); mark != "" {
			return end, mark
		}
		return wordEnd(s, end), ""
	}
	return wordEnd(s, p), ""
}

// escapeLen returns the length of an escaped line break, tab, \uXXXX or %XX at
// the start of s, or 0. Its last letter is not the first one of a word.
func escapeLen(s string) int {
	switch {
	case len(s) >= len("%00") && s[0] == '%' && isHex(s[1:len("%00")]):
		return percentLen(s)
	case len(s) < len(`\n`) || s[0] != '\\':
		return 0
	case strings.IndexByte("nrt", s[1]) >= 0:
		return len(`\n`)
	case s[1] == 'u' && len(s) >= len(`\u0000`) && isHex(s[2:len(`\u0000`)]):
		return len(`\u0000`)
	}
	return 0
}

// percentLen returns the length of the percent escape at the start of s, or 0
// when an address starts right behind the "%", as in "%192.0.2.1". That reading
// holds what stands behind the escape. In front of "::" it is an escape all the
// same, so that an encoded loopback address stays.
func percentLen(s string) int {
	if !strings.HasPrefix(s[len("%00"):], "::") {
		if _, mark := unit(s, 1, false); mark != "" {
			return 0
		}
	}
	return len("%00")
}

// colonUnit reads groups of up to four hexadecimal digits with ":" between them,
// and returns p when there is no ":". When they are no address, end is behind all
// of them, unless another address starts at their last group or a MAC address
// behind their first one.
func colonUnit(s string, p int, inWord bool) (end int, mark string) {
	if s[p] == ':' {
		switch {
		case !strings.HasPrefix(s[p:], "::"):
			return p + 1, "" // the end of a label: "source:2001:db8::1"
		case inWord:
			return p + len("::"), "" // "std::dec"
		}
	}
	end = colonRun(s, p)
	text := s[p:end]
	last := strings.LastIndexByte(text, ':')
	if last < 0 {
		return p, ""
	}
	// Nothing but a port or a ":" may follow the pairs of a MAC address.
	if macEnd, n := groups(s, p, ':', macGroup, maxMAC+1); n >= minMAC && n <= maxMAC && macEnd >= p+last {
		return macEnd, hiddenMAC
	}
	v4End, v4 := dotted(s, end)
	if v4.IsValid() {
		if a, err := netip.ParseAddr(text + v4.String()); err == nil {
			return v4End, markFor(a)
		}
	}
	if a, err := netip.ParseAddr(text); err == nil && !beforeName(s, end) {
		return end, markFor(a)
	}
	// Without the last group, which can be a port or the empty one of "fe80::1:".
	if a, err := netip.ParseAddr(text[:last]); err == nil {
		return p + last, markFor(a)
	}
	// No address starts here. The first group can be a label in front of a MAC
	// address, as in "2:00:00:5e:00:53:01".
	if next := macBehindLabel(s, p, p+last); next > 0 {
		return next, ""
	}
	return upToLastGroup(s, p, p+last+1, end, inWord)
}

// upToLastGroup is colonUnit for the groups s[p:end] when they are no address.
// Their last group, at next, can start an address of another form, as in
// "10:00-00-5e-00-53-01". The groups in front of it are then read as a second
// pass reads them, which sees a placeholder behind them.
func upToLastGroup(s string, p, next, end int, inWord bool) (stop int, mark string) {
	if next >= end {
		return end, ""
	}
	if _, mark := unit(s, next, false); mark == "" {
		return end, ""
	}
	if stop, mark = colonUnit(s[:next], p, inWord); mark != "" {
		return stop, mark
	}
	return next, ""
}

// macBehindLabel returns where the MAC address behind the first group at s[p:]
// starts, when that group is no pair of a MAC address and the rest reaches last,
// the last ":" of the groups. It returns 0 otherwise.
func macBehindLabel(s string, p, last int) int {
	first := wordEnd(s, p) - p
	if first == 0 || first == macGroup {
		return 0
	}
	next := p + first + 1
	if end, n := groups(s, next, ':', macGroup, maxMAC+1); n < minMAC || n > maxMAC || end < last {
		return 0
	}
	return next
}

// beforeName reports whether s[:end] ends in "::" and a name follows, as in
// "a::string", and not another address.
func beforeName(s string, end int) bool {
	if !strings.HasSuffix(s[:end], "::") || wordEnd(s, end) == end {
		return false
	}
	_, mark := unit(s, end, true)
	return mark == ""
}

// colonRun returns the end of the groups of up to four hexadecimal digits with
// ":" between them at s[p:]. A word that is no such group, or that starts a
// dotted number, is not part of them.
func colonRun(s string, p int) int {
	for {
		w := wordEnd(s, p)
		if w-p > maxHexGroup || !isHex(s[p:w]) || startsNumber(s, p) {
			return p
		}
		if w == len(s) || s[w] != ':' {
			return w
		}
		p = w + 1
	}
}

// groups counts the words of exactly size hexadecimal digits from s[p:] with sep
// between them, up to limit, and returns the end of the last one. A word that
// starts a dotted number does not count when sep is not ".".
func groups(s string, p int, sep byte, size, limit int) (end, n int) {
	for next := p; n < limit; next = end + 1 {
		w := wordEnd(s, next)
		if w-next != size || !isHex(s[next:w]) || (sep != '.' && startsNumber(s, next)) {
			break
		}
		end = w
		n++
		if end == len(s) || s[end] != sep {
			break
		}
	}
	return end, n
}

// dotted reads the whole dotted number at s[p:], and returns its address when it
// is one. Leading zeros count as decimal, which netip.ParseAddr refuses.
func dotted(s string, p int) (end int, a netip.Addr) {
	for end = p; end < len(s) && (isDigit(s[end]) || dottedOn(s, end)); {
		end++
	}
	if strings.Count(s[p:end], ".") != octets-1 {
		return end, netip.Addr{}
	}
	parts := strings.Split(s[p:end], ".")
	for i, part := range parts {
		if part == "" || len(part) > maxOctetDigits {
			return end, netip.Addr{}
		}
		if parts[i] = strings.TrimLeft(part, "0"); parts[i] == "" {
			parts[i] = "0"
		}
	}
	a, err := netip.ParseAddr(strings.Join(parts, "."))
	if err != nil {
		return end, netip.Addr{}
	}
	return end, a
}

// startsNumber reports whether s[i:] starts a dotted number: a word of digits, a
// dot and a digit.
func startsNumber(s string, i int) bool {
	start := i
	for i < len(s) && isDigit(s[i]) {
		i++
	}
	return i > start && dottedOn(s, i)
}

// dottedOn reports whether a dotted number goes on at s[i:].
func dottedOn(s string, i int) bool { return i+1 < len(s) && s[i] == '.' && isDigit(s[i+1]) }

// markFor returns the placeholder for a, or "" when a is no address or one that
// identifies nobody.
func markFor(a netip.Addr) string {
	if !a.IsValid() || a.IsLoopback() || a.IsUnspecified() {
		return ""
	}
	return hiddenIP
}

func wordEnd(s string, i int) int {
	for i < len(s) && isAlnum(s[i]) {
		i++
	}
	return i
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

func isAlnum(c byte) bool { return isDigit(c) || 'a' <= c|0x20 && c|0x20 <= 'z' }

func isHex(s string) bool {
	for i := range len(s) {
		if !isDigit(s[i]) && (s[i]|0x20 < 'a' || s[i]|0x20 > 'f') {
			return false
		}
	}
	return true
}
