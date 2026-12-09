package app

import (
	"os"

	"github.com/carloscage2026/quicklaunch/internal/index"
	"github.com/carloscage2026/quicklaunch/internal/permissions"
)

// indexOptions returns what the index covers on goos: roots, the default
// roots there, with the system's folders left out. Without Full Disk
// Access (fullDisk) on macOS, the folders the system asks the user about
// before the app reads them, Desktop, Documents, Downloads and external
// drives, are closed: the index keeps their names but never looks in,
// which would show the user a prompt from the background.
func indexOptions(goos, home string, roots []string, fullDisk bool) index.Options {
	opts := index.Options{
		Roots:        roots,
		Exclude:      index.DefaultExcludes(goos, home, os.Getenv),
		ExcludeNames: index.DefaultExcludeNames,
	}
	if goos == "darwin" && !fullDisk {
		opts.Closed = permissions.Protected(goos, home)
		for _, r := range roots {
			if r != home {
				opts.Closed = append(opts.Closed, r) // a volume of /Volumes
			}
		}
	}
	return opts
}
