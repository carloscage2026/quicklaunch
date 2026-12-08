package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func noLog(string) ([]commit, error) { return nil, errors.New("no git in this test") }

func runCmd(t *testing.T, log logFunc, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut, log)
	return code, out.String(), errOut.String()
}

func TestRunMessageFile(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good")
	bad := filepath.Join(dir, "bad")
	fixup := filepath.Join(dir, "fixup")
	for path, msg := range map[string]string{
		good:  "chore: set up commit linting\n# Please enter the commit message\n",
		bad:   "Add stuff\n",
		fixup: "fixup! chore: set up commit linting\n",
	} {
		if err := os.WriteFile(path, []byte(msg), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if code, _, stderr := runCmd(t, noLog, good); code != 0 {
		t.Errorf("good message: exit %d, %s", code, stderr)
	}
	code, _, stderr := runCmd(t, noLog, bad)
	if code != 1 || !strings.Contains(stderr, `"Add stuff" breaks the commit convention`) || !strings.Contains(stderr, "Format: <type>(<scope>)!: <subject>") {
		t.Errorf("bad message: exit %d, %s", code, stderr)
	}
	if code, _, stderr := runCmd(t, noLog, fixup); code != 0 {
		t.Errorf("fixup! locally: exit %d, %s", code, stderr)
	}
	if code, _, _ := runCmd(t, noLog, "-ci", fixup); code != 1 {
		t.Errorf("fixup! with -ci: exit %d, want 1", code)
	}
	if code, _, _ := runCmd(t, noLog, filepath.Join(dir, "missing")); code != 2 {
		t.Errorf("missing file: exit %d, want 2", code)
	}
}

func TestRunMessageFlag(t *testing.T) {
	if code, _, stderr := runCmd(t, noLog, "-message", "feat(search): add pinyin initials matching"); code != 0 {
		t.Errorf("exit %d, %s", code, stderr)
	}
	if code, _, _ := runCmd(t, noLog, "-message", "update"); code != 1 {
		t.Errorf("a PR titled update: exit %d, want 1", code)
	}
}

func TestRunUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"a", "b"}, {"-message", "fix: x", "file"}, {"-range", "a..b", "file"}, {"-nope"}} {
		if code, _, _ := runCmd(t, noLog, args...); code != 2 {
			t.Errorf("run(%q) = %d, want 2", args, code)
		}
	}
}

func TestRunRange(t *testing.T) {
	log := func(rng string) ([]commit, error) {
		if rng != "base..head" {
			t.Errorf("range %q", rng)
		}
		return []commit{
			{"aaaa", "chore: scaffold the app"},
			{"bbbb", "Fix things"},
			{"cccc", "fixup! chore: scaffold the app"},
		}, nil
	}
	code, _, stderr := runCmd(t, log, "-range", "base..head")
	if code != 1 || !strings.Contains(stderr, `"bbbb Fix things"`) || !strings.Contains(stderr, `"cccc fixup! chore: scaffold the app"`) ||
		!strings.Contains(stderr, "2 of 3 commit(s)") || strings.Contains(stderr, "aaaa") {
		t.Errorf("exit %d, %s", code, stderr)
	}

	ok := func(string) ([]commit, error) { return []commit{{"aaaa", "feat: add x"}}, nil }
	if code, stdout, _ := runCmd(t, ok, "-range", "base..head"); code != 0 || !strings.Contains(stdout, "1 commit(s) follow") {
		t.Errorf("exit %d, %s", code, stdout)
	}
	if code, _, _ := runCmd(t, noLog, "-range", "base..head"); code != 2 {
		t.Errorf("a failing git: exit %d, want 2", code)
	}
}

// TestGitLog runs git on a repository of its own.
func TestGitLog(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	emptyConfig := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(emptyConfig, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	gitRun := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		// An empty global configuration, so the user's (signing, hooks)
		// does not apply.
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
			"GIT_CONFIG_GLOBAL="+emptyConfig, "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %q: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	gitRun("init", "-q", "-b", "main")
	gitRun("commit", "-q", "--allow-empty", "-m", "chore: first")
	first := gitRun("rev-parse", "HEAD")
	gitRun("commit", "-q", "--allow-empty", "-m", "feat: second\n\nWith a body.")
	gitRun("commit", "-q", "--allow-empty", "-m", "fix: third")

	commits, err := gitLog(first + "..HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 2 || !strings.HasPrefix(commits[0].msg, "feat: second\n\nWith a body.") || !strings.HasPrefix(commits[1].msg, "fix: third") {
		t.Errorf("gitLog = %q", commits)
	}
	all, err := gitLog(strings.Repeat("0", 40) + "..HEAD")
	if err != nil || len(all) != 3 || !strings.HasPrefix(all[0].msg, "chore: first") {
		t.Errorf("gitLog from zeros = %q, %v", all, err)
	}
	if _, err := gitLog("HEAD"); err == nil {
		t.Error("a range without .. was accepted")
	}
	if _, err := gitLog("nope..HEAD"); err == nil {
		t.Error("an unknown revision was accepted")
	}
}
