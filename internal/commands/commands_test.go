package commands

import (
	"errors"
	"os/exec"
	"slices"
	"testing"
)

func TestURL(t *testing.T) {
	google := Defaults()[0]
	for _, tc := range []struct {
		query, want string
	}{
		{"mygo", "https://www.google.com/search?q=mygo"},
		{"天气 北京", "https://www.google.com/search?q=%E5%A4%A9%E6%B0%94+%E5%8C%97%E4%BA%AC"},
		{"a&b=c", "https://www.google.com/search?q=a%26b%3Dc"},
		{"x#y", "https://www.google.com/search?q=x%23y"},
		{"", "https://www.google.com/search?q="},
	} {
		got, err := google.URL(tc.query)
		if err != nil || got != tc.want {
			t.Errorf("URL(%q) = %q, %v; want %q", tc.query, got, err, tc.want)
		}
	}
	bookmark := Command{Keyword: "mail", Kind: URL, Target: "mailto:?subject={query}"}
	if got, err := bookmark.URL("hi there"); err != nil || got != "mailto:?subject=hi+there" {
		t.Errorf("a mailto command = %q, %v", got, err)
	}
}

func TestURLRejectsSchemes(t *testing.T) {
	for _, target := range []string{
		"file:///etc/{query}",
		"javascript:alert('{query}')",
		"JavaScript:alert(1)",
		"data:text/html,{query}",
		"about:blank",
	} {
		c := Command{Keyword: "x", Kind: URL, Target: target}
		if _, err := c.URL("q"); !errors.Is(err, ErrScheme) {
			t.Errorf("URL of %q = %v, want ErrScheme", target, err)
		}
	}
	for _, target := range []string{"no scheme {query}", "https:///path", "https://"} {
		c := Command{Keyword: "x", Kind: URL, Target: target}
		if _, err := c.URL("q"); !errors.Is(err, ErrBadURL) {
			t.Errorf("URL of %q = %v, want ErrBadURL", target, err)
		}
	}
}

func TestCommandArguments(t *testing.T) {
	c := Command{Keyword: "rg", Kind: Run, Target: "/usr/local/bin/rg", Args: []string{"--fixed-strings", "{query}", "--glob=*{query}*"}}
	cmd, err := c.Command(`it's "quoted" ; rm -rf ~`, func(string) (string, error) { t.Fatal("an absolute program looked up"); return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/usr/local/bin/rg", "--fixed-strings", `it's "quoted" ; rm -rf ~`, `--glob=*it's "quoted" ; rm -rf ~*`}
	if cmd.Path != "/usr/local/bin/rg" || !slices.Equal(cmd.Args, want) {
		t.Errorf("command %q %q, want %q", cmd.Path, cmd.Args, want)
	}

	byName := Command{Keyword: "code", Kind: Run, Target: "code", Args: []string{"{query}"}}
	cmd, err = byName.Command("/tmp/x", func(name string) (string, error) {
		if name != "code" {
			t.Errorf("looked up %q", name)
		}
		return "/opt/bin/code", nil
	})
	if err != nil || cmd.Path != "/opt/bin/code" || !slices.Equal(cmd.Args, []string{"code", "/tmp/x"}) {
		t.Errorf("a program by name: %q %q, %v", cmd.Path, cmd.Args, err)
	}
	if _, err := byName.Command("x", func(string) (string, error) { return "", exec.ErrNotFound }); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("a program not found: %v", err)
	}
	if _, err := Defaults()[0].Command("x", nil); err == nil {
		t.Error("a web search ran a program")
	}
}

func TestCheck(t *testing.T) {
	for _, tc := range []struct {
		c    Command
		want error
	}{
		{Defaults()[0], nil},
		{Command{Keyword: "ql", Kind: Open, Target: "/Users/ada/Projects"}, nil},
		{Command{Keyword: "ql", Kind: Open, Target: `C:\Users\ada\Projects`}, nil},
		{Command{Keyword: "rg", Kind: Run, Target: "rg", Args: []string{"{query}"}}, nil},
		{Command{Keyword: "", Kind: URL, Target: "https://x.com/{query}"}, ErrNoKeyword},
		{Command{Keyword: "g g", Kind: URL, Target: "https://x.com/{query}"}, ErrKeywordSpace},
		{Command{Keyword: "x", Kind: URL, Target: "  "}, ErrNoTarget},
		{Command{Keyword: "x", Kind: URL, Target: "file:///{query}"}, ErrScheme},
		{Command{Keyword: "x", Kind: Open, Target: "Projects/app"}, ErrRelativePath},
		{Command{Keyword: "x", Kind: Run, Target: "./run.sh"}, ErrRelativePath},
		{Command{Keyword: "x", Kind: Run, Target: "/bin/{query}"}, ErrQueryInProgram},
		{Command{Keyword: "x", Kind: "shell", Target: "ls"}, ErrKind},
	} {
		if err := tc.c.Check(); !errors.Is(err, tc.want) && !(tc.want == nil && err == nil) {
			t.Errorf("Check(%+v) = %v, want %v", tc.c, err, tc.want)
		}
	}
}

func TestCheckAll(t *testing.T) {
	if i, err := CheckAll(Defaults()); err != nil {
		t.Errorf("the defaults: %d, %v", i, err)
	}
	cmds := append(Defaults(), Command{Keyword: "GG", Name: "Again", Kind: URL, Target: "https://x.com/?q={query}"})
	if i, err := CheckAll(cmds); !errors.Is(err, ErrDuplicate) || i != 4 {
		t.Errorf("a duplicate keyword: %d, %v", i, err)
	}
	if i, err := CheckAll([]Command{{Keyword: "ok", Kind: URL, Target: "https://x.com"}, {Kind: URL}}); !errors.Is(err, ErrNoKeyword) || i != 1 {
		t.Errorf("an empty keyword: %d, %v", i, err)
	}
	// The keyword's problem before the target's.
	if _, err := CheckAll(append(Defaults(), Command{Keyword: "gg", Kind: Open, Target: "relative"})); !errors.Is(err, ErrDuplicate) {
		t.Errorf("a duplicate with a bad path: %v, want ErrDuplicate", err)
	}
}

func TestMatch(t *testing.T) {
	cmds := Defaults()
	for _, tc := range []struct {
		text, keyword, query string
		ok                   bool
	}{
		{"gg mygo", "gg", "mygo", true},
		{"GG  mygo  ", "gg", "mygo", true},
		{"bd 天气", "bd", "天气", true},
		{"gg ", "gg", "", true},
		{"  gh mygo", "gh", "mygo", true},
		{"gg", "", "", false},
		{"ggg mygo", "", "", false},
		{"mygo gg", "", "", false},
	} {
		c, q, ok := Match(cmds, tc.text)
		if ok != tc.ok || c.Keyword != tc.keyword || q != tc.query {
			t.Errorf("Match(%q) = %q, %q, %v; want %q, %q, %v", tc.text, c.Keyword, q, ok, tc.keyword, tc.query, tc.ok)
		}
	}
}

func TestFindAndFirstURL(t *testing.T) {
	cmds := append([]Command{{Keyword: "ql", Kind: Open, Target: "/x"}}, Defaults()...)
	if c, ok := Find(cmds, "BING"); !ok || c.Name != "Bing" {
		t.Errorf("Find(BING) = %+v, %v", c, ok)
	}
	if _, ok := Find(cmds, "nope"); ok {
		t.Error("Find(nope) found one")
	}
	if c, ok := FirstURL(cmds); !ok || c.Keyword != "gg" {
		t.Errorf("FirstURL = %+v, %v", c, ok)
	}
	if _, ok := FirstURL(cmds[:1]); ok {
		t.Error("FirstURL found a web search among none")
	}
}

func TestCloneAndEqual(t *testing.T) {
	c := Command{Keyword: "rg", Kind: Run, Target: "rg", Args: []string{"{query}"}}
	d := c.Clone()
	d.Args[0] = "changed"
	if c.Args[0] != "{query}" || c.Equal(d) || !c.Equal(c.Clone()) {
		t.Error("Clone shares its arguments, or Equal is wrong")
	}
}
