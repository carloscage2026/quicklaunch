// Package apps searches the applications installed on the computer, which
// the app lists with mygo.Shell.InstalledApps and hands to a Provider.
package apps

import (
	"context"
	"path"
	"strings"
	"sync/atomic"

	"github.com/carloscage2026/quicklaunch/internal/match"
	"github.com/carloscage2026/quicklaunch/internal/search"
)

// App is an installed application, as the system lists it.
type App struct {
	// Name is the name the system shows, in the user's language.
	Name string
	// ID is its bundle identifier on macOS, its AppUserModelID on Windows
	// and its desktop file ID on Linux.
	ID string
	// Path is its bundle on macOS, shell:AppsFolder\<ID> on Windows and
	// its desktop entry on Linux.
	Path string
}

// Provider searches the apps it was last given. It is safe for concurrent
// use: Set may run while searches do.
type Provider struct {
	goos, home string
	apps       atomic.Pointer[[]entry]
}

type entry struct {
	app    App
	name   match.Name
	detail string
}

// New returns a provider without apps, which describes where apps are as
// goos does, home being the user's home directory.
func New(goos, home string) *Provider {
	return &Provider{goos: goos, home: home}
}

// Set replaces the apps the provider searches.
func (p *Provider) Set(apps []App) {
	entries := make([]entry, 0, len(apps))
	for _, a := range apps {
		entries = append(entries, entry{app: a, name: match.NewName(a.Name), detail: Where(a, p.goos, p.home)})
	}
	p.apps.Store(&entries)
}

// Len returns how many apps the provider has, 0 before Set.
func (p *Provider) Len() int {
	if e := p.apps.Load(); e != nil {
		return len(*e)
	}
	return 0
}

// Search returns the apps whose names match the query, graded by
// match.Query.Grade.
func (p *Provider) Search(ctx context.Context, q search.Query) ([]search.Result, error) {
	entries := p.apps.Load()
	if entries == nil {
		return nil, nil
	}
	mq := match.NewQuery(q.Text)
	if mq.Empty() {
		return nil, nil
	}
	var results []search.Result
	for i := range *entries {
		if i%256 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		e := &(*entries)[i]
		level := mq.Grade(&e.name)
		if level == match.None {
			continue
		}
		results = append(results, search.Result{
			ID:     "app:" + e.app.ID,
			Kind:   search.KindApp,
			Title:  e.app.Name,
			Detail: e.detail,
			Path:   e.app.Path,
			AppID:  e.app.ID,
			Rank:   level.Rank(),
		})
	}
	return results, nil
}

// Where says shortly where an app is, as goos names places: its folder on
// macOS ("~/Applications", "System/Utilities"), its program or "App" for a
// packaged app on Windows, its desktop file elsewhere.
func Where(a App, goos, home string) string {
	switch goos {
	case "darwin":
		dir := path.Dir(a.Path) // macOS's paths have slashes, whatever system reads them
		if home != "" && (dir == home || strings.HasPrefix(dir, home+"/")) {
			return "~" + dir[len(home):]
		}
		for _, system := range []string{"/System/Library/CoreServices/Applications", "/System/Library/CoreServices", "/System/Applications"} {
			if rest, ok := strings.CutPrefix(dir, system); ok && (rest == "" || rest[0] == '/') {
				return "System" + rest
			}
		}
		return strings.TrimPrefix(dir, "/")
	case "windows":
		// A desktop app's ID is its program's path under a known folder; a
		// packaged app's is its AppUserModelID.
		if i := strings.LastIndex(a.ID, `\`); i >= 0 {
			return a.ID[i+1:]
		}
		return "App"
	}
	return strings.TrimSuffix(a.ID, ".desktop")
}
