package app

import (
	"os"
	"slices"

	"github.com/carloscage2026/quicklaunch/internal/index"
	"github.com/carloscage2026/quicklaunch/internal/permissions"
	"github.com/carloscage2026/quicklaunch/internal/settings"
)

// indexOptions returns what the index covers on goos: the default roots
// found there, without those the user removed and with those they added,
// and the system's folders left out with those the user excluded. Without
// Full Disk Access (fullDisk) on macOS, the folders the system asks the
// user about before the app reads them, Desktop, Documents, Downloads and
// external drives, are closed: the index keeps their names but never
// looks in, which would show the user a prompt from the background.
func indexOptions(goos, home string, defaults []string, user settings.Index, fullDisk bool) index.Options {
	var roots []string
	for _, r := range defaults {
		if !slices.Contains(user.RemovedRoots, r) {
			roots = append(roots, r)
		}
	}
	for _, r := range user.Roots {
		if !slices.Contains(roots, r) {
			roots = append(roots, r)
		}
	}
	opts := index.Options{
		Roots:        roots,
		Exclude:      append(index.DefaultExcludes(goos, home, os.Getenv), user.Exclude...),
		ExcludeNames: index.DefaultExcludeNames,
		Hidden:       user.Hidden,
	}
	if goos == "darwin" && !fullDisk {
		opts.Closed = permissions.Protected(goos, home)
		for _, r := range roots {
			if r != home && len(r) > len("/Volumes/") && r[:len("/Volumes/")] == "/Volumes/" {
				opts.Closed = append(opts.Closed, r) // a drive: the system asks about it too
			}
		}
	}
	return opts
}
