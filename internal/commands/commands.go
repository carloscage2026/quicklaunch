// Package commands are the keywords the user types before a query: a web
// search ("gg mygo" searches Google), a folder or a file opened, or a
// program run with the query as an argument. It builds what each does
// and checks what the user wrote, without running anything.
package commands

import (
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"
)

// Kind is what a command does.
type Kind string

// The kinds of commands.
const (
	// URL opens Target, a web address in which {query} is the query,
	// escaped: a web search.
	URL Kind = "url"
	// Open opens Target, a file or a folder, with its default app.
	Open Kind = "open"
	// Run runs the program Target with Args, in each of which {query} is
	// the query, as one argument: no shell reads them.
	Run Kind = "run"
)

// Placeholder is what the query replaces in a command.
const Placeholder = "{query}"

// Command is a keyword and what it does.
type Command struct {
	// Keyword is what the user types first, as "gg": letters, digits and
	// signs without spaces, compared without case.
	Keyword string `json:"keyword"`
	// Name says what it is, as "Google".
	Name string `json:"name"`
	Kind Kind   `json:"kind"`
	// Target is the address of a URL command, the path of an Open one, or
	// the program of a Run one.
	Target string `json:"target"`
	// Args are the arguments of a Run command.
	Args []string `json:"args,omitempty"`
}

// Defaults are the web searches the app starts with.
func Defaults() []Command {
	return []Command{
		{Keyword: "gg", Name: "Google", Kind: URL, Target: "https://www.google.com/search?q={query}"},
		{Keyword: "bd", Name: "百度", Kind: URL, Target: "https://www.baidu.com/s?wd={query}"},
		{Keyword: "bing", Name: "Bing", Kind: URL, Target: "https://www.bing.com/search?q={query}"},
		{Keyword: "gh", Name: "GitHub", Kind: URL, Target: "https://github.com/search?q={query}"},
	}
}

// Clone returns a copy of c that shares no slice with it.
func (c Command) Clone() Command {
	c.Args = append([]string(nil), c.Args...)
	return c
}

// Equal reports whether two commands are the same.
func (c Command) Equal(o Command) bool {
	if c.Keyword != o.Keyword || c.Name != o.Name || c.Kind != o.Kind || c.Target != o.Target || len(c.Args) != len(o.Args) {
		return false
	}
	for i := range c.Args {
		if c.Args[i] != o.Args[i] {
			return false
		}
	}
	return true
}

// Errors of a command the user wrote, which the settings show.
var (
	ErrNoKeyword      = errors.New("commands: the keyword is empty")
	ErrKeywordSpace   = errors.New("commands: the keyword has spaces")
	ErrDuplicate      = errors.New("commands: another command has this keyword")
	ErrNoTarget       = errors.New("commands: nothing to open or run")
	ErrBadURL         = errors.New("commands: not a web address")
	ErrScheme         = errors.New("commands: the address opens no web page")
	ErrRelativePath   = errors.New("commands: the path is not absolute")
	ErrQueryInProgram = errors.New("commands: the query cannot choose the program")
	ErrKind           = errors.New("commands: unknown kind")
)

// blockedSchemes are those a URL command may not open: a query must never
// reach the disk or run a script. Web pages, and the schemes of apps that
// take a query, as mailto:, are fine.
var blockedSchemes = map[string]bool{"file": true, "javascript": true, "data": true, "vbscript": true, "about": true, "blob": true}

// Check returns what is wrong with c, alone: its keyword first, then
// what it opens or runs.
func (c Command) Check() error {
	if err := c.checkKeyword(); err != nil {
		return err
	}
	return c.checkTarget()
}

func (c Command) checkKeyword() error {
	if c.Keyword == "" {
		return ErrNoKeyword
	}
	if strings.IndexFunc(c.Keyword, unicode.IsSpace) >= 0 {
		return ErrKeywordSpace
	}
	return nil
}

func (c Command) checkTarget() error {
	if strings.TrimSpace(c.Target) == "" {
		return ErrNoTarget
	}
	switch c.Kind {
	case URL:
		_, err := c.URL("test")
		return err
	case Open:
		if !isAbs(c.Target) {
			return ErrRelativePath
		}
		return nil
	case Run:
		if strings.Contains(c.Target, Placeholder) {
			return ErrQueryInProgram
		}
		if !isAbs(c.Target) && filepath.Base(c.Target) != c.Target {
			return ErrRelativePath // a name for PATH, or an absolute path, not a relative one
		}
		return nil
	}
	return fmt.Errorf("%w %q", ErrKind, c.Kind)
}

// isAbs reports whether p is absolute on macOS or Windows, whichever
// system the command was written on.
func isAbs(p string) bool {
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\\`) {
		return true
	}
	return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') && unicode.IsLetter(rune(p[0]))
}

// CheckAll returns what is wrong with a list of commands: the first error
// of a command, with its index, its keyword's (empty, with spaces, another
// command's) before what it opens or runs.
func CheckAll(cmds []Command) (int, error) {
	seen := map[string]int{}
	for i, c := range cmds {
		if err := c.checkKeyword(); err != nil {
			return i, err
		}
		k := strings.ToLower(c.Keyword)
		if _, dup := seen[k]; dup {
			return i, ErrDuplicate
		}
		seen[k] = i
		if err := c.checkTarget(); err != nil {
			return i, err
		}
	}
	return -1, nil
}

// URL returns the address a URL command opens for query: {query} replaced
// by the query escaped for a URL's query. It fails for an address that is
// no web address, or whose scheme opens files or runs scripts.
func (c Command) URL(query string) (string, error) {
	if c.Kind != URL {
		return "", fmt.Errorf("commands: %q is no web search", c.Keyword)
	}
	raw := strings.ReplaceAll(c.Target, Placeholder, url.QueryEscape(query))
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return "", ErrBadURL
	}
	if blockedSchemes[strings.ToLower(u.Scheme)] {
		return "", ErrScheme
	}
	if (u.Scheme == "http" || u.Scheme == "https") && u.Host == "" {
		return "", ErrBadURL
	}
	return u.String(), nil
}

// Command returns the program a Run command runs for query, with its
// arguments: {query} replaced in each argument, so the query is part of
// one argument however many spaces or quotes it has, and no shell reads
// it. lookPath finds a program given by name, as exec.LookPath does.
func (c Command) Command(query string, lookPath func(string) (string, error)) (*exec.Cmd, error) {
	if c.Kind != Run {
		return nil, fmt.Errorf("commands: %q runs no program", c.Keyword)
	}
	if err := c.Check(); err != nil {
		return nil, err
	}
	program := c.Target
	if !isAbs(program) {
		found, err := lookPath(program)
		if err != nil {
			return nil, fmt.Errorf("commands: %w", err)
		}
		program = found
	}
	args := make([]string, len(c.Args))
	for i, a := range c.Args {
		args[i] = strings.ReplaceAll(a, Placeholder, query)
	}
	cmd := exec.Command(program, args...)
	cmd.Args[0] = c.Target // what the program sees as its name
	return cmd, nil
}

// Match returns the command whose keyword starts text, followed by a
// space, and the query after it: "gg mygo" gives Google's and "mygo". It
// reports false when text starts with no keyword.
func Match(cmds []Command, text string) (Command, string, bool) {
	text = strings.TrimLeftFunc(text, unicode.IsSpace)
	word, rest, ok := strings.Cut(text, " ")
	if !ok {
		return Command{}, "", false
	}
	for _, c := range cmds {
		if strings.EqualFold(c.Keyword, word) {
			return c, strings.TrimSpace(rest), true
		}
	}
	return Command{}, "", false
}

// Find returns the command of keyword, compared without case.
func Find(cmds []Command, keyword string) (Command, bool) {
	for _, c := range cmds {
		if strings.EqualFold(c.Keyword, keyword) {
			return c, true
		}
	}
	return Command{}, false
}

// FirstURL returns the first web search of cmds, the one a query that
// found nothing is searched with.
func FirstURL(cmds []Command) (Command, bool) {
	for _, c := range cmds {
		if c.Kind == URL {
			return c, true
		}
	}
	return Command{}, false
}
