package envconfig

import (
	"errors"
	"io"
	"io/fs"
	"net/textproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	fileSuffix = "_FILE"

	// maxSecretFile bounds the read of a secret file, so a path such as
	// /dev/zero cannot fill the memory.
	maxSecretFile = 1 << 20
)

// byteOrderMarks are the marks of UTF-8 and of the two byte orders of UTF-16,
// which some Windows editors and shells put in front of a text.
var byteOrderMarks = [...]string{"\xef\xbb\xbf", "\xff\xfe", "\xfe\xff"}

// Secret returns a credential from the variable name, or from the file whose
// path the variable name_FILE holds, or "" when neither is set. Setting both is
// an error, because picking one would hide a rotated value in the other. So is a
// secret, or a path, that is set but holds only white space, a secret that starts
// with a byte order mark, and a path with a ".." element.
//
// One trailing LF or CRLF is dropped, which an editor or echo adds, and nothing
// else: a password can start or end with a space. The file may be a pipe such as
// /dev/fd/63 and holds at most 1 MiB. Each call reads it again, and a pipe can be
// read only once, so call Secret once per secret.
//
// "" is not an error: pair Secret with [Env.Require] when the server must not
// run without it.
func (e *Env) Secret(name string) string {
	s, _, _ := e.secret(name)
	return s
}

// Token is [Env.Secret] for a credential sent in an HTTP header, such as a
// bearer token or an API key. It also drops the space, tab, CR and LF characters
// around the value and rejects an ASCII control character other than tab inside
// it, which net/http refuses to send (net/http/transport.go:600, Go 1.27.5).
func (e *Env) Token(name string) string {
	s, from, what := e.secret(name)
	s = textproto.TrimString(s)
	if strings.ContainsFunc(s, isControl) {
		e.Reject(from, "the "+what+" holds a control character")
		return ""
	}
	return s
}

func isControl(r rune) bool { return (r < ' ' && r != '\t') || r == '\x7f' }

// secret returns the credential, the variable that supplied it and what that
// variable held, "value" or "file", for the text of an error.
func (e *Env) secret(name string) (s, from, what string) {
	inline, path := e.raw(name), e.raw(name+fileSuffix)
	from, what = name, "value"
	switch {
	case inline == "" && path == "":
		return "", from, what
	case inline != "" && path != "":
		e.Reject(name, "set together with "+name+fileSuffix+", want only one of them")
		return "", from, what
	case path != "":
		from, what = name+fileSuffix, "file"
		var problem string
		if inline, problem = readSecretFile(strings.TrimSpace(path)); problem != "" {
			e.Reject(from, problem)
			return "", from, what
		}
	}
	text := strings.TrimSpace(inline)
	switch {
	case text == "":
		e.Reject(from, "the "+what+" is blank")
		return "", from, what
	case slices.ContainsFunc(byteOrderMarks[:], func(mark string) bool { return strings.HasPrefix(text, mark) }):
		e.Reject(from, "the "+what+" starts with a byte order mark, want UTF-8 without one")
		return "", from, what
	}
	if s, ok := strings.CutSuffix(inline, "\r\n"); ok {
		return s, from, what
	}
	return strings.TrimSuffix(inline, "\n"), from, what
}

// readSecretFile returns the content of the file, or the problem with it. The
// problem never holds the path, which can be a secret pasted into the wrong
// variable.
func readSecretFile(path string) (content, problem string) {
	if path == "" { // filepath.Clean would make it "."
		return "", "the path is blank"
	}
	// Clean resolves "link/.." as text. When link is a symlink, the result can name
	// another file than the operating system would open.
	if slices.Contains(strings.Split(filepath.ToSlash(path), "/"), "..") {
		return "", `the path holds a ".." element`
	}
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return "", readProblem(err)
	}
	defer func() { _ = f.Close() }() // opened for reading, so there is nothing to lose
	b, err := io.ReadAll(io.LimitReader(f, maxSecretFile+1))
	switch {
	case err != nil:
		return "", readProblem(err)
	case len(b) > maxSecretFile:
		return "", "the file is larger than 1 MiB"
	}
	return string(b), ""
}

// readProblem keeps only the cause inside an [*fs.PathError], whose own text
// holds the path.
func readProblem(err error) string {
	cause := "unknown cause"
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		cause = pe.Err.Error()
	}
	return "cannot read the file: " + cause
}
