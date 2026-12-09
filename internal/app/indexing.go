package app

import (
	"os"
	"slices"

	"github.com/carloscage2026/quicklaunch/internal/index"
	"github.com/carloscage2026/quicklaunch/internal/permissions"
	"github.com/carloscage2026/quicklaunch/internal/settings"
	"github.com/carloscage2026/quicklaunch/internal/views/prefs"
)

// indexOptions returns what the index covers on goos: the default roots
// found there, without those the user removed and with those they added,
// and the system's folders left out with those the user excluded. On
// macOS, the folders the system asks the user about before the app reads
// them, Desktop, Documents, Downloads and external drives, are closed
// unless the app has Full Disk Access (fullDisk) or the user chose to be
// asked about each and the app, at version, does not hold them
// (foldersHeld): the index keeps their names but never looks in, which
// would show the user a prompt from the background.
func indexOptions(goos, home string, defaults []string, user settings.Settings, fullDisk bool, version string) index.Options {
	var roots []string
	for _, r := range defaults {
		if !slices.Contains(user.Index.RemovedRoots, r) {
			roots = append(roots, r)
		}
	}
	for _, r := range user.Index.Roots {
		if !slices.Contains(roots, r) {
			roots = append(roots, r)
		}
	}
	opts := index.Options{
		Roots:        roots,
		Exclude:      append(index.DefaultExcludes(goos, home, os.Getenv), user.Index.Exclude...),
		ExcludeNames: index.DefaultExcludeNames,
		Hidden:       user.Index.Hidden,
		// Only Windows has drives to read from their file tables.
		NTFS: user.Index.NTFS && goos == "windows",
	}
	asked := user.Access == settings.AccessFolders && !foldersHeld(goos, user, version)
	if goos == "darwin" && !fullDisk && !asked {
		opts.Closed = permissions.Protected(goos, home)
		for _, r := range roots {
			if r != home && len(r) > len("/Volumes/") && r[:len("/Volumes/")] == "/Volumes/" {
				opts.Closed = append(opts.Closed, r) // a drive: the system asks about it too
			}
		}
	}
	return opts
}

// foldersHeld reports whether the app, at version, waits for the user to
// allow it before it reads the folders macOS protects again: on macOS,
// after an update, for a user who chose to be asked about each folder.
// macOS may ask about them again, as when the update changed the app's
// signature, and a prompt that came from the background as the app starts
// would surprise the user. The version noted as the user allows them
// (settings.Settings.LastRunVersion) lets them be read again.
func foldersHeld(goos string, user settings.Settings, version string) bool {
	return goos == "darwin" && user.Access == settings.AccessFolders && user.LastRunVersion != version
}

// ntfsState turns what the index says of how it reads the drives into what the
// settings window says of it.
func ntfsState(st index.NTFSState) prefs.NTFSState {
	switch st {
	case index.NTFSOn:
		return prefs.NTFSOn
	case index.NTFSDeclined:
		return prefs.NTFSDeclined
	case index.NTFSStandardUser:
		return prefs.NTFSStandardUser
	case index.NTFSNoJournal:
		return prefs.NTFSNoJournal
	case index.NTFSLost:
		return prefs.NTFSLost
	}
	return prefs.NTFSNone
}
