package envconfig_test

import (
	"errors"
	"fmt"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tphakala/ruori/envconfig"
)

// canary stands for a credential pasted into the wrong place.
const canary = "hunter2-canary"

func env(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

// problems returns the text of every problem read ran into, one per element.
func problems(tb testing.TB, vars map[string]string, read func(*envconfig.Env)) []string {
	tb.Helper()
	err := envconfig.Load(env(vars), read)
	if err == nil {
		return nil
	}
	return strings.Split(err.Error(), "\n")
}

func writeFile(tb testing.TB, content string) string {
	tb.Helper()
	path := filepath.Join(tb.TempDir(), "secret")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		tb.Fatal(err)
	}
	return path
}

func TestValues(t *testing.T) {
	t.Parallel()
	type mode string
	const other = -1
	upper := func(s string) (string, error) { return strings.ToUpper(s), nil }
	readers := map[string]func(*envconfig.Env) any{
		"String": func(e *envconfig.Env) any { return e.String("X", "def") },
		"Bool":   func(e *envconfig.Env) any { return e.Bool("X", true) },
		"OptionalBool": func(e *envconfig.Env) any {
			if b := e.OptionalBool("X"); b != nil {
				return *b
			}
			return nil
		},
		"Int":      func(e *envconfig.Env) any { return e.Int("X", 0, 1, 65535) },
		"IntMin":   func(e *envconfig.Env) any { return e.Int("X", other, 0, math.MaxInt) },
		"Duration": func(e *envconfig.Env) any { return e.Duration("X", 0, time.Second) },
		"OneOf":    func(e *envconfig.Env) any { return e.OneOf("X", mode("def"), "stdio", "http") },
		"Parse":    func(e *envconfig.Env) any { return e.Parse("X", netip.Addr{}, "an IP address", netip.ParseAddr) },
		"List":     func(e *envconfig.Env) any { return e.List("X") },
		"ParseList": func(e *envconfig.Env) any {
			return e.ParseList("X", "text", upper)
		},
	}
	tests := []struct {
		reader, value string
		want          any
		problem       string // the whole error text, "" for none
	}{
		{"String", "", "def", ""},
		{"String", " \t\r\n", "def", ""},
		{"String", " a b ", "a b", ""},
		{"Bool", "", true, ""},
		{"Bool", " false ", false, ""},
		{"Bool", "no", true, "X: want true or false"},
		{"OptionalBool", "", nil, ""},
		{"OptionalBool", "false", false, ""},
		{"OptionalBool", "true", true, ""},
		{"OptionalBool", "no", nil, "X: want true or false"},
		{"Int", "", 0, ""},
		{"Int", "1", 1, ""},
		{"Int", "65535", 65535, ""},
		{"Int", "0", 0, "X: want an integer from 1 to 65535"},
		{"Int", "65536", 0, "X: want an integer from 1 to 65535"},
		{"IntMin", "-2", other, "X: want an integer of at least 0"},
		{"Duration", "", time.Duration(0), ""},
		{"Duration", "1s", time.Second, ""},
		{"Duration", "999ms", time.Duration(0), "X: want a duration such as 30s or 5m, at least 1s"},
		{"Duration", "30", time.Duration(0), "X: want a duration such as 30s or 5m, at least 1s"},
		{"OneOf", "", mode("def"), ""},
		{"OneOf", "http", mode("http"), ""},
		{"OneOf", "HTTP", mode("def"), "X: want one of stdio, http"},
		{"OneOf", "def", mode("def"), "X: want one of stdio, http"},
		{"Parse", "10.0.0.1", netip.MustParseAddr("10.0.0.1"), ""},
		{"Parse", "10.0.0", netip.Addr{}, "X: want an IP address"},
		{"List", " ", []string(nil), ""},
		{"List", "a, b c ,d", []string{"a", "b c", "d"}, ""},
		{"List", "a, ,b", []string(nil), "X: entry 2 is empty"},
		{"List", "a,,b,", []string(nil), "X: entry 2 is empty\nX: entry 4 is empty"},
		{"ParseList", "", []string(nil), ""},
		{"ParseList", "a,b", []string{"A", "B"}, ""},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s %q", tt.reader, tt.value), func(t *testing.T) {
			t.Parallel()
			var got any
			text := strings.Join(problems(t, map[string]string{"X": tt.value}, func(e *envconfig.Env) { got = readers[tt.reader](e) }), "\n")
			if fmt.Sprintf("%#v", got) != fmt.Sprintf("%#v", tt.want) {
				t.Errorf("got %#v, want %#v", got, tt.want)
			}
			if text != tt.problem {
				t.Errorf("error %q, want %q", text, tt.problem)
			}
		})
	}
}

func TestLoadReportsEveryProblemOnce(t *testing.T) {
	t.Parallel()
	err := envconfig.Load(env(map[string]string{"B": "x", "A": "x"}), func(e *envconfig.Env) {
		e.Bool("B", false)
		e.Bool("A", false)
		e.Bool("B", false)
		e.Reject("B", "no longer supported, use A")
	})
	want := "B: want true or false\nA: want true or false\nB: no longer supported, use A"
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %s", err, want)
	}
	first, ok := errors.AsType[*envconfig.Error](err)
	if !ok || *first != (envconfig.Error{Name: "B", Reason: "want true or false"}) {
		t.Errorf("first problem = %#v", first)
	}
}

func TestNames(t *testing.T) {
	t.Parallel()
	got := problems(t, map[string]string{"OLD": "x", "OLDER": "y", "BLANK": " ", "S_FILE": "nowhere"}, func(e *envconfig.Env) {
		if e.IsSet("BLANK") || e.IsSet("UNSET") || !e.IsSet("OLD") {
			t.Error("IsSet is wrong")
		}
		if name := e.First("BLANK", "OLD", "OLDER"); name != "OLD" {
			t.Errorf("First = %s, want OLD", name)
		}
		if name := e.First("OLDER", "OLD"); name != "OLDER" {
			t.Errorf("First = %s, want OLDER", name)
		}
		if name := e.First("UNSET", "BLANK"); name != "UNSET" {
			t.Errorf("First = %s, want UNSET", name)
		}
		e.Require("OLD")
		e.Require("S", "S_FILE")
		e.Require("BLANK")
		e.Require("UNSET", "UNSET_FILE", "BLANK")
	})
	want := []string{"BLANK: required", "UNSET: required, or set UNSET_FILE or BLANK"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestSecret(t *testing.T) {
	t.Parallel()
	const limit = 1 << 20
	file := func(content string) map[string]string { return map[string]string{"X_FILE": writeFile(t, content)} }
	inline := func(value string) map[string]string { return map[string]string{"X": value} }
	// The file exists, so only the ".." can be the problem.
	parent := filepath.Dir(writeFile(t, "s")) + "/x/../secret"
	// A Kubernetes mount has a "..data" directory, a name like any other.
	mount := filepath.Join(t.TempDir(), "..data")
	if err := os.Mkdir(mount, 0o700); err != nil {
		t.Fatal(err)
	}
	mounted := filepath.Join(mount, "token")
	if err := os.WriteFile(mounted, []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	const ctl = " holds a control character"
	const mark = " starts with a byte order mark, want UTF-8 without one"
	type secretCase struct {
		vars                               map[string]string
		plain, plainErr, header, headerErr string
	}
	fails := func(vars map[string]string, problem string) secretCase {
		return secretCase{vars: vars, plainErr: problem, headerErr: problem}
	}
	tests := map[string]secretCase{
		"unset":            {vars: nil},
		"one LF":           {vars: file(" s\n\n"), plain: " s\n", header: "s"},
		"one CRLF":         {vars: inline(" s\r\n\r\n"), plain: " s\r\n", header: "s"},
		"lone CR":          {vars: inline("s\r"), plain: "s\r", header: "s"},
		"tab":              {vars: inline("a\tb"), plain: "a\tb", header: "a\tb"},
		"control in value": {vars: inline("a\nb"), plain: "a\nb", headerErr: "X: the value" + ctl},
		"control in file":  {vars: file("a\x7fb"), plain: "a\x7fb", headerErr: "X_FILE: the file" + ctl},
		"blank value":      fails(inline(" \n"), "X: the value is blank"),
		"blank file":       fails(file(" \n"), "X_FILE: the file is blank"),
		"blank path":       fails(map[string]string{"X_FILE": " "}, "X_FILE: the path is blank"),
		"UTF-8 mark":       fails(file("\ufeffs\n"), "X_FILE: the file"+mark),
		"UTF-16LE mark":    fails(file("\xff\xfes\x00\r\x00\n\x00"), "X_FILE: the file"+mark),
		"UTF-16BE mark":    fails(file("\xfe\xff\x00s"), "X_FILE: the file"+mark),
		"mark in value":    fails(inline("\ufeffs"), "X: the value"+mark),
		"mark after space": fails(inline(" \ufeffs"), "X: the value"+mark),
		"mark inside":      {vars: file("s\ufeff"), plain: "s\ufeff", header: "s\ufeff"},
		"both":             fails(map[string]string{"X": " ", "X_FILE": "nowhere"}, "X: set together with X_FILE, want only one of them"),
		"largest file":     {vars: file(strings.Repeat("s", limit)), plain: strings.Repeat("s", limit), header: strings.Repeat("s", limit)},
		"parent in path":   fails(map[string]string{"X_FILE": parent}, `X_FILE: the path holds a ".." element`),
		"dots in a name":   {vars: map[string]string{"X_FILE": mounted}, plain: "s", header: "s"},
		"too large":        fails(file(strings.Repeat("s", limit+1)), "X_FILE: the file is larger than 1 MiB"),
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var plain, header string
			plainErr := strings.Join(problems(t, tt.vars, func(e *envconfig.Env) { plain = e.Secret("X") }), "\n")
			headerErr := strings.Join(problems(t, tt.vars, func(e *envconfig.Env) { header = e.Token("X") }), "\n")
			if plain != tt.plain || plainErr != tt.plainErr {
				t.Errorf("Secret = %.40q, error %q; want %.40q, error %q", plain, plainErr, tt.plain, tt.plainErr)
			}
			if header != tt.header || headerErr != tt.headerErr {
				t.Errorf("Token = %.40q, error %q; want %.40q, error %q", header, headerErr, tt.header, tt.headerErr)
			}
		})
	}
}

func TestSecretFromPipe(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("no /dev/fd on Windows")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if _, err := w.WriteString("s\n"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"X_FILE": fmt.Sprintf("/dev/fd/%d", r.Fd())}
	if got := problems(t, vars, func(e *envconfig.Env) {
		if s := e.Secret("X"); s != "s" {
			t.Errorf("Secret = %q, want s", s)
		}
	}); got != nil {
		t.Error(got)
	}
}

func TestErrorsNeverHoldInput(t *testing.T) {
	t.Parallel()
	quote := func(s string) (string, error) { return s, fmt.Errorf("bad value %q", s) }
	explode := func(s string) (string, error) { panic("bad value " + s) }
	dir := filepath.Join(t.TempDir(), canary)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	inline := map[string]string{"X": canary}
	path := map[string]string{"X_FILE": canary}
	directory := map[string]string{"X_FILE": dir}
	secret := func(e *envconfig.Env) any { return e.Secret("X") }
	token := func(e *envconfig.Env) any { return e.Token("X") }
	tests := map[string]struct {
		vars map[string]string
		read func(*envconfig.Env) any
		want any
	}{
		"Bool":             {inline, func(e *envconfig.Env) any { return e.Bool("X", false) }, false},
		"OptionalBool":     {inline, func(e *envconfig.Env) any { return e.OptionalBool("X") }, (*bool)(nil)},
		"Int":              {inline, func(e *envconfig.Env) any { return e.Int("X", 7, 0, 9) }, 7},
		"Duration":         {inline, func(e *envconfig.Env) any { return e.Duration("X", 7, 0) }, time.Duration(7)},
		"OneOf":            {inline, func(e *envconfig.Env) any { return e.OneOf("X", "def", "a") }, "def"},
		"Parse error":      {inline, func(e *envconfig.Env) any { return e.Parse("X", "def", "w", quote) }, "def"},
		"Parse panic":      {inline, func(e *envconfig.Env) any { return e.Parse("X", "def", "w", explode) }, "def"},
		"List":             {map[string]string{"X": canary + ",,"}, func(e *envconfig.Env) any { return e.List("X") }, []string(nil)},
		"ParseList error":  {inline, func(e *envconfig.Env) any { return e.ParseList("X", "w", quote) }, []string(nil)},
		"ParseList panic":  {inline, func(e *envconfig.Env) any { return e.ParseList("X", "w", explode) }, []string(nil)},
		"Secret both":      {map[string]string{"X": canary, "X_FILE": canary}, secret, ""},
		"Secret missing":   {path, secret, ""},
		"Secret NUL":       {map[string]string{"X_FILE": canary + "\x00"}, secret, ""},
		"Secret directory": {directory, secret, ""},
		"Secret large":     {map[string]string{"X_FILE": writeFile(t, strings.Repeat(canary, 1<<17))}, secret, ""},
		"Secret mark":      {map[string]string{"X": "\ufeff" + canary}, secret, ""},
		"Token inline":     {map[string]string{"X": canary + "\x01x"}, token, ""},
		"Token file":       {map[string]string{"X_FILE": writeFile(t, canary+"\x01x")}, token, ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var got any
			err := envconfig.Load(env(tt.vars), func(e *envconfig.Env) { got = tt.read(e) })
			if err == nil {
				t.Fatal("no error")
			}
			if fmt.Sprintf("%#v", got) != fmt.Sprintf("%#v", tt.want) {
				t.Errorf("got %#v, want %#v", got, tt.want)
			}
			assertNoCanary(t, err)
		})
	}
}

// assertNoCanary checks every error in the tree in every form a log could show.
func assertNoCanary(tb testing.TB, err error) {
	tb.Helper()
	for _, text := range []string{err.Error(), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err)} {
		if strings.Contains(text, canary) {
			tb.Errorf("%T holds the value: %s", err, text)
		}
	}
	if next := errors.Unwrap(err); next != nil {
		assertNoCanary(tb, next)
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, next := range joined.Unwrap() {
			assertNoCanary(tb, next)
		}
	}
}

func TestReadProblemNamesTheCause(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "missing")
	_, err := os.Open(missing)
	want := "X_FILE: cannot read the file: " + errors.Unwrap(err).Error()
	got := problems(t, map[string]string{"X_FILE": missing}, func(e *envconfig.Env) { e.Secret("X") })
	if !slices.Equal(got, []string{want}) {
		t.Errorf("got %q, want %q", got, want)
	}

	// A directory opens but cannot be read. The cause differs between systems.
	got = problems(t, map[string]string{"X_FILE": t.TempDir()}, func(e *envconfig.Env) { e.Secret("X") })
	if len(got) != 1 || !strings.HasPrefix(got[0], "X_FILE: cannot read the file: ") {
		t.Errorf("directory: got %q", got)
	}
}

func TestMisusePanics(t *testing.T) {
	t.Parallel()
	var kept *envconfig.Env
	if err := envconfig.Load(env(nil), func(e *envconfig.Env) { kept = e }); err != nil {
		t.Fatal(err)
	}
	in := func(read func(*envconfig.Env)) func() {
		return func() { _ = envconfig.Load(env(nil), read) }
	}
	tests := map[string]struct {
		call func()
		want string
	}{
		"nil getenv":        {func() { _ = envconfig.Load(nil, func(*envconfig.Env) {}) }, "envconfig: Load: nil function"},
		"nil read":          {func() { _ = envconfig.Load(env(nil), nil) }, "envconfig: Load: nil function"},
		"read after Load":   {func() { kept.List("X") }, "envconfig: Env used outside Load"},
		"secret after Load": {func() { kept.Secret("X") }, "envconfig: Env used outside Load"},
		"Reject after Load": {func() { kept.Reject("X", "bad") }, "envconfig: Env used outside Load"},
		"zero Env":          {func() { new(envconfig.Env).IsSet("X") }, "envconfig: Env used outside Load"},
		"Int range":         {in(func(e *envconfig.Env) { e.Int("X", 0, 2, 1) }), `envconfig: Int("X"): range 2 to 1 is empty`},
		"OneOf nothing":     {in(func(e *envconfig.Env) { e.OneOf("X", "") }), `envconfig: OneOf("X"): no allowed value`},
		"Parse nil":         {in(func(e *envconfig.Env) { e.Parse[int]("X", 0, "w", nil) }), `envconfig: Parse("X"): empty want or nil parse`},
		"Parse want":        {in(func(e *envconfig.Env) { e.Parse("X", 0, "", strconv.Atoi) }), `envconfig: Parse("X"): empty want or nil parse`},
		"ParseList nil":     {in(func(e *envconfig.Env) { e.ParseList[int]("X", "w", nil) }), `envconfig: ParseList("X"): empty want or nil parse`},
		"ParseList want":    {in(func(e *envconfig.Env) { e.ParseList("X", "", netip.ParseAddr) }), `envconfig: ParseList("X"): empty want or nil parse`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			defer func() {
				if got := recover(); got != tt.want {
					t.Errorf("panic %v, want %s", got, tt.want)
				}
			}()
			tt.call()
		})
	}
}
