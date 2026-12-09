package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/carloscage2026/quicklaunch/tools/internal/conventional"
)

// entry is a line of the changelog: a change and the scope it touches.
type entry struct{ scope, text string }

// changes are the commits of a release that its changelog lists, by kind.
type changes struct {
	breaking, features, fixes, performance []entry
}

// groupCommits sorts commit messages into the changelog's groups: the
// breaking changes, by the note of their BREAKING CHANGE footer when they
// have one, then the features, fixes and performance work. Other types,
// and messages that are not conventional commits, as merges, are left
// out.
func groupCommits(msgs []string) changes {
	var c changes
	for _, msg := range msgs {
		commit, err := conventional.Parse(msg)
		if err != nil {
			continue
		}
		if commit.Breaking {
			text := commit.Subject
			if commit.BreakingNote != "" {
				text = commit.BreakingNote
			}
			c.breaking = append(c.breaking, entry{commit.Scope, text})
		}
		e := entry{commit.Scope, commit.Subject}
		switch commit.Type {
		case "feat":
			c.features = append(c.features, e)
		case "fix":
			c.fixes = append(c.fixes, e)
		case "perf":
			c.performance = append(c.performance, e)
		}
	}
	return c
}

// section returns the changelog's section of v, released on day, under
// the heading of Keep a Changelog, which mygo build reads the release
// notes of the update window from.
func section(v version, day time.Time, c changes) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## [%s] - %s\n", v, day.Format(time.DateOnly))
	groups := []struct {
		title   string
		entries []entry
	}{
		{"Breaking Changes", c.breaking},
		{"Features", c.features},
		{"Bug Fixes", c.fixes},
		{"Performance", c.performance},
	}
	empty := true
	for _, g := range groups {
		if len(g.entries) == 0 {
			continue
		}
		empty = false
		fmt.Fprintf(&b, "\n### %s\n\n", g.title)
		for _, e := range g.entries {
			if e.scope != "" {
				fmt.Fprintf(&b, "- **%s:** %s\n", e.scope, e.text)
			} else {
				fmt.Fprintf(&b, "- %s\n", e.text)
			}
		}
	}
	if empty {
		b.WriteString("\nNo changes to features or fixes.\n")
	}
	return b.String()
}

// heading reports whether line is the heading of v's section: "## [v]"
// with a date or without, or "## v".
func heading(line string, v version) bool {
	rest, ok := strings.CutPrefix(line, "## ")
	if !ok {
		return false
	}
	return rest == v.String() || rest == "["+v.String()+"]" || strings.HasPrefix(rest, "["+v.String()+"] ")
}

// insertSection puts sec above the sections of the versions before, under
// the changelog's introduction. It fails when v has a section already.
func insertSection(changelog string, v version, sec string) (string, error) {
	lines := strings.SplitAfter(changelog, "\n")
	for i, line := range lines {
		if heading(strings.TrimRight(line, "\r\n"), v) {
			return "", fmt.Errorf("CHANGELOG.md has a section of %s already, at line %d", v, i+1)
		}
	}
	for i, line := range lines {
		if strings.HasPrefix(line, "## ") {
			return strings.Join(lines[:i], "") + sec + "\n" + strings.Join(lines[i:], ""), nil
		}
	}
	head := strings.TrimRight(changelog, "\n")
	if head == "" {
		return sec, nil
	}
	return head + "\n\n" + sec, nil
}

// notes returns the text of v's section of the changelog, without its
// heading, for the notes of the release.
func notes(changelog string, v version) (string, error) {
	lines := strings.Split(strings.ReplaceAll(changelog, "\r\n", "\n"), "\n")
	for i, line := range lines {
		if !heading(line, v) {
			continue
		}
		end := len(lines)
		for j := i + 1; j < len(lines); j++ {
			if strings.HasPrefix(lines[j], "## ") {
				end = j
				break
			}
		}
		return strings.Trim(strings.Join(lines[i+1:end], "\n"), "\n") + "\n", nil
	}
	return "", fmt.Errorf("CHANGELOG.md has no section of %s", v)
}

// setVersion changes the version of mygo.json to v, in place in its text
// so the rest of the file stays as it is, and reads it again to check it.
// It returns the version it had.
func setVersion(config []byte, v version) (out []byte, was string, err error) {
	var cfg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(config, &cfg); err != nil {
		return nil, "", fmt.Errorf("mygo.json: %w", err)
	}
	old := `"version": "` + cfg.Version + `"`
	if n := strings.Count(string(config), old); n != 1 {
		return nil, "", fmt.Errorf("mygo.json: found %s %d times, want once", old, n)
	}
	out = []byte(strings.Replace(string(config), old, `"version": "`+v.String()+`"`, 1))
	var check struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(out, &check); err != nil || check.Version != v.String() {
		return nil, "", fmt.Errorf("mygo.json: the version did not change to %s (%v)", v, err)
	}
	return out, cfg.Version, nil
}
