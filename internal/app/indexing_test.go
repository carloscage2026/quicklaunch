package app

import (
	"slices"
	"testing"
)

func TestIndexOptions(t *testing.T) {
	roots := []string{"/Users/ada", "/Volumes/External"}
	open := indexOptions("darwin", "/Users/ada", roots, true)
	if len(open.Closed) != 0 || !slices.Equal(open.Roots, roots) || !slices.Contains(open.Exclude, "/Users/ada/Library") {
		t.Errorf("with Full Disk Access: %+v", open)
	}
	closed := indexOptions("darwin", "/Users/ada", roots, false)
	want := []string{"/Users/ada/Desktop", "/Users/ada/Documents", "/Users/ada/Downloads", "/Volumes/External"}
	if !slices.Equal(closed.Closed, want) {
		t.Errorf("without Full Disk Access, closed %q, want %q", closed.Closed, want)
	}
	win := indexOptions("windows", `C:\Users\ada`, []string{`C:\`, `D:\`}, false)
	if len(win.Closed) != 0 || len(win.ExcludeNames) == 0 {
		t.Errorf("Windows keeps nothing from the app: %+v", win)
	}
}
