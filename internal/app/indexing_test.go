package app

import (
	"slices"
	"testing"

	"github.com/carloscage2026/quicklaunch/internal/settings"
)

func TestIndexOptions(t *testing.T) {
	roots := []string{"/Users/ada", "/Volumes/External"}
	open := indexOptions("darwin", "/Users/ada", roots, settings.Index{}, true)
	if len(open.Closed) != 0 || !slices.Equal(open.Roots, roots) || !slices.Contains(open.Exclude, "/Users/ada/Library") {
		t.Errorf("with Full Disk Access: %+v", open)
	}
	closed := indexOptions("darwin", "/Users/ada", roots, settings.Index{Roots: []string{"/Users/ada/Work", "/opt/data"}}, false)
	want := []string{"/Users/ada/Desktop", "/Users/ada/Documents", "/Users/ada/Downloads", "/Volumes/External"}
	if !slices.Equal(closed.Closed, want) {
		t.Errorf("without Full Disk Access, closed %q, want %q", closed.Closed, want)
	}
	win := indexOptions("windows", `C:\Users\ada`, []string{`C:\`, `D:\`}, settings.Index{}, false)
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
	got := indexOptions("darwin", "/Users/ada", []string{"/Users/ada", "/Volumes/External"}, user, true)
	if want := []string{"/Users/ada", "/Users/ada/Work"}; !slices.Equal(got.Roots, want) {
		t.Errorf("roots %q, want %q", got.Roots, want)
	}
	if !slices.Contains(got.Exclude, "/Users/ada/Downloads/old") || !slices.Contains(got.Exclude, "/Users/ada/Library") || !got.Hidden {
		t.Errorf("options %+v", got)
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
