package main

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite the golden files of testdata")

// golden compares got with the file of testdata, which -update rewrites.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs (go test -update rewrites it):\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

var day = time.Date(2026, 5, 1, 9, 30, 0, 0, time.UTC)

func TestSection(t *testing.T) {
	msgs := []string{
		"chore: scaffold the MyGo native app",
		"feat(search): add pinyin initials matching",
		"fix(index): skip junctions on Windows\n\nThey loop back to their parents.",
		"docs: describe the release flow",
		"perf(match): avoid allocating in the ranking loop",
		"feat!: drop the old settings file",
		"refactor(settings)!: rename the hotkey key\n\nBREAKING CHANGE: settings.json keeps the hotkey as \"hotkey\"; set it again.",
		"Merge branch 'main' into feat/x",
		"Revert \"feat(search): add pinyin initials matching\"",
		"feat(calc): show the value of arithmetic typed in the panel",
		"chore(release): v0.1.0-beta.1",
	}
	got := section(version{0, 2, 0, 1}, day, groupCommits(msgs))
	golden(t, "section.golden", got)

	empty := section(version{0, 2, 1, 0}, day, groupCommits([]string{"docs: fix a typo", "ci: cache NSIS"}))
	if want := "## [0.2.1] - 2026-05-01\n\nNo changes to features or fixes.\n"; empty != want {
		t.Errorf("a release without changes:\n%s\nwant\n%s", empty, want)
	}
}

func TestInsertSection(t *testing.T) {
	intro := "# Changelog\n\nAll notable changes.\n"
	sec := "## [0.2.0] - 2026-05-01\n\n### Features\n\n- add x\n"
	first, err := insertSection(intro, version{0, 2, 0, 0}, sec)
	if err != nil {
		t.Fatal(err)
	}
	if want := intro + "\n" + sec; first != want {
		t.Errorf("the first section:\n%q\nwant\n%q", first, want)
	}
	next := "## [0.3.0-beta.1] - 2026-06-01\n\n### Bug Fixes\n\n- fix y\n"
	second, err := insertSection(first, version{0, 3, 0, 1}, next)
	if err != nil {
		t.Fatal(err)
	}
	if want := intro + "\n" + next + "\n" + sec; second != want {
		t.Errorf("the newest goes first:\n%q\nwant\n%q", second, want)
	}
	if _, err := insertSection(second, version{0, 2, 0, 0}, sec); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("a version written twice: %v", err)
	}
	if got, _ := insertSection("", version{0, 1, 0, 0}, sec); got != sec {
		t.Errorf("an empty changelog: %q", got)
	}
}

func TestNotes(t *testing.T) {
	changelog := "# Changelog\n\nIntro.\n\n## [0.3.0] - 2026-06-01\n\n### Features\n\n- **search:** add x\n\n## [0.2.0] - 2026-05-01\n\n### Bug Fixes\n\n- fix y\n"
	got, err := notes(changelog, version{0, 3, 0, 0})
	if err != nil || got != "### Features\n\n- **search:** add x\n" {
		t.Errorf("notes of 0.3.0 = %q, %v", got, err)
	}
	got, err = notes(strings.ReplaceAll(changelog, "\n", "\r\n"), version{0, 2, 0, 0})
	if err != nil || got != "### Bug Fixes\n\n- fix y\n" {
		t.Errorf("notes of 0.2.0, with CRLF = %q, %v", got, err)
	}
	if _, err := notes(changelog, version{0, 2, 0, 1}); err == nil {
		t.Error("a version without a section has notes")
	}
	// "## 0.2.0" without brackets, as MyGo reads too, and not a prefix of
	// another version.
	if got, err := notes("## 0.2.0\n\n- fix y\n\n## [0.2.0-beta.1]\n\n- fix z\n", version{0, 2, 0, 0}); err != nil || got != "- fix y\n" {
		t.Errorf("notes under ## 0.2.0 = %q, %v", got, err)
	}
}

func TestSetVersion(t *testing.T) {
	config := "{\n  \"name\": \"Quicklaunch\",\n  \"version\": \"0.1.0\",\n  \"macos\": {\n    \"minimumSystemVersion\": \"12.0\"\n  }\n}\n"
	out, was, err := setVersion([]byte(config), version{0, 2, 0, 1})
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(config, `"0.1.0"`, `"0.2.0-beta.1"`, 1); string(out) != want || was != "0.1.0" {
		t.Errorf("setVersion = %q, was %q", out, was)
	}
	// Written another way, the text is not replaced: the tool says so.
	if _, _, err := setVersion([]byte(`{"version":"0.1.0"}`), version{0, 2, 0, 0}); err == nil {
		t.Error("a version the tool cannot find in the text was changed")
	}
	if _, _, err := setVersion([]byte(`{`), version{0, 2, 0, 0}); err == nil {
		t.Error("broken JSON was taken")
	}
}
