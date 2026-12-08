package icons

import (
	"bytes"
	"image"
	"image/png"
	"slices"
	"testing"

	"github.com/carloscage2026/quicklaunch/internal/search"
	"github.com/carloscage2026/quicklaunch/internal/system"
)

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestCacheKeepsIcons(t *testing.T) {
	shell := &system.Fake{Icon: tinyPNG(t)}
	c := New(shell, 28, func() float64 { return 2 })
	app := search.Result{Kind: search.KindApp, Path: "/Applications/Safari.app"}
	folder := search.Result{Kind: search.KindFolder, Path: "/Users/ada/Documents"}
	txt1 := search.Result{Kind: search.KindFile, Path: "/a/notes.TXT"}
	txt2 := search.Result{Kind: search.KindFile, Path: "/b/todo.txt"}
	plain := search.Result{Kind: search.KindFile, Path: "/b/Makefile"}

	for _, r := range []search.Result{app, app, folder, txt1, txt2, plain, plain} {
		if c.For(r) == nil {
			t.Errorf("no icon for %+v", r)
		}
	}
	want := []string{"file icon /Applications/Safari.app", "file icon /Users/ada/Documents", "type icon txt", "file icon /b/Makefile"}
	if got := shell.Calls(); !slices.Equal(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}

	c.Forget(app.Path)
	c.For(app)
	if got := shell.Calls(); got[len(got)-1] != "file icon /Applications/Safari.app" {
		t.Errorf("Forget did not draw the icon again: %q", got)
	}
}

func TestCacheWithoutIcons(t *testing.T) {
	shell := &system.Fake{} // every icon fails
	c := New(shell, 28, func() float64 { return 1 })
	r := search.Result{Kind: search.KindApp, Path: "/Applications/Broken.app"}
	if c.For(r) != nil {
		t.Error("an icon that failed to draw is not nil")
	}
	if c.For(r) != nil {
		t.Error("an icon that failed to draw is not nil the second time")
	}
	if n := len(shell.Calls()); n != 1 {
		t.Errorf("drew a failing icon %d times, want it kept as none", n)
	}
	if c.For(search.Result{Kind: search.KindApp}) != nil {
		t.Error("an app without a path has an icon")
	}
}
