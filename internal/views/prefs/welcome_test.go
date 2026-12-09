package prefs

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/internal/settings"
)

// guide is a Full Disk Access guide that waits for the test to answer it.
type guide struct {
	calls int
	done  func(granted bool)
}

func (g *guide) start(done func(granted bool)) {
	g.calls++
	g.done = done
}

type welcomeFixture struct {
	w      *Welcome
	tt     *ui.Tester
	store  *settings.Store
	hotkey *fakeHotkey
	guide  *guide
	done   int
	told   []string
}

func newWelcome(t *testing.T, goos string) *welcomeFixture {
	t.Helper()
	store, err := settings.Open(filepath.Join(t.TempDir(), "settings.json"), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	f := &welcomeFixture{store: store, hotkey: &fakeHotkey{current: "Alt+Shift+Space", taken: map[string]bool{}}, guide: &guide{}}
	f.w = NewWelcome(WelcomeDeps{
		Settings:            store,
		Hotkey:              f.hotkey,
		HotkeyChanged:       func(acc string) { f.told = append(f.told, acc) },
		GuideFullDiskAccess: f.guide.start,
		Done:                func() { f.done++ },
		GOOS:                goos,
	})
	f.tt = ui.NewTester(f.w.View, 560, 560)
	t.Cleanup(f.tt.Close)
	return f
}

func TestWelcome(t *testing.T) {
	f := newWelcome(t, "darwin")
	for _, want := range []string{"Welcome to Quicklaunch", "Protected Folders", "Full Disk Access (Recommended)", "Folder by Folder", "Don't Read Them"} {
		if !f.tt.HasExactText(want) {
			t.Errorf("texts %q, want %q", f.tt.Texts(), want)
		}
	}
	if !f.tt.HasText("keeps running in the menu bar") {
		t.Errorf("texts %q, want where the app runs", f.tt.Texts())
	}

	// The hotkey is recorded here as in the settings.
	if err := f.tt.Click("Hotkey"); err != nil {
		t.Fatal(err)
	}
	f.tt.Key(ui.Ctrl|ui.Alt, ui.KeySpace)
	if got := f.store.Get().Hotkey; got != "Ctrl+Alt+Space" || !slices.Equal(f.told, []string{"Ctrl+Alt+Space"}) {
		t.Errorf("saved hotkey %q, told %q", got, f.told)
	}

	if err := f.tt.Click("Get Started"); err != nil {
		t.Fatal(err)
	}
	if f.done != 1 {
		t.Errorf("Get Started closed the window %d times", f.done)
	}
	if u := f.tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read once, outside any binding, at %v", u)
	}
}

func TestWelcomeOnWindows(t *testing.T) {
	f := newWelcome(t, "windows")
	if f.tt.HasExactText("Protected Folders") {
		t.Error("Windows keeps no folders from apps, yet the window asks about them")
	}
	if !f.tt.HasText("keeps running in the notification area") {
		t.Errorf("texts %q, want where the app runs", f.tt.Texts())
	}
}

func TestChooseAccess(t *testing.T) {
	f := newWelcome(t, "darwin")
	if !f.tt.Checked("Don't Read Them") {
		t.Error("with nothing chosen, the folders are not read")
	}
	if err := f.tt.Click("Folder by Folder"); err != nil {
		t.Fatal(err)
	}
	if got := f.store.Get().Access; got != settings.AccessFolders {
		t.Errorf("access %q, want folders", got)
	}

	// Full Disk Access is given in System Settings, which the guide opens.
	if err := f.tt.Click("Full Disk Access (Recommended)"); err != nil {
		t.Fatal(err)
	}
	if got := f.store.Get().Access; got != settings.AccessFull {
		t.Errorf("access %q, want full", got)
	}
	if err := f.tt.Click("Open System Settings…"); err != nil {
		t.Fatal(err)
	}
	if f.guide.calls != 1 || !f.tt.HasText("Waiting for Full Disk Access") {
		t.Fatalf("guides %d, texts %q", f.guide.calls, f.tt.Texts())
	}
	if err := f.tt.Click("Open System Settings…"); err == nil && f.guide.calls != 1 {
		t.Errorf("a second guide started while one waits: %d", f.guide.calls)
	}
	f.guide.done(true)
	f.tt.Frame()
	if !f.tt.HasExactText("Quicklaunch has Full Disk Access.") || f.tt.HasText("Waiting") {
		t.Errorf("after the guide: texts %q", f.tt.Texts())
	}

	// The app tells when the access goes, as when the user takes it away.
	f.w.FullDisk.Set(false)
	f.tt.Frame()
	if f.tt.HasExactText("Quicklaunch has Full Disk Access.") || !f.tt.HasExactText("Open System Settings…") {
		t.Errorf("without access again: texts %q", f.tt.Texts())
	}
}
