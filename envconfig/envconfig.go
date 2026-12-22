// Package envconfig reads a server's settings from environment variables and
// reports every problem at once, without repeating a value.
//
// [Load] runs one function that reads each variable through an [Env]. A reader
// returns the value, or the default when the variable is unset or bad, and
// records what is wrong; Load returns all of it:
//
//	var cfg config
//	err := envconfig.Load(os.Getenv, func(e *envconfig.Env) {
//		cfg.Port = e.Int("MCP_HTTP_PORT", 8080, 1, 65535)
//		cfg.Token = e.Token("MCP_HTTP_TOKEN")
//	})
//	if err != nil {
//		return err // MCP_HTTP_PORT: want an integer from 1 to 65535
//	}
//
// Do not use the settings when Load returns an error: a list that is meant to
// restrict access is nil, which often means no restriction, when it is bad.
//
// An unset variable and an empty one are the same. Every value but a secret is
// trimmed with [strings.TrimSpace], so one that holds only white space counts as
// unset too. For a secret that is an error (see [Env.Secret]).
//
// No error holds a value, a path or the content of a file, because a credential
// can be pasted into the wrong variable. Error text is the variable's name and
// what was wanted. The wants and reasons a server passes in are used as they
// are, so they must be fixed text.
//
// A call that can never work, such as [Env.Int] with an empty range, panics
// whatever the environment holds, so the first test finds it.
package envconfig

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Error is one problem with one environment variable. It wraps nothing.
type Error struct {
	// Name is the variable, for example "MCP_HTTP_PORT".
	Name string
	// Reason says what is wrong or what was wanted, never what was found.
	Reason string
}

// Error returns "NAME: reason", without a package prefix, because the reader is
// the person who sets the variable.
func (e *Error) Error() string { return e.Name + ": " + e.Reason }

const wantBool = "true or false"

// errRange makes a parsed number outside its range a failure. No caller sees it.
var errRange = errors.New("out of range")

// Env reads variables for one [Load] call. Its methods panic outside that call,
// where a problem they record would be lost. It is not safe for concurrent use.
type Env struct {
	getenv   func(string) string // nil outside Load
	problems []Error
}

// Load calls read with an [Env] that looks variables up with getenv, which is
// [os.Getenv] in a server and a map lookup in a test. It returns nil, or every
// problem read ran into as an [errors.Join] of [*Error] values in the order
// they were found, each distinct one once. It panics when getenv or read is nil.
func Load(getenv func(string) string, read func(*Env)) error {
	if getenv == nil || read == nil {
		panic("envconfig: Load: nil function")
	}
	e := &Env{getenv: getenv}
	read(e)
	e.getenv = nil
	errs := make([]error, len(e.problems))
	for i := range e.problems {
		errs[i] = &e.problems[i]
	}
	return errors.Join(errs...)
}

// raw returns the variable as it is. Every method reaches it or Reject first,
// so each one panics outside Load.
func (e *Env) raw(name string) string {
	e.check()
	return e.getenv(name)
}

func (e *Env) value(name string) string { return strings.TrimSpace(e.raw(name)) }

func (e *Env) check() {
	if e.getenv == nil {
		panic("envconfig: Env used outside Load")
	}
}

// IsSet reports whether the variable holds more than white space.
func (e *Env) IsSet(name string) bool { return e.value(name) != "" }

// First returns the first of the names that [Env.IsSet] reports as set, or name
// when none is. It lets a variable have older names, and the result says which
// one supplied the value:
//
//	host := e.String(e.First("PANOS_HOST", "PANOS_HOSTNAME"), "")
//
// Do not use it to pick a name for [Env.Secret] or [Env.Token]: it does not look
// at the _FILE variables.
func (e *Env) First(name string, aliases ...string) string {
	if !e.IsSet(name) {
		if i := slices.IndexFunc(aliases, e.IsSet); i >= 0 {
			return aliases[i]
		}
	}
	return name
}

// Require records a problem unless at least one of the names is set. For a
// secret, name both variables: Require("API_KEY", "API_KEY_FILE").
func (e *Env) Require(name string, alternatives ...string) {
	if e.IsSet(name) || slices.ContainsFunc(alternatives, e.IsSet) {
		return
	}
	reason := "required"
	if len(alternatives) > 0 {
		reason += ", or set " + strings.Join(alternatives, " or ")
	}
	e.Reject(name, reason)
}

// Reject records a problem the server found itself, such as a variable it no
// longer supports or two that conflict. The reason reaches the error as it is,
// so it must not hold a value.
func (e *Env) Reject(name, reason string) {
	e.check()
	if p := (Error{Name: name, Reason: reason}); !slices.Contains(e.problems, p) {
		e.problems = append(e.problems, p)
	}
}

// String returns the trimmed value, or def when the variable is unset.
func (e *Env) String(name, def string) string {
	if s := e.value(name); s != "" {
		return s
	}
	return def
}

// Bool returns the value as [strconv.ParseBool] reads it, or def.
func (e *Env) Bool(name string, def bool) bool {
	return e.Parse(name, def, wantBool, strconv.ParseBool)
}

// OptionalBool is [Env.Bool] for a flag that means something else when it is
// unset than when it is false. It returns nil when the variable is unset or bad.
func (e *Env) OptionalBool(name string) *bool {
	return e.Parse(name, nil, wantBool, func(s string) (*bool, error) {
		b, err := strconv.ParseBool(s)
		return &b, err
	})
}

// Int returns a decimal integer from lo to hi, or def. Pass [math.MaxInt] as hi
// for no upper bound. def may lie outside the range, so a server can tell an
// unset variable from every valid value. It panics when lo is above hi.
func (e *Env) Int(name string, def, lo, hi int) int {
	if lo > hi {
		panic(fmt.Sprintf("envconfig: Int(%q): range %d to %d is empty", name, lo, hi))
	}
	want := fmt.Sprintf("an integer from %d to %d", lo, hi)
	if hi == math.MaxInt {
		want = fmt.Sprintf("an integer of at least %d", lo)
	}
	return e.Parse(name, def, want, func(s string) (int, error) {
		n, err := strconv.Atoi(s)
		if err == nil && (n < lo || n > hi) {
			err = errRange
		}
		return n, err
	})
}

// Duration returns a duration of at least lo in the form [time.ParseDuration]
// reads, or def, which may be below lo.
func (e *Env) Duration(name string, def, lo time.Duration) time.Duration {
	want := fmt.Sprintf("a duration such as 30s or 5m, at least %s", lo)
	return e.Parse(name, def, want, func(s string) (time.Duration, error) {
		d, err := time.ParseDuration(s)
		if err == nil && d < lo {
			err = errRange
		}
		return d, err
	})
}

// OneOf returns the allowed value the variable equals, case included, or def,
// which need not be an allowed value. It panics when allowed is empty.
func (e *Env) OneOf[T ~string](name string, def T, allowed ...T) T {
	if len(allowed) == 0 {
		panic(fmt.Sprintf("envconfig: OneOf(%q): no allowed value", name))
	}
	names := make([]string, len(allowed))
	for i, a := range allowed {
		names[i] = string(a)
	}
	return e.Parse(name, def, "one of "+strings.Join(names, ", "), func(s string) (T, error) {
		if !slices.Contains(allowed, T(s)) {
			return def, errRange
		}
		return T(s), nil
	})
}

// Parse returns what parse makes of the trimmed value, or def when the variable
// is unset or parse fails. want completes the error "NAME: want ...", for
// example "an address such as 10.0.0.1:53".
//
// The error parse returns is dropped, because most parsers quote their input.
// For the same reason a parse that panics counts as one that failed: a Must
// function puts the value in the panic. Parse panics when want is empty or parse
// is nil.
func (e *Env) Parse[T any](name string, def T, want string, parse func(string) (T, error)) T {
	if want == "" || parse == nil {
		panic(fmt.Sprintf("envconfig: Parse(%q): empty want or nil parse", name))
	}
	s := e.value(name)
	if s == "" {
		return def
	}
	v, ok := try(parse, s)
	if !ok {
		e.Reject(name, "want "+want)
		return def
	}
	return v
}

// List returns the entries of a comma-separated list, each trimmed, or nil when
// the variable is unset or bad. An empty entry is an error, a trailing comma
// included: skipping it would hide a typo in a list that restricts access.
func (e *Env) List(name string) []string {
	return e.ParseList(name, "text", func(s string) (string, error) { return s, nil })
}

// ParseList is [Env.List] with each entry parsed as [Env.Parse] parses a value.
// One bad entry makes the result nil, and an error names each bad entry by its
// position, counted from 1. want describes one entry.
func (e *Env) ParseList[T any](name, want string, parse func(string) (T, error)) []T {
	if want == "" || parse == nil {
		panic(fmt.Sprintf("envconfig: ParseList(%q): empty want or nil parse", name))
	}
	s := e.value(name)
	if s == "" {
		return nil
	}
	entries := strings.Split(s, ",")
	values := make([]T, 0, len(entries))
	for i, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			e.Reject(name, fmt.Sprintf("entry %d is empty", i+1))
			continue
		}
		v, ok := try(parse, entry)
		if !ok {
			e.Reject(name, fmt.Sprintf("entry %d: want %s", i+1, want))
			continue
		}
		values = append(values, v)
	}
	if len(values) < len(entries) {
		return nil
	}
	return values
}

// try calls parse and reports whether it returned without an error. After a panic
// ok is still false.
func try[T any](parse func(string) (T, error), s string) (v T, ok bool) {
	defer func() { _ = recover() }()
	v, err := parse(s)
	return v, err == nil
}
