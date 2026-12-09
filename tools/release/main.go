// Release cuts a release of Quicklaunch: it checks the version against the
// tags, writes the version's section of CHANGELOG.md from the commits since
// the version before, sets the version of mygo.json, commits
// "chore(release): v<version>" and tags it. It pushes nothing: it prints
// the command that publishes the release, which the release workflow then
// builds.
//
//	go run ./tools/release 0.2.0-beta.1          # cut a beta
//	go run ./tools/release -dry-run 0.2.0        # show what it would write and run, changing nothing
//	go run ./tools/release notes 0.2.0-beta.1    # print the version's section of CHANGELOG.md, for CI
//
// A beta, X.Y.Z-beta.N, lists the commits since the last tag; a release,
// X.Y.Z, those since the last release, its betas' included. Only features,
// fixes, performance work and breaking changes are listed. Releases are
// cut on main with no changes in the work tree; a version is never used
// twice, versions only go up, and the betas of a release come before it,
// numbered from 1 without gaps.
//
// It exits with status 1 when the release cannot be cut and 2 when it is
// run wrong.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const usage = `usage: release [-dry-run] <version>
       release notes <version>

<version> is X.Y.Z for a release or X.Y.Z-beta.N for a beta.`

func main() {
	os.Exit(run(os.Args[1:], ".", os.Stdout, os.Stderr, time.Now))
}

// run is the command, in the repository at dir, with now the time that
// dates the release.
func run(args []string, dir string, stdout, stderr io.Writer, now func() time.Time) int {
	if len(args) > 0 && args[0] == "notes" {
		if len(args) != 2 {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		if err := printNotes(dir, args[1], stdout); err != nil {
			fmt.Fprintln(stderr, "release:", err)
			return 1
		}
		return 0
	}
	fs := flag.NewFlagSet("release", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dryRun := fs.Bool("dry-run", false, "print what would be written and run, changing nothing")
	fs.Usage = func() { fmt.Fprintln(stderr, usage) }
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	if err := cut(repo{dir}, fs.Arg(0), *dryRun, stdout, now()); err != nil {
		fmt.Fprintln(stderr, "release:", err)
		return 1
	}
	return 0
}

func printNotes(dir, arg string, w io.Writer) error {
	v, err := parseVersion(arg)
	if err != nil {
		return err
	}
	changelog, err := os.ReadFile(filepath.Join(dir, "CHANGELOG.md"))
	if err != nil {
		return err
	}
	text, err := notes(string(changelog), v)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, text)
	return err
}

// cut releases arg, or prints what it would do when dryRun is set.
func cut(r repo, arg string, dryRun bool, w io.Writer, day time.Time) error {
	v, err := parseVersion(arg)
	if err != nil {
		return err
	}
	if branch, err := r.git("rev-parse", "--abbrev-ref", "HEAD"); err != nil {
		return err
	} else if branch != "main" {
		return fmt.Errorf("releases are cut on main, and this is %s", branch)
	}
	// Files git does not track are not in the release, so they are left
	// alone.
	if status, err := r.git("status", "--porcelain", "--untracked-files=no"); err != nil {
		return err
	} else if status != "" {
		return fmt.Errorf("the work tree has changes, which the release would leave out: commit or stash them\n%s", status)
	}
	tagged, err := r.versions()
	if err != nil {
		return err
	}
	if err := checkNext(v, tagged); err != nil {
		return err
	}
	since := ""
	if prev, ok := previous(v, tagged); ok {
		since = "v" + prev.String()
	}
	msgs, err := r.messages(since)
	if err != nil {
		return err
	}
	sec := section(v, day, groupCommits(msgs))

	changelogPath, configPath := filepath.Join(r.dir, "CHANGELOG.md"), filepath.Join(r.dir, "mygo.json")
	changelog, err := os.ReadFile(changelogPath)
	if err != nil {
		return err
	}
	nextChangelog, err := insertSection(string(changelog), v, sec)
	if err != nil {
		return err
	}
	config, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	nextConfig, was, err := setVersion(config, v)
	if err != nil {
		return err
	}

	tag := "v" + v.String()
	commit := [][]string{
		{"add", "CHANGELOG.md", "mygo.json"},
		{"commit", "-q", "-m", "chore(release): " + tag},
		{"tag", "-a", tag, "-m", "Quicklaunch " + v.String()},
	}
	push := "git push --atomic origin main " + tag
	from := "since the first commit"
	if since != "" {
		from = "since " + since
	}
	if dryRun {
		fmt.Fprintf(w, "Releasing %s would list the %d commit(s) %s. CHANGELOG.md would get:\n\n%s\n", v, len(msgs), from, sec)
		fmt.Fprintf(w, "mygo.json would go from version %s to %s, and then would run:\n\n", was, v)
		for _, args := range commit {
			fmt.Fprintf(w, "  git %s\n", quote(args))
		}
		fmt.Fprintf(w, "\nNothing was changed. The release would then be published with:\n\n  %s\n", push)
		return nil
	}

	if err := os.WriteFile(changelogPath, []byte(nextChangelog), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(configPath, nextConfig, 0o644); err != nil {
		return err
	}
	for _, args := range commit {
		if _, err := r.git(args...); err != nil {
			return err
		}
	}
	fmt.Fprintf(w, "Released %s from the %d commit(s) %s: committed \"chore(release): %s\" and tagged %s.\n", v, len(msgs), from, tag, tag)
	fmt.Fprintf(w, "Nothing was pushed. Publish it, which the release workflow builds, with:\n\n  %s\n", push)
	return nil
}

// quote writes git's arguments as a shell would read them.
func quote(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if a == "" || strings.ContainsAny(a, " \"'()$`\\") {
			a = `"` + strings.NewReplacer(`"`, `\"`, `$`, `\$`, "`", "\\`", `\`, `\\`).Replace(a) + `"`
		}
		out[i] = a
	}
	return strings.Join(out, " ")
}

// repo is the git repository at dir.
type repo struct{ dir string }

// git runs git in the repository and returns its output, trimmed.
func (r repo) git(args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", r.dir}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(exit.Stderr)))
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// versions returns the versions tagged v<version>, leaving out other tags.
func (r repo) versions() ([]version, error) {
	out, err := r.git("tag", "--list", "v*")
	if err != nil {
		return nil, err
	}
	var vs []version
	for tag := range strings.FieldsSeq(out) {
		if v, err := parseVersion(tag); err == nil {
			vs = append(vs, v)
		}
	}
	return vs, nil
}

// messages returns the messages of the commits since the revision since,
// or of every commit when it is "", oldest first, merges left out.
func (r repo) messages(since string) ([]string, error) {
	args := []string{"log", "--no-merges", "--reverse", "--format=%B%x00", "HEAD"}
	if since != "" {
		args = append(args, "^"+since)
	}
	out, err := r.git(args...)
	if err != nil {
		return nil, err
	}
	var msgs []string
	for msg := range strings.SplitSeq(out, "\x00") {
		if msg = strings.TrimSpace(msg); msg != "" {
			msgs = append(msgs, msg)
		}
	}
	return msgs, nil
}
