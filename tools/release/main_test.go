package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const config = `{
  "name": "Quicklaunch",
  "version": "0.1.0",
  "macos": { "minimumSystemVersion": "12.0" }
}
`

const intro = "# Changelog\n\nAll notable changes to Quicklaunch are documented in this file.\n"

// testRepo is a git repository of its own, with mygo.json and
// CHANGELOG.md, whose git ignores the user's configuration.
type testRepo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T) *testRepo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	emptyConfig := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(emptyConfig, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// The tool's git reads them too: no signing or hooks of the user's.
	for k, v := range map[string]string{
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.com",
		"GIT_CONFIG_GLOBAL": emptyConfig, "GIT_CONFIG_NOSYSTEM": "1",
	} {
		t.Setenv(k, v)
	}
	r := &testRepo{t: t, dir: t.TempDir()}
	r.git("init", "-q", "-b", "main")
	r.write("mygo.json", config)
	r.write("CHANGELOG.md", intro)
	r.git("add", ".")
	r.git("commit", "-q", "-m", "chore: scaffold the MyGo native app")
	return r
}

func (r *testRepo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", r.dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %q: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *testRepo) write(name, text string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.dir, name), []byte(text), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *testRepo) read(name string) string {
	r.t.Helper()
	b, err := os.ReadFile(filepath.Join(r.dir, name))
	if err != nil {
		r.t.Fatal(err)
	}
	return string(b)
}

func (r *testRepo) commit(msgs ...string) {
	r.t.Helper()
	for _, msg := range msgs {
		r.git("commit", "-q", "--allow-empty", "-m", msg)
	}
}

func (r *testRepo) run(args ...string) (code int, stdout, stderr string) {
	r.t.Helper()
	var out, errOut bytes.Buffer
	code = run(args, r.dir, &out, &errOut, func() time.Time { return day })
	return code, out.String(), errOut.String()
}

func TestReleaseBetasThenRelease(t *testing.T) {
	r := newRepo(t)
	r.commit("feat(search): add pinyin initials matching", "fix(index): skip junctions on Windows")
	code, stdout, stderr := r.run("0.1.0-beta.1")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "git push --atomic origin main v0.1.0-beta.1") || !strings.Contains(stdout, "Nothing was pushed") {
		t.Errorf("stdout %s", stdout)
	}
	if got := r.git("log", "-1", "--format=%s"); got != "chore(release): v0.1.0-beta.1" {
		t.Errorf("the release commit is %q", got)
	}
	if got := r.git("cat-file", "-t", "v0.1.0-beta.1"); got != "tag" {
		t.Errorf("v0.1.0-beta.1 is a %s, want an annotated tag", got)
	}
	if got := r.git("status", "--porcelain"); got != "" {
		t.Errorf("the release left changes: %s", got)
	}
	if !strings.Contains(r.read("mygo.json"), `"version": "0.1.0-beta.1"`) {
		t.Errorf("mygo.json %s", r.read("mygo.json"))
	}
	changelog := r.read("CHANGELOG.md")
	if !strings.HasPrefix(changelog, intro+"\n## [0.1.0-beta.1] - 2026-05-01\n") ||
		!strings.Contains(changelog, "- **search:** add pinyin initials matching") || !strings.Contains(changelog, "- **index:** skip junctions on Windows") {
		t.Errorf("CHANGELOG.md:\n%s", changelog)
	}

	// The next beta lists what came since the last one.
	r.commit("feat(calc): show the value of arithmetic typed in the panel")
	if code, _, stderr := r.run("0.1.0-beta.2"); code != 0 {
		t.Fatalf("beta.2: exit %d: %s", code, stderr)
	}
	beta2, err := notes(r.read("CHANGELOG.md"), version{0, 1, 0, 2})
	if err != nil || !strings.Contains(beta2, "calc") || strings.Contains(beta2, "pinyin") {
		t.Errorf("beta.2's notes %q, %v", beta2, err)
	}

	// The release lists everything since the release before: none here,
	// so every commit, the betas' too.
	r.commit("perf(match): avoid allocating in the ranking loop")
	if code, _, stderr := r.run("0.1.0"); code != 0 {
		t.Fatalf("0.1.0: exit %d: %s", code, stderr)
	}
	release, err := notes(r.read("CHANGELOG.md"), version{0, 1, 0, 0})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"pinyin", "junctions", "calc", "ranking loop", "### Features", "### Bug Fixes", "### Performance"} {
		if !strings.Contains(release, want) {
			t.Errorf("0.1.0's notes lack %q:\n%s", want, release)
		}
	}
	if strings.Contains(release, "v0.1.0-beta") {
		t.Errorf("0.1.0's notes list the release commits:\n%s", release)
	}

	// After it, the next beta starts from the release.
	r.commit("fix(panel): keep the query when the panel hides")
	if code, _, stderr := r.run("0.1.1-beta.1"); code != 0 {
		t.Fatalf("0.1.1-beta.1: exit %d: %s", code, stderr)
	}
	next, _ := notes(r.read("CHANGELOG.md"), version{0, 1, 1, 1})
	if !strings.Contains(next, "keep the query") || strings.Contains(next, "ranking loop") {
		t.Errorf("0.1.1-beta.1's notes:\n%s", next)
	}
}

func TestDryRunChangesNothing(t *testing.T) {
	r := newRepo(t)
	r.commit("feat(search): add pinyin initials matching")
	head := r.git("rev-parse", "HEAD")
	code, stdout, stderr := r.run("--dry-run", "0.1.0-beta.1")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, want := range []string{
		"## [0.1.0-beta.1] - 2026-05-01", "- **search:** add pinyin initials matching",
		"from version 0.1.0 to 0.1.0-beta.1", `git commit -q -m "chore(release): v0.1.0-beta.1"`,
		`git tag -a v0.1.0-beta.1 -m "Quicklaunch 0.1.0-beta.1"`, "Nothing was changed",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the dry run says nothing of %q:\n%s", want, stdout)
		}
	}
	if r.git("rev-parse", "HEAD") != head || r.git("tag") != "" || r.git("status", "--porcelain") != "" {
		t.Error("the dry run committed, tagged or changed files")
	}
	if r.read("mygo.json") != config || r.read("CHANGELOG.md") != intro {
		t.Error("the dry run wrote the files")
	}
}

func TestReleaseRefuses(t *testing.T) {
	r := newRepo(t)
	r.commit("feat: add x")
	if code, _, stderr := r.run("0.1.0-beta.1"); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, tc := range []struct {
		name, version, err string
	}{
		{"an invalid version", "0.2", "is not a version"},
		{"a version used", "0.1.0-beta.1", "tagged already"},
		{"an older version", "0.0.9", "older than v0.1.0-beta.1"},
		{"a gap in the betas", "0.1.0-beta.3", "the next beta of 0.1.0 is 0.1.0-beta.2"},
	} {
		code, _, stderr := r.run(tc.version)
		if code != 1 || !strings.Contains(stderr, tc.err) {
			t.Errorf("%s: exit %d, %s", tc.name, code, stderr)
		}
	}

	r.write("mygo.json", strings.Replace(config, "Quicklaunch", "Changed", 1))
	if code, _, stderr := r.run("0.1.0-beta.2"); code != 1 || !strings.Contains(stderr, "the work tree has changes") {
		t.Errorf("a dirty work tree: exit %d, %s", code, stderr)
	}
	r.git("checkout", "--", "mygo.json")
	r.write("notes.txt", "an untracked file is not in the release")

	r.git("checkout", "-q", "-b", "feat/x")
	if code, _, stderr := r.run("0.1.0-beta.2"); code != 1 || !strings.Contains(stderr, "cut on main, and this is feat/x") {
		t.Errorf("off main: exit %d, %s", code, stderr)
	}
	r.git("checkout", "-q", "main")
	if code, _, stderr := r.run("0.1.0-beta.2"); code != 0 {
		t.Errorf("with an untracked file: exit %d, %s", code, stderr)
	}
}

func TestNotesCommand(t *testing.T) {
	r := newRepo(t)
	r.commit("feat(search): add pinyin initials matching")
	if code, _, stderr := r.run("0.1.0-beta.1"); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	code, stdout, stderr := r.run("notes", "v0.1.0-beta.1")
	if code != 0 || stdout != "### Features\n\n- **search:** add pinyin initials matching\n" {
		t.Errorf("notes: exit %d, %q, %s", code, stdout, stderr)
	}
	if code, _, stderr := r.run("notes", "0.1.0"); code != 1 || !strings.Contains(stderr, "no section of 0.1.0") {
		t.Errorf("notes of a version not released: exit %d, %s", code, stderr)
	}
}

func TestUsage(t *testing.T) {
	r := newRepo(t)
	for _, args := range [][]string{nil, {"0.1.0", "0.2.0"}, {"notes"}, {"-nope", "0.1.0"}} {
		if code, _, _ := r.run(args...); code != 2 {
			t.Errorf("run(%q) = %d, want 2", args, code)
		}
	}
}
