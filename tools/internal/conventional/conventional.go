// Package conventional parses and checks commit messages in the
// Conventional Commits format that AGENTS.md describes, for the commit-msg
// hook, CI and the release tool.
package conventional

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Types are the commit types, in the order AGENTS.md lists them. Only feat,
// fix, perf and breaking changes go into the changelog.
var Types = []string{"feat", "fix", "perf", "refactor", "docs", "test", "build", "ci", "chore", "revert", "style"}

// Scopes are the scopes a commit may name, in the order AGENTS.md lists
// them. TestScopesDocumented keeps the two in step.
var Scopes = []string{
	"panel", "search", "match", "index", "apps", "actions", "web", "commands", "calc",
	"history", "settings", "onboarding", "permissions", "update", "i18n", "tray", "hotkey",
	"release", "ci", "deps", "tools", "docs",
}

const (
	// MaxHeader is the most characters the first line may have.
	MaxHeader = 72
	// MaxBodyLine is the most characters a line of the body may have,
	// unless it holds a URL.
	MaxBodyLine = 100
)

// Commit is a parsed conventional commit message.
type Commit struct {
	Type    string
	Scope   string // "" for none
	Subject string
	Body    string // what follows the first line and the blank line after it
	// Breaking is set by "!" before the colon or by a BREAKING CHANGE
	// footer, whose text is BreakingNote.
	Breaking     bool
	BreakingNote string
}

// Options changes what Lint accepts.
type Options struct {
	// CI rejects fixup!, squash! and amend! commits, which are fine while a
	// branch is worked on locally but must be squashed before it merges.
	CI bool
}

// header is <type>(<scope>)!: <subject>, scope and ! optional.
var header = regexp.MustCompile(`^([a-zA-Z]+)(?:\(([^()\s]*)\))?(!)?: (.*)$`)

// gitGenerated are the first lines git writes itself, which are accepted as
// they are: merges (a branch bringing main in) and reverts.
var gitGenerated = []string{
	"Merge branch ", "Merge remote-tracking branch ", "Merge pull request #", "Merge tag ",
	"Merge commit ", `Revert "`,
}

// autosquash are the prefixes of commits git rebase --autosquash folds into
// earlier ones.
var autosquash = []string{"fixup! ", "squash! ", "amend! "}

// skipCI are the markers that make GitHub skip a push's workflows.
var skipCI = []string{
	"[skip ci]", "[ci skip]", "[no ci]", "[skip actions]", "[actions skip]", "***no_ci***",
	"skip-checks: true", "skip-checks:true",
}

// nonImperative are first words that describe the change instead of
// commanding it, with the imperative to write instead.
var nonImperative = map[string]string{
	"added": "add", "adds": "add", "fixed": "fix", "fixes": "fix", "updated": "update",
	"updates": "update", "removed": "remove", "removes": "remove", "changed": "change",
	"changes": "change", "improved": "improve", "improves": "improve", "implemented": "implement",
	"implements": "implement", "renamed": "rename", "renames": "rename", "moved": "move",
	"moves": "move", "deleted": "delete", "deletes": "delete", "created": "create",
	"creates": "create", "bumped": "bump", "bumps": "bump", "refactored": "refactor",
	"refactors": "refactor", "cleaned": "clean", "cleans": "clean", "made": "make",
	"makes": "make", "used": "use", "uses": "use",
}

// Clean drops what git leaves out of a message: comment lines and, after
// git commit -v's scissors line, the diff. It also drops trailing spaces
// and the blank lines at both ends.
func Clean(msg string) string {
	var lines []string
	for line := range strings.SplitSeq(strings.ReplaceAll(msg, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "# ") && strings.Contains(line, ">8") {
			break // the scissors line: everything after it is the diff
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		lines = append(lines, strings.TrimRight(line, " \t"))
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

// Parse reads a conventional message, cleaned with Clean first. It fails
// when the first line is not "<type>(<scope>)!: <subject>"; it does not
// check the type, the scope or the subject, which Lint does.
func Parse(msg string) (Commit, error) {
	msg = Clean(msg)
	first, rest, _ := strings.Cut(msg, "\n")
	m := header.FindStringSubmatch(first)
	if m == nil {
		return Commit{}, fmt.Errorf("not a conventional commit: %q", first)
	}
	c := Commit{Type: m[1], Scope: m[2], Breaking: m[3] == "!", Subject: m[4], Body: strings.TrimPrefix(rest, "\n")}
	for line := range strings.SplitSeq(c.Body, "\n") {
		for _, key := range []string{"BREAKING CHANGE: ", "BREAKING-CHANGE: "} {
			if note, ok := strings.CutPrefix(line, key); ok {
				c.Breaking, c.BreakingNote = true, strings.TrimSpace(note)
			}
		}
	}
	return c, nil
}

// IsAutosquash reports whether a message is git's fixup!, squash! or
// amend! of another commit.
func IsAutosquash(msg string) bool {
	msg = Clean(msg)
	for _, prefix := range autosquash {
		if strings.HasPrefix(msg, prefix) {
			return true
		}
	}
	return false
}

// IsGitGenerated reports whether a message is one git writes itself, for
// a merge or a revert.
func IsGitGenerated(msg string) bool {
	msg = Clean(msg)
	for _, prefix := range gitGenerated {
		if strings.HasPrefix(msg, prefix) {
			return true
		}
	}
	return false
}

// Lint returns what is wrong with a commit message, cleaned with Clean
// first, or nothing when it follows the convention of AGENTS.md.
func Lint(msg string, opts Options) []string {
	msg = Clean(msg)
	if msg == "" {
		return []string{"the message is empty"}
	}
	var problems []string
	lower := strings.ToLower(msg)
	for _, marker := range skipCI {
		if strings.Contains(lower, marker) {
			problems = append(problems, fmt.Sprintf("%q makes GitHub skip the workflows: never write it, not even quoted", marker))
		}
	}
	if IsAutosquash(msg) {
		if opts.CI {
			problems = append(problems, "fixup!, squash! and amend! commits are squashed before the branch merges: git rebase -i --autosquash")
		}
		return problems // the rest is the message of the commit it folds into
	}
	if IsGitGenerated(msg) {
		return problems
	}
	first, rest, _ := strings.Cut(msg, "\n")
	problems = append(problems, lintHeader(first)...)
	if rest != "" {
		problems = append(problems, lintBody(rest)...)
	}
	return problems
}

func lintHeader(first string) []string {
	var problems []string
	if n := utf8.RuneCountInString(first); n > MaxHeader {
		problems = append(problems, fmt.Sprintf("the first line has %d characters, at most %d", n, MaxHeader))
	}
	if hasCJK(first) {
		problems = append(problems, "write the first line in English, without Chinese, Japanese or Korean characters")
	}
	m := header.FindStringSubmatch(first)
	if m == nil {
		return append(problems, `the first line is not "<type>(<scope>): <subject>", e.g. "feat(search): add pinyin initials matching"`)
	}
	typ, scope, subject := m[1], m[2], m[4]
	if !slices.Contains(Types, typ) {
		problems = append(problems, fmt.Sprintf("type %q is not one of %s", typ, strings.Join(Types, ", ")))
	}
	if strings.HasPrefix(first[len(typ):], "()") {
		problems = append(problems, "leave out the empty parentheses, or name a scope")
	} else if scope != "" && !slices.Contains(Scopes, scope) {
		problems = append(problems, fmt.Sprintf("scope %q is not one of %s", scope, strings.Join(Scopes, ", ")))
	}
	return append(problems, lintSubject(subject)...)
}

func lintSubject(subject string) []string {
	if strings.TrimSpace(subject) == "" {
		return []string{"the subject is empty"}
	}
	var problems []string
	if subject != strings.TrimSpace(subject) || strings.Contains(subject, "  ") {
		problems = append(problems, "remove the extra spaces from the subject")
	}
	if r, _ := utf8.DecodeRuneInString(subject); unicode.IsUpper(r) {
		problems = append(problems, "start the subject with a lowercase letter")
	}
	if strings.HasSuffix(subject, ".") {
		problems = append(problems, "end the subject without a period")
	}
	word, _, _ := strings.Cut(strings.TrimSpace(subject), " ")
	if verb, ok := nonImperative[strings.ToLower(word)]; ok {
		problems = append(problems, fmt.Sprintf("write the subject in the imperative: %q, not %q", verb, word))
	}
	return problems
}

func lintBody(rest string) []string {
	var problems []string
	lines := strings.Split(rest, "\n")
	if lines[0] != "" {
		problems = append(problems, "leave a blank line between the first line and the body")
	}
	for i, line := range lines {
		if n := utf8.RuneCountInString(line); n > MaxBodyLine && !strings.Contains(line, "://") {
			problems = append(problems, fmt.Sprintf("body line %d has %d characters, at most %d (lines with a URL may be longer)", i+1, n, MaxBodyLine))
		}
		upper := strings.ToUpper(strings.TrimSpace(line))
		if (strings.HasPrefix(upper, "BREAKING CHANGE") || strings.HasPrefix(upper, "BREAKING-CHANGE")) &&
			!strings.HasPrefix(line, "BREAKING CHANGE: ") && !strings.HasPrefix(line, "BREAKING-CHANGE: ") {
			problems = append(problems, `write the footer as "BREAKING CHANGE: <what breaks>", in capitals, at the start of the line`)
		}
	}
	return problems
}

// hasCJK reports whether s has Han, kana, Hangul or full-width
// punctuation.
func hasCJK(s string) bool {
	for _, r := range s {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) ||
			(r >= 0x3000 && r <= 0x303f) || (r >= 0xff00 && r <= 0xffef) {
			return true
		}
	}
	return false
}
