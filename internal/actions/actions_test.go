package actions

import (
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/carloscage2026/quicklaunch/internal/commands"
	"github.com/carloscage2026/quicklaunch/internal/search"
	"github.com/carloscage2026/quicklaunch/internal/system"
)

func TestOpen(t *testing.T) {
	shell := &system.Fake{}
	r := Runner{Shell: shell}
	for _, res := range []search.Result{
		{Kind: search.KindApp, Title: "Safari", AppID: "com.apple.Safari", Path: "/Applications/Safari.app"},
		{Kind: search.KindFolder, Path: "/Users/ada/Documents"},
		{Kind: search.KindFile, Path: "/Users/ada/a.txt"},
	} {
		if err := r.Open(res); err != nil {
			t.Errorf("Open(%+v) = %v", res, err)
		}
	}
	want := []string{"launch com.apple.Safari", "open /Users/ada/Documents", "open /Users/ada/a.txt"}
	if got := shell.Calls(); !slices.Equal(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}
	if err := r.Open(search.Result{Kind: search.KindFile}); !errors.Is(err, ErrNoPath) {
		t.Errorf("Open without a path = %v", err)
	}
	if err := r.Open(search.Result{}); err == nil {
		t.Error("Open of a result without a kind succeeded")
	}
	shell.Err = errors.New("denied")
	if err := r.Open(search.Result{Kind: search.KindFile, Path: "/x"}); !errors.Is(err, shell.Err) {
		t.Errorf("Open's error = %v, want the shell's", err)
	}
}

func TestFor(t *testing.T) {
	all := []ID{Open, Reveal, CopyPath, Terminal, Favorite, Trash}
	for _, tc := range []struct {
		r    search.Result
		goos string
		want []ID
	}{
		{search.Result{Kind: search.KindFile, Path: "/a.txt"}, "darwin", all},
		{search.Result{Kind: search.KindFolder, Path: `C:\Data`}, "windows", all},
		{search.Result{Kind: search.KindApp, Path: "/Applications/Safari.app"}, "darwin", []ID{Open, Reveal, CopyPath, Favorite}},
		{search.Result{Kind: search.KindApp, Path: `shell:AppsFolder\Microsoft.WindowsCalculator_8wekyb3d8bbwe!App`}, "windows", []ID{Open, Favorite}},
		{search.Result{Kind: search.KindWeb, URL: "https://x.com"}, "darwin", []ID{Open}},
		{search.Result{Kind: search.KindCommand, Keyword: "ql"}, "windows", []ID{Open}},
		{search.Result{Kind: search.KindCalc, Title: "27"}, "darwin", []ID{CopyResult}},
		{search.Result{Kind: search.KindFile}, "darwin", nil},
		{search.Result{}, "darwin", nil},
	} {
		if got := For(tc.r, tc.goos); !slices.Equal(got, tc.want) {
			t.Errorf("For(%+v, %s) = %q, want %q", tc.r, tc.goos, got, tc.want)
		}
	}
}

func TestRevealAndTrash(t *testing.T) {
	shell := &system.Fake{}
	r := Runner{Shell: shell}
	file := search.Result{Kind: search.KindFile, Path: "/Users/ada/old.txt"}
	if err := r.Reveal(file); err != nil {
		t.Fatal(err)
	}
	if err := r.Trash(file); err != nil {
		t.Fatal(err)
	}
	if got, want := shell.Calls(), []string{"show /Users/ada/old.txt", "trash /Users/ada/old.txt"}; !slices.Equal(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}
	if err := r.Trash(search.Result{Kind: search.KindApp, Path: "/Applications/Safari.app"}); err == nil {
		t.Error("an app was moved to the trash")
	}
	if err := r.Reveal(search.Result{Kind: search.KindFile}); !errors.Is(err, ErrNoPath) {
		t.Errorf("Reveal without a path = %v", err)
	}
	shell.Err = errors.New("on a network share")
	if err := r.Trash(file); !errors.Is(err, shell.Err) {
		t.Errorf("Trash's error = %v, want the shell's", err)
	}
}

func TestTerminalCommand(t *testing.T) {
	found := func(names ...string) func(string) (string, error) {
		return func(name string) (string, error) {
			if slices.Contains(names, name) {
				return "/usr/bin/" + name, nil
			}
			return "", exec.ErrNotFound
		}
	}
	for _, tc := range []struct {
		name      string
		goos, app string
		dir       string
		lookPath  func(string) (string, error)
		wantArgs  []string // the program first
		wantDir   string
		wantError bool
	}{
		{name: "macOS", goos: "darwin", dir: "/Users/ada/My Projects/报告", lookPath: found("open"),
			wantArgs: []string{"/usr/bin/open", "-a", "Terminal", "/Users/ada/My Projects/报告"}},
		{name: "macOS iTerm", goos: "darwin", app: "iTerm", dir: "/tmp/a;b", lookPath: found(),
			wantArgs: []string{"/usr/bin/open", "-a", "iTerm", "/tmp/a;b"}},
		{name: "Windows Terminal", goos: "windows", dir: `C:\Users\ada\a;b c\项目`, lookPath: found("wt.exe"),
			wantArgs: []string{"/usr/bin/wt.exe", "-d", `C:\Users\ada\a\;b c\项目`}},
		{name: "cmd.exe", goos: "windows", dir: `D:\Work & Play`, lookPath: found(),
			wantArgs: []string{"cmd.exe"}, wantDir: `D:\Work & Play`},
		{name: "Linux", goos: "linux", dir: "/home/ada", lookPath: found("konsole", "xterm"),
			wantArgs: []string{"/usr/bin/konsole"}, wantDir: "/home/ada"},
		{name: "no terminal", goos: "linux", dir: "/home/ada", lookPath: found(), wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd, err := TerminalCommand(tc.goos, tc.app, tc.dir, tc.lookPath)
			if tc.wantError {
				if !errors.Is(err, ErrNoTerminal) {
					t.Errorf("err = %v, want ErrNoTerminal", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := append([]string{cmd.Path}, cmd.Args[1:]...)
			// The programs found in PATH are where the system running has
			// them: their names are what is the same everywhere.
			samePath := cmd.Path == tc.wantArgs[0] || !strings.HasPrefix(tc.wantArgs[0], "/usr/bin/open") && filepath.Base(cmd.Path) == filepath.Base(tc.wantArgs[0])
			if !samePath || !slices.Equal(got[1:], tc.wantArgs[1:]) {
				t.Errorf("command %q, want %q", got, tc.wantArgs)
			}
			if cmd.Dir != tc.wantDir {
				t.Errorf("dir %q, want %q", cmd.Dir, tc.wantDir)
			}
		})
	}
}

func TestOpenWebAndCommands(t *testing.T) {
	shell := &system.Fake{}
	var started []*exec.Cmd
	r := Runner{Shell: shell,
		Commands: func() []commands.Command {
			return []commands.Command{
				{Keyword: "ql", Kind: commands.Open, Target: "/Users/ada/Projects"},
				{Keyword: "rg", Kind: commands.Run, Target: "/usr/bin/rg", Args: []string{"-e", "{query}"}},
			}
		},
		Start: func(cmd *exec.Cmd) error { started = append(started, cmd); return nil },
	}
	if err := r.Open(search.Result{Kind: search.KindWeb, URL: "https://www.baidu.com/s?wd=%E5%A4%A9%E6%B0%94"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Open(search.Result{Kind: search.KindCommand, Keyword: "QL"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Open(search.Result{Kind: search.KindCommand, Keyword: "rg", Query: "two words; rm -rf"}); err != nil {
		t.Fatal(err)
	}
	if got, want := shell.Calls(), []string{"open url https://www.baidu.com/s?wd=%E5%A4%A9%E6%B0%94", "open /Users/ada/Projects"}; !slices.Equal(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}
	if len(started) != 1 || !slices.Equal(started[0].Args, []string{"/usr/bin/rg", "-e", "two words; rm -rf"}) {
		t.Errorf("started %v", started)
	}
	if err := r.Open(search.Result{Kind: search.KindCommand, Keyword: "gone"}); err == nil {
		t.Error("a command of no keyword ran")
	}
	if err := r.Open(search.Result{Kind: search.KindWeb}); err == nil {
		t.Error("a web search without an address opened")
	}
}

func TestParent(t *testing.T) {
	for _, tc := range []struct{ goos, path, want string }{
		{"darwin", "/Users/ada/src/main.go", "/Users/ada/src"},
		{"linux", "/home/ada/a b/x.txt", "/home/ada/a b"},
		{"darwin", "/x", "/"},
	} {
		if got := parent(tc.goos, tc.path); got != tc.want {
			t.Errorf("parent(%s, %q) = %q, want %q", tc.goos, tc.path, got, tc.want)
		}
	}
}

func TestRedact(t *testing.T) {
	err := errors.New(`trash /Users/ada/私密/plan.txt: plan.txt is on a network share`)
	if got := Redact(err, "/Users/ada/私密/plan.txt"); got != "trash <path>: <name> is on a network share" {
		t.Errorf("Redact = %q", got)
	}
	if Redact(nil, "/x") != "" || Redact(errors.New("boom"), "") != "boom" {
		t.Error("Redact without an error or a path")
	}
}

func TestOpenTerminal(t *testing.T) {
	var started []*exec.Cmd
	r := Runner{GOOS: "darwin", Shell: &system.Fake{}, LookPath: func(string) (string, error) { return "", exec.ErrNotFound },
		Start: func(cmd *exec.Cmd) error { started = append(started, cmd); return nil }}
	if err := r.OpenTerminal(search.Result{Kind: search.KindFile, Path: "/Users/ada/src/main.go"}); err != nil {
		t.Fatal(err)
	}
	if err := r.OpenTerminal(search.Result{Kind: search.KindFolder, Path: "/Users/ada/src"}); err != nil {
		t.Fatal(err)
	}
	if len(started) != 2 || started[0].Args[3] != "/Users/ada/src" || started[1].Args[3] != "/Users/ada/src" {
		t.Errorf("started %v", started)
	}
	r.Start = func(*exec.Cmd) error { return errors.New("no such app") }
	if err := r.OpenTerminal(search.Result{Kind: search.KindFolder, Path: "/x"}); err == nil {
		t.Error("a terminal that failed to start reported no error")
	}
	if err := r.OpenTerminal(search.Result{Kind: search.KindFolder}); !errors.Is(err, ErrNoPath) {
		t.Errorf("OpenTerminal without a path = %v", err)
	}
}
