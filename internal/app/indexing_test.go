package app

import (
	"slices"
	"testing"

	"github.com/carloscage2026/quicklaunch/internal/index"
	"github.com/carloscage2026/quicklaunch/internal/settings"
	"github.com/carloscage2026/quicklaunch/internal/views/prefs"
)

func TestIndexOptions(t *testing.T) {
	roots := []string{"/Users/ada", "/Volumes/External"}
	protected := []string{"/Users/ada/Desktop", "/Users/ada/Documents", "/Users/ada/Downloads", "/Volumes/External"}
	for _, tc := range []struct {
		access   settings.Access
		lastRun  string // the version that ran last; this one is 0.2.0
		fullDisk bool
		closed   []string
	}{
		{settings.AccessFull, "0.2.0", true, nil},
		{"", "0.2.0", true, nil}, // Full Disk Access given outside the app reads them all too
		{settings.AccessFolders, "0.2.0", false, nil},
		{settings.AccessFolders, "0.1.0", false, protected}, // updated: held until the user allows them
		{settings.AccessFolders, "0.1.0", true, nil},
		{settings.AccessFull, "0.2.0", false, protected}, // given once, taken away since
		{settings.AccessNone, "0.2.0", false, protected},
		{"", "0.2.0", false, protected},
	} {
		user := settings.Settings{Access: tc.access, LastRunVersion: tc.lastRun, Index: settings.Index{Roots: []string{"/Users/ada/Work"}}}
		got := indexOptions("darwin", "/Users/ada", roots, user, tc.fullDisk, "0.2.0")
		if !slices.Equal(got.Closed, tc.closed) {
			t.Errorf("access %q after %s, full disk %v: closed %q, want %q", tc.access, tc.lastRun, tc.fullDisk, got.Closed, tc.closed)
		}
		if !slices.Contains(got.Exclude, "/Users/ada/Library") || !slices.Equal(got.Roots, append(roots, "/Users/ada/Work")) {
			t.Errorf("access %q after %s, full disk %v: %+v", tc.access, tc.lastRun, tc.fullDisk, got)
		}
	}
	win := indexOptions("windows", `C:\Users\ada`, []string{`C:\`, `D:\`}, settings.Settings{}, false, "0.2.0")
	if len(win.Closed) != 0 || len(win.ExcludeNames) == 0 {
		t.Errorf("Windows keeps nothing from the app: %+v", win)
	}
}

func TestIndexOptionsFollowSettings(t *testing.T) {
	user := settings.Index{
		Roots:        []string{"/Users/ada/Work", "/Users/ada"},
		RemovedRoots: []string{"/Volumes/External"},
		Exclude:      []string{"/Users/ada/Downloads/old"},
		Hidden:       true,
	}
	got := indexOptions("darwin", "/Users/ada", []string{"/Users/ada", "/Volumes/External"}, settings.Settings{Index: user}, true, "")
	if want := []string{"/Users/ada", "/Users/ada/Work"}; !slices.Equal(got.Roots, want) {
		t.Errorf("roots %q, want %q", got.Roots, want)
	}
	if !slices.Contains(got.Exclude, "/Users/ada/Downloads/old") || !slices.Contains(got.Exclude, "/Users/ada/Library") || !got.Hidden {
		t.Errorf("options %+v", got)
	}
}

// TestIndexOptionsNTFS checks that the setting that lets the app ask for
// administrator rights reaches the index on Windows, and only there.
func TestIndexOptionsNTFS(t *testing.T) {
	for _, tc := range []struct {
		goos string
		on   bool
		want bool
	}{
		{"windows", true, true},
		{"windows", false, false},
		{"darwin", true, false}, // a settings file taken from a Windows machine, or edited
		{"linux", true, false},
	} {
		user := settings.Settings{Index: settings.Index{NTFS: tc.on}}
		got := indexOptions(tc.goos, "/home/ada", []string{"/home/ada"}, user, true, "0.2.0")
		if got.NTFS != tc.want {
			t.Errorf("%s with the setting %v: NTFS = %v, want %v", tc.goos, tc.on, got.NTFS, tc.want)
		}
	}
}

func TestNTFSState(t *testing.T) {
	for _, tc := range []struct {
		in   index.NTFSState
		want prefs.NTFSState
	}{
		{index.NTFSOff, prefs.NTFSNone},
		{index.NTFSOn, prefs.NTFSOn},
		{index.NTFSDeclined, prefs.NTFSDeclined},
		{index.NTFSStandardUser, prefs.NTFSStandardUser},
		{index.NTFSNoJournal, prefs.NTFSNoJournal},
		{index.NTFSLost, prefs.NTFSLost},
	} {
		if got := ntfsState(tc.in); got != tc.want {
			t.Errorf("ntfsState(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestFoldersHeld(t *testing.T) {
	folders := settings.Settings{Access: settings.AccessFolders, LastRunVersion: "0.1.0"}
	for _, tc := range []struct {
		goos    string
		user    settings.Settings
		version string
		want    bool
	}{
		{"darwin", folders, "0.2.0", true},
		{"darwin", folders, "0.1.0", false},
		{"darwin", settings.Settings{Access: settings.AccessFull, LastRunVersion: "0.1.0"}, "0.2.0", false},
		{"darwin", settings.Settings{Access: settings.AccessNone, LastRunVersion: "0.1.0"}, "0.2.0", false},
		{"windows", folders, "0.2.0", false},
	} {
		if got := foldersHeld(tc.goos, tc.user, tc.version); got != tc.want {
			t.Errorf("foldersHeld(%s, %q after %q, %q) = %v, want %v", tc.goos, tc.user.Access, tc.user.LastRunVersion, tc.version, got, tc.want)
		}
	}
}

func TestSnapshotPath(t *testing.T) {
	if got := snapshotPath(""); got != "" {
		t.Errorf("snapshotPath without a cache = %q", got)
	}
	if got := snapshotPath("/cache"); got != "/cache/index-v1.bin" && got != `\cache\index-v1.bin` {
		t.Errorf("snapshotPath = %q", got)
	}
}
