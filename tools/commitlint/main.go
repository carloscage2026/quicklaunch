// Commitlint checks commit messages against the convention of AGENTS.md
// ("提交规范"): Conventional Commits in English, with the types and scopes
// listed there.
//
//	go run ./tools/commitlint .git/COMMIT_EDITMSG     # a message file, as the commit-msg hook does
//	go run ./tools/commitlint -message "feat: add x"  # a message, such as a PR title
//	go run ./tools/commitlint -range origin/main..HEAD # every commit of a range, as CI does
//
// It exits with status 1 when a message breaks the convention and 2 when it
// cannot read one. -ci rejects fixup!, squash! and amend! commits, which
// are fine locally but are squashed before a branch merges; -range implies
// it. A range whose left side is 40 zeros, as a push of a new branch gives,
// checks every commit reachable from its right side.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/carloscage2026/quicklaunch/tools/internal/conventional"
)

const usage = `usage: commitlint [-ci] <message file>
       commitlint [-ci] -message <message>
       commitlint -range <from>..<to>`

const help = `Format: <type>(<scope>)!: <subject>, e.g. "feat(search): add pinyin initials matching".
The rules, types and scopes are in AGENTS.md, under 提交规范.`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, gitLog))
}

// logFunc returns the messages of the commits of a range, oldest first,
// each with its abbreviated hash.
type logFunc func(rng string) ([]commit, error)

type commit struct{ hash, msg string }

func run(args []string, stdout, stderr io.Writer, log logFunc) int {
	fs := flag.NewFlagSet("commitlint", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ci := fs.Bool("ci", false, "reject fixup!, squash! and amend! commits")
	message := fs.String("message", "", "check this message instead of a file")
	rng := fs.String("range", "", "check every commit of this git range, from..to")
	fs.Usage = func() { fmt.Fprintln(stderr, usage) }
	if err := fs.Parse(args); err != nil {
		return 2
	}
	opts := conventional.Options{CI: *ci}

	switch {
	case *rng != "":
		if *message != "" || fs.NArg() > 0 {
			fs.Usage()
			return 2
		}
		commits, err := log(*rng)
		if err != nil {
			fmt.Fprintln(stderr, "commitlint:", err)
			return 2
		}
		opts.CI = true
		failed := 0
		for _, c := range commits {
			if report(stderr, c.hash+" "+firstLine(c.msg), conventional.Lint(c.msg, opts)) {
				failed++
			}
		}
		if failed > 0 {
			fmt.Fprintf(stderr, "\n%d of %d commit(s) break the convention.\n%s\n", failed, len(commits), help)
			return 1
		}
		fmt.Fprintf(stdout, "commitlint: %d commit(s) follow the convention\n", len(commits))
		return 0

	case *message != "":
		if fs.NArg() > 0 {
			fs.Usage()
			return 2
		}
		return single(stderr, *message, opts)

	case fs.NArg() == 1:
		b, err := os.ReadFile(fs.Arg(0))
		if err != nil {
			fmt.Fprintln(stderr, "commitlint:", err)
			return 2
		}
		return single(stderr, string(b), opts)
	}
	fs.Usage()
	return 2
}

func single(stderr io.Writer, msg string, opts conventional.Options) int {
	if report(stderr, firstLine(conventional.Clean(msg)), conventional.Lint(msg, opts)) {
		fmt.Fprintf(stderr, "\n%s\n", help)
		return 1
	}
	return 0
}

// report prints the problems of a message under its title, and reports
// whether there were any.
func report(w io.Writer, title string, problems []string) bool {
	if len(problems) == 0 {
		return false
	}
	fmt.Fprintf(w, "commitlint: %q breaks the commit convention:\n", title)
	for _, p := range problems {
		fmt.Fprintln(w, "  -", p)
	}
	return true
}

func firstLine(msg string) string {
	line, _, _ := strings.Cut(msg, "\n")
	return line
}

// gitLog reads a range's commits with git, merges left out: they are
// squashed away when the branch merges.
func gitLog(rng string) ([]commit, error) {
	from, to, ok := strings.Cut(rng, "..")
	if !ok || to == "" || strings.HasPrefix(to, ".") {
		return nil, fmt.Errorf("range %q is not <from>..<to>", rng)
	}
	revs := []string{"rev-list", "--no-merges", "--reverse", to}
	if from != "" && strings.Trim(from, "0") != "" {
		revs = append(revs, "^"+from)
	}
	out, err := git(revs...)
	if err != nil {
		return nil, err
	}
	var commits []commit
	for hash := range strings.FieldsSeq(out) {
		msg, err := git("log", "-1", "--format=%B", hash)
		if err != nil {
			return nil, err
		}
		commits = append(commits, commit{hash: hash[:min(len(hash), 12)], msg: msg})
	}
	return commits, nil
}

func git(args ...string) (string, error) {
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(exit.Stderr)))
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}
