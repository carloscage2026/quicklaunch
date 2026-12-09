package prefs

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/internal/search"
	"github.com/carloscage2026/quicklaunch/internal/settings"
)

// fakeHistory keeps favorites and a count.
type fakeHistory struct {
	favorites []search.Result
	count     int
}

func (h *fakeHistory) Favorites() []search.Result { return slices.Clone(h.favorites) }
func (h *fakeHistory) RemoveFavorite(id string) {
	h.favorites = slices.DeleteFunc(h.favorites, func(r search.Result) bool { return r.ID == id })
}
func (h *fakeHistory) Count() int { return h.count }
func (h *fakeHistory) Clear()     { h.count = 0 }

// fakeHotkey registers shortcuts unless another app holds them.
type fakeHotkey struct {
	current string
	paused  bool
	taken   map[string]bool
	calls   []string
}

func (f *fakeHotkey) Current() string { return f.current }
func (f *fakeHotkey) Pause()          { f.paused = true; f.calls = append(f.calls, "pause") }
func (f *fakeHotkey) Resume() error {
	f.paused = false
	f.calls = append(f.calls, "resume")
	return nil
}
func (f *fakeHotkey) Set(acc string) error {
	f.calls = append(f.calls, "set "+acc)
	if f.taken[acc] {
		return errors.New("taken")
	}
	f.current = acc
	return nil
}

type fixture struct {
	t       *testing.T
	p       *Prefs
	tt      *ui.Tester
	store   *settings.Store
	hotkey  *fakeHotkey
	login   bool
	locale  string
	picked  string // what the folder dialog answers
	rebuilt int
	told    []string
	history *fakeHistory
}

func newFixture(t *testing.T, goos string) *fixture {
	t.Helper()
	store, err := settings.Open(filepath.Join(t.TempDir(), "settings.json"), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, store: store, hotkey: &fakeHotkey{current: "Alt+Shift+Space", taken: map[string]bool{}},
		history: &fakeHistory{count: 3, favorites: []search.Result{{ID: "app:safari", Title: "Safari", Detail: "Applications"}}}}
	f.p = New(Deps{
		Settings:       store,
		Hotkey:         f.hotkey,
		HotkeyChanged:  func(acc string) { f.told = append(f.told, acc) },
		OpenAtLogin:    func() bool { return f.login },
		SetOpenAtLogin: func(on bool) error { f.login = on; return nil },
		Locale:         func() string { return f.locale },
		SetLocale:      func(tag string) { f.locale = tag },
		Languages:      []string{"en", "zh-Hans"},
		PickFolder:     func(done func(string)) { done(f.picked) },
		Rebuild:        func() { f.rebuilt++ },
		History:        f.history,
		GOOS:           goos,
	})
	f.p.DefaultRoots.Set([]string{"/Users/ada", "/Volumes/External"})
	f.tt = ui.NewTester(f.p.View, 700, 600)
	t.Cleanup(f.tt.Close)
	return f
}

func TestRecordHotkey(t *testing.T) {
	f := newFixture(t, "darwin")
	if err := f.tt.Click("Hotkey"); err != nil {
		t.Fatal(err)
	}
	if !f.hotkey.paused {
		t.Fatal("the global hotkey runs while the user records one")
	}
	f.tt.Key(ui.Ctrl|ui.Alt, ui.KeySpace)
	if f.hotkey.paused || f.hotkey.current != "Ctrl+Alt+Space" {
		t.Errorf("after recording: paused %v, current %q, calls %q", f.hotkey.paused, f.hotkey.current, f.hotkey.calls)
	}
	if got := f.store.Get().Hotkey; got != "Ctrl+Alt+Space" {
		t.Errorf("saved hotkey %q", got)
	}
	if !slices.Equal(f.told, []string{"Ctrl+Alt+Space"}) {
		t.Errorf("told %q", f.told)
	}
	if u := f.tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read once, outside any binding, at %v", u)
	}
}

func TestRecordTakenHotkey(t *testing.T) {
	f := newFixture(t, "windows")
	f.hotkey.taken["Ctrl+Alt+Space"] = true
	if err := f.tt.Click("Hotkey"); err != nil {
		t.Fatal(err)
	}
	f.tt.Key(ui.Ctrl|ui.Alt, ui.KeySpace)
	if f.hotkey.current != "Alt+Shift+Space" || f.store.Get().Hotkey != "" || len(f.told) != 0 {
		t.Errorf("a taken hotkey: current %q, saved %q, told %q", f.hotkey.current, f.store.Get().Hotkey, f.told)
	}
	if !f.tt.HasText("is used by another app") {
		t.Errorf("texts %q, want why", f.tt.Texts())
	}
	if f.p.hotkey.Peek().Accelerator() != "Alt+Shift+Space" {
		t.Errorf("the field shows %q, want the hotkey kept", f.p.hotkey.Peek().Accelerator())
	}
}

func TestOpenAtLoginAndLanguage(t *testing.T) {
	f := newFixture(t, "darwin")
	if err := f.tt.Click("Open at login"); err != nil {
		t.Fatal(err)
	}
	if !f.login {
		t.Error("the switch did not turn open at login on")
	}
	if err := f.tt.Click("简体中文"); err != nil {
		t.Fatal(err)
	}
	if f.locale != "zh-Hans" {
		t.Errorf("locale %q after choosing Chinese", f.locale)
	}
	if err := f.tt.Click("Same as the system"); err != nil {
		t.Fatal(err)
	}
	if f.locale != "" {
		t.Errorf("locale %q after choosing the system's", f.locale)
	}
}

func TestTerminalSavedAfterTyping(t *testing.T) {
	f := newFixture(t, "darwin")
	// The heading and the field share the name: the field is the one a
	// click focuses.
	if err := f.tt.Click("Terminal app"); err != nil {
		t.Fatal(err)
	}
	f.tt.Type("iTerm")
	if f.store.Get().TerminalApp != "" {
		t.Error("saved at the first key")
	}
	f.tt.Advance(time.Second)
	if got := f.store.Get().TerminalApp; got != "iTerm" {
		t.Errorf("saved terminal %q", got)
	}
	g := newFixture(t, "windows")
	if g.tt.HasText("Terminal app") {
		t.Error("Windows shows the macOS terminal setting")
	}
}

func TestLocations(t *testing.T) {
	f := newFixture(t, "darwin")
	if err := f.tt.Click("Search"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/Users/ada", "/Volumes/External", "Default"} {
		if !f.tt.HasText(want) {
			t.Errorf("texts %q, want %q", f.tt.Texts(), want)
		}
	}
	f.picked = "/Users/ada/Work"
	if err := f.tt.Click("Add Folder…"); err != nil {
		t.Fatal(err)
	}
	if got := f.store.Get().Index.Roots; !slices.Equal(got, []string{"/Users/ada/Work"}) {
		t.Errorf("roots %q", got)
	}
	f.tt.Frame()
	if !f.tt.HasExactText("/Users/ada/Work") {
		t.Errorf("texts %q, want the added folder", f.tt.Texts())
	}
	if err := f.tt.Click("Remove /Volumes/External"); err != nil {
		t.Fatal(err)
	}
	if err := f.tt.Click("Remove /Users/ada/Work"); err != nil {
		t.Fatal(err)
	}
	got := f.store.Get().Index
	if len(got.Roots) != 0 || !slices.Equal(got.RemovedRoots, []string{"/Volumes/External"}) {
		t.Errorf("after removing: %+v", got)
	}
	f.tt.Frame()
	if f.tt.HasText("/Volumes/External") {
		t.Errorf("a removed location still shows: %q", f.tt.Texts())
	}

	f.picked = ""
	if err := f.tt.Click("Add Folder…"); err != nil {
		t.Fatal(err)
	}
	if got := f.store.Get().Index.Roots; len(got) != 0 {
		t.Errorf("a canceled dialog added %q", got)
	}
}

func TestExcludedHiddenAndRebuild(t *testing.T) {
	f := newFixture(t, "darwin")
	if err := f.tt.Click("Search"); err != nil {
		t.Fatal(err)
	}
	f.picked = "/Users/ada/Downloads/old"
	if err := f.tt.Click("Exclude Folder…"); err != nil {
		t.Fatal(err)
	}
	if got := f.store.Get().Index.Exclude; !slices.Equal(got, []string{"/Users/ada/Downloads/old"}) {
		t.Errorf("excluded %q", got)
	}
	if err := f.tt.Click("Index hidden files and folders"); err != nil {
		t.Fatal(err)
	}
	if !f.store.Get().Index.Hidden {
		t.Error("the hidden switch saved nothing")
	}
	f.p.Entries.Set(380415)
	f.tt.Frame()
	if !f.tt.HasExactText("380,415 files and folders indexed") {
		t.Errorf("texts %q, want the index's size", f.tt.Texts())
	}
	if err := f.tt.Click("Rebuild Index"); err != nil {
		t.Fatal(err)
	}
	if f.rebuilt != 1 {
		t.Errorf("rebuilt %d times", f.rebuilt)
	}
	f.p.Indexing.Set(1200)
	f.tt.Frame()
	if !f.tt.HasText("Indexing files…") {
		t.Errorf("texts %q while indexing", f.tt.Texts())
	}
	if err := f.tt.Click("Rebuild Index"); err != nil {
		t.Fatal(err)
	}
	if f.rebuilt != 1 {
		t.Error("Rebuild Index ran during a scan")
	}
}

func TestHistoryPage(t *testing.T) {
	f := newFixture(t, "darwin")
	if err := f.tt.Click("Favorites & History"); err != nil {
		t.Fatal(err)
	}
	if !f.tt.HasExactText("Safari") || !f.tt.HasText("3 results opened lately") {
		t.Errorf("texts %q", f.tt.Texts())
	}
	if err := f.tt.Click("Remove Safari"); err != nil {
		t.Fatal(err)
	}
	if len(f.history.favorites) != 0 || !f.tt.HasText("No favorites yet") {
		t.Errorf("after removing: favorites %v, texts %q", f.history.favorites, f.tt.Texts())
	}
	if err := f.tt.Click("Clear History"); err != nil {
		t.Fatal(err)
	}
	if f.history.count != 0 || !f.tt.HasText("Nothing opened lately") || !f.tt.HasExactText("History cleared") {
		t.Errorf("after clearing: count %d, texts %q", f.history.count, f.tt.Texts())
	}
}

func TestEveryControlHasAName(t *testing.T) {
	f := newFixture(t, "darwin")
	for _, page := range []string{"General", "Search", "Favorites & History"} {
		if err := f.tt.Click(page); err != nil {
			t.Fatal(err)
		}
		for _, a := range f.tt.AccessAll() {
			switch a.Role {
			case ui.RoleButton, ui.RoleSwitch, ui.RoleRadio, ui.RoleTextField:
				if a.Name == "" {
					t.Errorf("%s: a %v without a name", page, a.Role)
				}
			}
		}
	}
}
