package conventional

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestLint(t *testing.T) {
	long := "feat(search): " + strings.Repeat("a", MaxHeader-len("feat(search): ")+1)
	for _, tc := range []struct {
		name string
		msg  string
		ci   bool
		want []string // substrings of the problems, in order; none for a valid message
	}{
		{name: "type only", msg: "chore: set up commit linting"},
		{name: "type and scope", msg: "feat(search): add pinyin initials matching"},
		{name: "breaking with bang", msg: "feat(settings)!: drop the v0 settings file"},
		{name: "every type", msg: "style: format the panel view"},
		{name: "body and footer", msg: "fix(index): skip junctions\n\nJunctions loop back into the tree, which made scans endless.\n\nBREAKING CHANGE: the index is rebuilt once"},
		{name: "comments and scissors", msg: "# Please enter the commit message\nfix(panel): hide on blur\n# On branch main\n# ------------------------ >8 ------------------------\ndiff --git a/x b/x\nAdded stuff\n"},
		{name: "trailing blank lines and CRLF", msg: "docs: describe the release flow\r\n\r\n"},
		{name: "long URL in body", msg: "docs: link the updater guide\n\nSee https://example.com/" + strings.Repeat("x", 120)},
		{name: "header at the limit", msg: long[:len(long)-1]},
		{name: "fixup locally", msg: "fixup! feat(search): add pinyin initials matching"},
		{name: "git merge", msg: "Merge branch 'main' into feature/index"},
		{name: "git revert", msg: "Revert \"feat(calc): add the calculator\"\n\nThis reverts commit 0123456789abcdef."},
		{name: "conventional revert", msg: "revert: feat(calc): add the calculator"},

		{name: "no type", msg: "Add stuff", want: []string{`not "<type>(<scope>): <subject>"`}},
		{name: "unknown type", msg: "feature: add things", want: []string{`type "feature" is not one of`}},
		{name: "unknown scope", msg: "fix(ui): align rows", want: []string{`scope "ui" is not one of`}},
		{name: "empty scope", msg: "fix(): align rows", want: []string{"empty parentheses"}},
		{name: "no space after colon", msg: "fix:align rows", want: []string{`not "<type>(<scope>): <subject>"`}},
		{name: "empty subject", msg: "fix: ", want: []string{`not "<type>(<scope>): <subject>"`}},
		{name: "capital subject", msg: "fix(panel): Hide on blur", want: []string{"lowercase"}},
		{name: "period", msg: "fix(panel): hide on blur.", want: []string{"without a period"}},
		{name: "past tense", msg: "fix(panel): fixed the blur", want: []string{`"fix", not "fixed"`}},
		{name: "third person", msg: "feat(calc): adds functions", want: []string{`"add", not "adds"`}},
		{name: "double space", msg: "fix(panel): hide  on blur", want: []string{"extra spaces"}},
		{name: "too long", msg: long, want: []string{"at most 72"}},
		{name: "chinese subject", msg: "feat(search): 支持拼音首字母匹配", want: []string{"in English"}},
		{name: "full-width colon", msg: "feat(search)：add matching", want: []string{"in English", `not "<type>(<scope>): <subject>"`}},
		{name: "no blank line", msg: "fix(index): skip junctions\nThey loop.", want: []string{"blank line"}},
		{name: "long body line", msg: "fix(index): skip junctions\n\n" + strings.Repeat("word ", 21), want: []string{"body line 2 has 104 characters"}},
		{name: "lowercase breaking footer", msg: "feat(settings): move files\n\nbreaking change: the old file is ignored", want: []string{"BREAKING CHANGE: <what breaks>"}},
		{name: "skip ci", msg: "docs: fix a typo [skip ci]", want: []string{`"[skip ci]"`}},
		{name: "skip ci quoted in body", msg: "ci: explain the rule\n\nNever write \"[CI SKIP]\" here.", want: []string{`"[ci skip]"`}},
		{name: "skip-checks trailer", msg: "docs: fix a typo\n\nskip-checks: true", want: []string{`"skip-checks: true"`}},
		{name: "fixup in CI", msg: "fixup! feat(search): add matching", ci: true, want: []string{"squashed before the branch merges"}},
		{name: "squash in CI", msg: "squash! fix: x", ci: true, want: []string{"squashed before the branch merges"}},
		{name: "empty", msg: "# only a comment\n\n", want: []string{"the message is empty"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Lint(tc.msg, Options{CI: tc.ci})
			if len(got) != len(tc.want) {
				t.Fatalf("Lint(%q) = %q, want %d problem(s) like %q", tc.msg, got, len(tc.want), tc.want)
			}
			for i, w := range tc.want {
				if !strings.Contains(got[i], w) {
					t.Errorf("problem %d = %q, want it to contain %q", i, got[i], w)
				}
			}
		})
	}
}

func TestParse(t *testing.T) {
	c, err := Parse("feat(search)!: add pinyin matching\n\nWhy it changed.\n\nBREAKING CHANGE: settings are reset\n")
	if err != nil {
		t.Fatal(err)
	}
	want := Commit{Type: "feat", Scope: "search", Subject: "add pinyin matching", Breaking: true,
		Body: "Why it changed.\n\nBREAKING CHANGE: settings are reset", BreakingNote: "settings are reset"}
	if c != want {
		t.Errorf("Parse = %+v, want %+v", c, want)
	}

	c, err = Parse("fix: handle empty queries\n\nBREAKING-CHANGE: the old flag is gone")
	if err != nil || !c.Breaking || c.Scope != "" || c.BreakingNote != "the old flag is gone" {
		t.Errorf("Parse with a BREAKING-CHANGE footer = %+v, %v", c, err)
	}
	if _, err := Parse("Update README"); err == nil {
		t.Error("Parse accepted a message that is not conventional")
	}
}

func TestIsAutosquashAndGitGenerated(t *testing.T) {
	if !IsAutosquash("# comment\nfixup! feat: x") || IsAutosquash("feat: fixup! x") {
		t.Error("IsAutosquash")
	}
	if !IsGitGenerated("Merge pull request #12 from a/b") || IsGitGenerated("merge: things") {
		t.Error("IsGitGenerated")
	}
}

// documented returns the backquoted names in the first column of the
// table under the AGENTS.md heading section, up to the next heading.
func documented(t *testing.T, section, column string) []string {
	t.Helper()
	b, err := os.ReadFile("../../../AGENTS.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	start := strings.Index(text, section)
	if start < 0 {
		t.Fatalf("AGENTS.md has no %q", section)
	}
	text = text[start+len(section):]
	for _, next := range []string{"\n### ", "\n## "} {
		if end := strings.Index(text, next); end >= 0 {
			text = text[:end]
		}
	}
	row := regexp.MustCompile("(?m)^\\| `([a-z0-9-]+)` \\|")
	var names []string
	for _, m := range row.FindAllStringSubmatch(text, -1) {
		names = append(names, m[1])
	}
	if len(names) == 0 {
		t.Fatalf("no %s rows under %q in AGENTS.md", column, section)
	}
	return names
}

// TestScopesDocumented keeps the scope table of AGENTS.md and Scopes the
// same, in the same order.
func TestScopesDocumented(t *testing.T) {
	if got := documented(t, "### scope", "scope"); !slices.Equal(got, Scopes) {
		t.Errorf("AGENTS.md lists the scopes %q, the linter %q", got, Scopes)
	}
}

// TestTypesDocumented does the same for the types.
func TestTypesDocumented(t *testing.T) {
	if got := documented(t, "### type", "type"); !slices.Equal(got, Types) {
		t.Errorf("AGENTS.md lists the types %q, the linter %q", got, Types)
	}
}
