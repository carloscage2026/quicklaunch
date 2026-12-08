// Package actions runs what the panel does with a result: open it, show it
// in its folder, copy its path, open a terminal there, or move it to the
// trash. It reaches the desktop through system.Shell.
package actions

import (
	"errors"
	"fmt"

	"github.com/carloscage2026/quicklaunch/internal/search"
	"github.com/carloscage2026/quicklaunch/internal/search/apps"
	"github.com/carloscage2026/quicklaunch/internal/system"
)

// Runner runs actions through a shell.
type Runner struct {
	Shell system.Shell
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
	}
	return fmt.Errorf("actions: no default action for a result of kind %d", res.Kind)
}
