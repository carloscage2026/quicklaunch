// Package apps searches the applications installed on the computer, which
// the app lists with mygo.Shell.InstalledApps and hands to a Provider.
package apps

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"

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
	lower  string // the name in lower case, for matching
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
		entries = append(entries, entry{app: a, lower: strings.ToLower(a.Name), detail: Where(a, p.goos, p.home)})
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

// Search returns the apps whose names match the query.
func (p *Provider) Search(ctx context.Context, q search.Query) ([]search.Result, error) {
	entries := p.apps.Load()
	if entries == nil {
		return nil, nil
	}
	query := strings.ToLower(strings.TrimSpace(q.Text))
	var results []search.Result
	for i, e := range *entries {
		if i%256 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		rank := rank(e.lower, query)
		if rank < 0 {
			continue
		}
		results = append(results, search.Result{
			ID:     "app:" + e.app.ID,
			Kind:   search.KindApp,
			Title:  e.app.Name,
			Detail: e.detail,
			Path:   e.app.Path,
			AppID:  e.app.ID,
			Rank:   rank,
		})
	}
	return results, nil
}

// rank grades how name matches q: 0 for a prefix, 1 for a word start, 2
// for a substring, 3 for its letters in order, -1 for no match.
func rank(name, q string) int {
	switch {
	case strings.HasPrefix(name, q):
		return 0
	case strings.Contains(name, " "+q) || strings.Contains(name, "-"+q):
		return 1
	case strings.Contains(name, q):
		return 2
	}
	rest := name
	for _, r := range q {
		i := strings.IndexRune(rest, r)
		if i < 0 {
			return -1
		}
		rest = rest[i+len(string(r)):]
	}
	return 3
}

// Where says shortly where an app is, as goos names places: its folder on
// macOS ("~/Applications", "System/Utilities"), its program or "App" for a
// packaged app on Windows, its desktop file elsewhere.
func Where(a App, goos, home string) string {
	switch goos {
	case "darwin":
		dir := filepath.Dir(a.Path)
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
