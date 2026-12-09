// Package actions runs what the panel does with a result: open it, show it
// in its folder, open a terminal there, or move it to the trash. It reaches
// the desktop through system.Shell, and starts the terminal without a
// shell.
package actions

import (
	"errors"
	"fmt"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/carloscage2026/quicklaunch/internal/commands"
	"github.com/carloscage2026/quicklaunch/internal/search"
	"github.com/carloscage2026/quicklaunch/internal/search/apps"
	"github.com/carloscage2026/quicklaunch/internal/system"
)

// ID names an action.
type ID string

// The actions, in the order the actions menu lists them. CopyResult
// copies the value of a calculation.
const (
	Open       ID = "open"
	Reveal     ID = "reveal"
	CopyPath   ID = "copyPath"
	CopyResult ID = "copyResult"
	Terminal   ID = "terminal"
	Favorite   ID = "favorite"
	Trash      ID = "trash"
)

// For returns the actions a result has on goos, in order. A file or a
// folder has them all; an app is opened and kept as a favorite, and on
// macOS, where it is a bundle on the disk, shown and copied too. On
// Windows an app is an item of the Start menu, which has no folder to
// show. A calculation's value is copied, to paste where the user was.
func For(r search.Result, goos string) []ID {
	switch r.Kind {
	case search.KindFolder, search.KindFile:
		if r.Path == "" {
			return nil
		}
		return []ID{Open, Reveal, CopyPath, Terminal, Favorite, Trash}
	case search.KindApp:
		if goos == "darwin" && strings.HasPrefix(r.Path, "/") {
			return []ID{Open, Reveal, CopyPath, Favorite}
		}
		return []ID{Open, Favorite}
	case search.KindWeb, search.KindCommand:
		return []ID{Open}
	case search.KindCalc:
		return []ID{CopyResult}
	}
	return nil
}

// Runner runs actions.
type Runner struct {
	Shell system.Shell
	// GOOS is the system the commands are for.
	GOOS string
	// TerminalApp is the terminal opened on macOS, by name, as "Terminal"
	// or "iTerm": "Terminal" when empty.
	TerminalApp string
	// Commands returns the commands of the keywords, which a command
	// result runs by its keyword.
	Commands func() []commands.Command
	// LookPath finds a program, as exec.LookPath does, and Start starts a
	// command without waiting for it: tests replace them.
	LookPath func(file string) (string, error)
	Start    func(cmd *exec.Cmd) error
}

// ErrNoPath is returned for an action on a result without a path.
var ErrNoPath = errors.New("actions: the result has no path")

// Open runs a result's default action: it launches an app, or opens a file
// or a folder with its default app.
func (r Runner) Open(res search.Result) error {
	switch res.Kind {
	case search.KindApp:
		return r.Shell.LaunchApp(apps.App{Name: res.Title, ID: res.AppID, Path: res.Path})
	case search.KindFolder, search.KindFile:
		if res.Path == "" {
			return ErrNoPath
		}
		return r.Shell.OpenPath(res.Path)
	case search.KindWeb:
		if res.URL == "" {
			return errors.New("actions: the web search has no address")
		}
		return r.Shell.OpenExternal(res.URL)
	case search.KindCommand:
		return r.runCommand(res)
	}
	return fmt.Errorf("actions: no default action for a result of kind %d", res.Kind)
}

// runCommand does what the command of a result's keyword does: opens its
// folder or file, or runs its program with the query.
func (r Runner) runCommand(res search.Result) error {
	var cmds []commands.Command
	if r.Commands != nil {
		cmds = r.Commands()
	}
	c, ok := commands.Find(cmds, res.Keyword)
	if !ok {
		return fmt.Errorf("actions: no command %q", res.Keyword)
	}
	switch c.Kind {
	case commands.Open:
		return r.Shell.OpenPath(c.Target)
	case commands.Run:
		lookPath := r.LookPath
		if lookPath == nil {
			lookPath = exec.LookPath
		}
		cmd, err := c.Command(res.Query, lookPath)
		if err != nil {
			return err
		}
		start := r.Start
		if start == nil {
			start = startDetached
		}
		if err := start(cmd); err != nil {
			return fmt.Errorf("run %s: %w", c.Keyword, err)
		}
		return nil
	}
	return fmt.Errorf("actions: the command %q runs nothing", c.Keyword)
}

// Reveal shows a result in Finder or Explorer, selected in its folder.
func (r Runner) Reveal(res search.Result) error {
	if res.Path == "" {
		return ErrNoPath
	}
	r.Shell.ShowItemInFolder(res.Path)
	return nil
}

// OpenTerminal opens a terminal in a folder, or in the folder of a file.
func (r Runner) OpenTerminal(res search.Result) error {
	if res.Path == "" {
		return ErrNoPath
	}
	dir := res.Path
	if res.Kind != search.KindFolder {
		dir = parent(r.GOOS, res.Path)
	}
	lookPath := r.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	cmd, err := TerminalCommand(r.GOOS, r.TerminalApp, dir, lookPath)
	if err != nil {
		return err
	}
	start := r.Start
	if start == nil {
		start = startDetached
	}
	if err := start(cmd); err != nil {
		return fmt.Errorf("open a terminal: %w", err)
	}
	return nil
}

// Trash moves a file or a folder to the trash, and fails rather than
// delete it for good.
func (r Runner) Trash(res search.Result) error {
	if res.Kind == search.KindApp {
		return errors.New("actions: apps are not moved to the trash from here")
	}
	if res.Path == "" {
		return ErrNoPath
	}
	return r.Shell.TrashItem(res.Path)
}

// ErrNoTerminal is returned where no terminal could be found.
var ErrNoTerminal = errors.New("actions: no terminal found")

// TerminalCommand returns the command that opens a terminal in dir on
// goos, its arguments given as they are, through no shell:
//
//   - macOS: open -a <app> <dir>, the app "Terminal" unless another is set;
//   - Windows: Windows Terminal (wt.exe -d <dir>) where it is installed,
//     else a console of cmd.exe started in dir;
//   - elsewhere: the first terminal found of x-terminal-emulator,
//     gnome-terminal, konsole and xterm, started in dir.
func TerminalCommand(goos, app, dir string, lookPath func(string) (string, error)) (*exec.Cmd, error) {
	switch goos {
	case "darwin":
		if app == "" {
			app = "Terminal"
		}
		// By its path: macOS always has it there, and no program of the
		// same name earlier in PATH runs in its place.
		return exec.Command("/usr/bin/open", "-a", app, dir), nil
	case "windows":
		if wt, err := lookPath("wt.exe"); err == nil {
			// Windows Terminal splits its command line into commands at
			// semicolons: one in a path is written \;.
			return exec.Command(wt, "-d", strings.ReplaceAll(dir, ";", `\;`)), nil
		}
		cmd := exec.Command("cmd.exe")
		cmd.Dir = dir
		newConsole(cmd)
		return cmd, nil
	}
	for _, name := range []string{"x-terminal-emulator", "gnome-terminal", "konsole", "xterm"} {
		if path, err := lookPath(name); err == nil {
			cmd := exec.Command(path)
			cmd.Dir = dir
			return cmd, nil
		}
	}
	return nil, ErrNoTerminal
}

// Redact returns err's text without path and its name, for the log, which
// keeps no search results.
func Redact(err error, path string) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	if path == "" {
		return s
	}
	s = strings.ReplaceAll(s, path, "<path>")
	if name := filepath.Base(path); len(name) > 2 {
		s = strings.ReplaceAll(s, name, "<name>")
	}
	return s
}

// parent returns the folder of a path of goos: Windows' path, by the
// rules of the system running (paths of Windows are only acted on there),
// and macOS's and Linux's with slashes on any system, as tests build them
// on Windows too.
func parent(goos, p string) string {
	if goos == "windows" {
		return filepath.Dir(p)
	}
	return path.Dir(p)
}

// startDetached starts cmd and reaps it once it exits, on a goroutine of
// its own: the terminal lives on its own, as the user uses it.
func startDetached(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() //nolint:errcheck // the terminal's exit status says nothing to the app
	return nil
}
