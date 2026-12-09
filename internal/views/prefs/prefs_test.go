package prefs

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/internal/commands"
	"github.com/carloscage2026/quicklaunch/internal/search"
	"github.com/carloscage2026/quicklaunch/internal/settings"
	"github.com/carloscage2026/quicklaunch/internal/update"
	"github.com/carloscage2026/quicklaunch/internal/views/theme"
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
	guide   *guide
	allowed int // times the user let the app read the held folders
	updates *update.Fake
}

// newFixture shows the settings window of goos, with the deps that opts
// change.
func newFixture(t *testing.T, goos string, opts ...func(*Deps)) *fixture {
	t.Helper()
	store, err := settings.Open(filepath.Join(t.TempDir(), "settings.json"), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, store: store, hotkey: &fakeHotkey{current: "Alt+Shift+Space", taken: map[string]bool{}},
		history: &fakeHistory{count: 3, favorites: []search.Result{{ID: "app:safari", Title: "Safari", Detail: "Applications"}}},
		guide:   &guide{}, updates: &update.Fake{Enable: true, Auto: true}}
	deps := Deps{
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

		GuideFullDiskAccess: f.guide.start,
		AllowFolders:        func() { f.allowed++ },
		Updates:             f.updates,
		Version:             "0.2.0",
	}
	for _, opt := range opts {
		opt(&deps)
	}
	f.p = New(deps)
	f.p.DefaultRoots.Set([]string{"/Users/ada", "/Volumes/External"})
	f.tt = ui.NewTester(f.p.View, testWidth, testHeight)
	t.Cleanup(f.tt.Close)
	return f
}

// The size of the tester's window.
const testWidth, testHeight = 700, 600

// reveal scrolls the page until the element labeled s shows whole, as the
// user would: the fonts of some systems, as Windows', make a page longer
// than the window.
func (f *fixture) reveal(s string) {
	f.t.Helper()
	r, ok := f.tt.Find(s)
	if !ok {
		f.t.Fatalf("nothing shows %q", s)
	}
	if below := r.Y + r.H + 8 - testHeight; below > 0 {
		f.tt.Scroll(ui.Point{X: testWidth - 100, Y: testHeight / 2}, 0, below) // over the page, past the sidebar
		f.tt.Frame()
	}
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
	if f.p.hk.value.Peek().Accelerator() != "Alt+Shift+Space" {
		t.Errorf("the field shows %q, want the hotkey kept", f.p.hk.value.Peek().Accelerator())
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

func TestAccessOnSearchPage(t *testing.T) {
	f := newFixture(t, "darwin")
	f.p.FullDisk.Set(true)
	if err := f.tt.Click("Search"); err != nil {
		t.Fatal(err)
	}
	if !f.tt.HasExactText("Protected Folders") {
		t.Fatalf("texts %q, want the choice of access", f.tt.Texts())
	}
	if err := f.tt.Click("Full Disk Access (Recommended)"); err != nil {
		t.Fatal(err)
	}
	if got := f.store.Get().Access; got != settings.AccessFull || !f.tt.HasExactText("Quicklaunch has Full Disk Access.") {
		t.Errorf("access %q, texts %q", got, f.tt.Texts())
	}
	if f.guide.calls != 0 {
		t.Errorf("the app has the access, yet a guide started")
	}
}

func TestFoldersHeldOnSearchPage(t *testing.T) {
	f := newFixture(t, "darwin")
	if err := f.store.Update(func(v *settings.Settings) { v.Access = settings.AccessFolders }); err != nil {
		t.Fatal(err)
	}
	f.p.Refresh()
	if err := f.tt.Click("Search"); err != nil {
		t.Fatal(err)
	}
	if f.tt.HasText("was updated") {
		t.Errorf("texts %q: the folders are not held", f.tt.Texts())
	}
	f.p.FoldersHeld.Set(true) // after an update
	f.tt.Frame()
	if !f.tt.HasText("was updated") {
		t.Fatalf("texts %q, want why the folders are not read", f.tt.Texts())
	}
	if err := f.tt.Click("Allow…"); err != nil {
		t.Fatal(err)
	}
	if f.allowed != 1 {
		t.Errorf("Allow let the folders be read %d times, want 1", f.allowed)
	}
	f.p.FoldersHeld.Set(false)
	f.tt.Frame()
	if f.tt.HasText("was updated") {
		t.Errorf("texts %q: the note stayed", f.tt.Texts())
	}
	// Another choice reads them not, or reads them all: nothing waits.
	f.p.FoldersHeld.Set(true)
	if err := f.tt.Click("Don't Read Them"); err != nil {
		t.Fatal(err)
	}
	if f.tt.HasText("was updated") {
		t.Errorf("texts %q: the note shows for another choice", f.tt.Texts())
	}
	if u := f.tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read once, outside any binding, at %v", u)
	}
}

func TestNoAccessChoiceOnWindows(t *testing.T) {
	f := newFixture(t, "windows")
	if err := f.tt.Click("Search"); err != nil {
		t.Fatal(err)
	}
	if f.tt.HasExactText("Protected Folders") {
		t.Error("Windows keeps no folders from apps, yet the page asks about them")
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
	f.reveal("Rebuild Index")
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
	f.reveal("Rebuild Index")
	if err := f.tt.Click("Rebuild Index"); err != nil {
		t.Fatal(err)
	}
	if f.rebuilt != 1 {
		t.Error("Rebuild Index ran during a scan")
	}
}

func TestNTFSSwitchOnWindows(t *testing.T) {
	f := newFixture(t, "windows")
	if err := f.tt.Click("Search"); err != nil {
		t.Fatal(err)
	}
	f.reveal("Index drives faster, with administrator rights")
	if f.store.Get().Index.NTFS {
		t.Fatal("the setting is on before it is turned on")
	}
	if f.tt.HasText("Reading drives from their file tables.") {
		t.Error("a status is shown for a state with nothing to say")
	}
	if !f.tt.HasText("Windows asks you to allow it each time Quicklaunch starts.") {
		t.Errorf("the hint is missing: %q", f.tt.Texts())
	}

	if err := f.tt.Click("Index drives faster, with administrator rights"); err != nil {
		t.Fatal(err)
	}
	if !f.store.Get().Index.NTFS {
		t.Error("the switch saved nothing")
	}
	if err := f.tt.Click("Index drives faster, with administrator rights"); err != nil {
		t.Fatal(err)
	}
	if f.store.Get().Index.NTFS {
		t.Error("the switch did not turn off")
	}

	// What the index says of how it reads the drives shows under the switch.
	for _, tc := range []struct {
		state NTFSState
		en    string
		zh    string
	}{
		{NTFSOn, "Reading drives from their file tables.", "正在从磁盘的文件表读取。"},
		{NTFSDeclined, "Administrator rights were declined. Drives are read folder by folder until you turn this off and on.", "管理员权限被拒绝。关闭再打开此开关之前，会逐个文件夹读取磁盘。"},
		{NTFSStandardUser, "This account cannot give administrator rights. Drives are read folder by folder.", "此账户无法授予管理员权限，会逐个文件夹读取磁盘。"},
		{NTFSNoJournal, "A drive has no change journal. It is read folder by folder.", "有的磁盘没有更改日志，会逐个文件夹读取它。"},
		{NTFSLost, "The helper that reads drives stopped. Drives are read folder by folder until you turn this off and on.", "读取磁盘的辅助进程已停止。关闭再打开此开关之前，会逐个文件夹读取磁盘。"},
	} {
		f.p.NTFS.Set(tc.state)
		f.tt.Frame()
		if !f.tt.HasText(tc.en) {
			t.Errorf("state %d: texts %q, want %q", tc.state, f.tt.Texts(), tc.en)
		}
		f.tt.SetLocale("zh-Hans")
		f.tt.Frame()
		if !f.tt.HasText(tc.zh) {
			t.Errorf("state %d in Chinese: texts %q, want %q", tc.state, f.tt.Texts(), tc.zh)
		}
		f.tt.SetLocale("en")
		f.tt.Frame()
	}
	f.p.NTFS.Set(NTFSNone)
	f.tt.Frame()
	if f.tt.HasText("Reading drives from their file tables.") || f.tt.HasText("Administrator rights were declined.") {
		t.Error("a status stays when there is none")
	}

	for _, a := range f.tt.AccessAll() {
		switch a.Role {
		case ui.RoleButton, ui.RoleSwitch, ui.RoleRadio, ui.RoleTextField:
			if a.Name == "" {
				t.Errorf("a %v without a name", a.Role)
			}
		}
	}
	if u := f.tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read without a binding: %v", u)
	}
}

func TestNoNTFSSwitchElsewhere(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		f := newFixture(t, goos)
		if err := f.tt.Click("Search"); err != nil {
			t.Fatal(err)
		}
		if f.tt.HasText("Index drives faster") {
			t.Errorf("%s has drives to read from file tables, which only Windows does: the page offers it", goos)
		}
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
	for _, page := range []string{"General", "Search", "Keywords", "Favorites & History"} {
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

func TestKeywordsPage(t *testing.T) {
	f := newFixture(t, "darwin")
	if err := f.tt.Click("Keywords"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"gg", "Google", "bd", "百度", "bing", "gh"} {
		if !f.tt.HasExactText(want) {
			t.Errorf("texts %q, want %q", f.tt.Texts(), want)
		}
	}

	// A new keyword: the form says what is wrong until it is right.
	if err := f.tt.Click("Add Keyword…"); err != nil {
		t.Fatal(err)
	}
	if err := f.tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	if !f.tt.HasExactText("Type a keyword.") {
		t.Errorf("texts %q, want the empty keyword's error", f.tt.Texts())
	}
	// A field and its label share a name: a click focuses the field.
	fill := func(label, text string) {
		t.Helper()
		if err := f.tt.Click(label); err != nil {
			t.Fatal(err)
		}
		f.tt.Key(theme.Primary, ui.KeyA)
		f.tt.Type(text)
	}
	fill("Keyword", "gg")
	if err := f.tt.Click("Open a folder or file"); err != nil {
		t.Fatal(err)
	}
	fill("Path", "Projects")
	if err := f.tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	if !f.tt.HasExactText("Another keyword is already “gg”.") {
		t.Errorf("texts %q, want the duplicate's error", f.tt.Texts())
	}
	fill("Keyword", "ql")
	if err := f.tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	if !f.tt.HasExactText("Type the full path, from the top of the disk.") {
		t.Errorf("texts %q, want the relative path's error", f.tt.Texts())
	}
	fill("Path", "/Users/ada/Projects")
	fill("Name", "Projects")
	if err := f.tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	cmds := f.store.Get().Commands
	if len(cmds) != 5 || !cmds[4].Equal(commands.Command{Keyword: "ql", Name: "Projects", Kind: commands.Open, Target: "/Users/ada/Projects"}) {
		t.Fatalf("commands %+v", cmds)
	}
	if f.tt.HasText("Type the full path") {
		t.Error("the form stayed open")
	}

	// A web search edited with a script's address is refused.
	if err := f.tt.Click("Edit gg"); err != nil {
		t.Fatal(err)
	}
	fill("Address, with {query} where the query goes", "javascript:alert('{query}')")
	if err := f.tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	if !f.tt.HasText("would open a file or run a script") || f.store.Get().Commands[0].Target != commands.Defaults()[0].Target {
		t.Errorf("texts %q, commands %+v", f.tt.Texts(), f.store.Get().Commands[0])
	}
	if err := f.tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}

	// A program's arguments, one a line.
	if err := f.tt.Click("Add Keyword…"); err != nil {
		t.Fatal(err)
	}
	fill("Keyword", "rg")
	if err := f.tt.Click("Run a program"); err != nil {
		t.Fatal(err)
	}
	fill("Program", "rg")
	if err := f.tt.Click("Arguments, one a line, with {query} where the query goes"); err != nil {
		t.Fatal(err)
	}
	f.tt.Type("--fixed-strings")
	f.tt.Key(0, ui.KeyEnter)
	f.tt.Type("{query}")
	if err := f.tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	if got := f.store.Get().Commands; len(got) != 6 || !slices.Equal(got[5].Args, []string{"--fixed-strings", "{query}"}) {
		t.Fatalf("commands %+v", got)
	}

	if err := f.tt.Click("Remove bd"); err != nil {
		t.Fatal(err)
	}
	if got := f.store.Get().Commands; len(got) != 5 || slices.ContainsFunc(got, func(c commands.Command) bool { return c.Keyword == "bd" }) {
		t.Errorf("after removing bd: %+v", got)
	}
	if err := f.tt.Click("Restore Defaults"); err != nil {
		t.Fatal(err)
	}
	if got := f.store.Get().Commands; len(got) != 4 {
		t.Errorf("after restoring: %+v", got)
	}
}

func TestUpdatesPage(t *testing.T) {
	f := newFixture(t, "darwin")
	f.updates.Last = time.Date(2026, 5, 1, 9, 30, 0, 0, time.UTC)
	if err := f.tt.Click("Updates"); err != nil {
		t.Fatal(err)
	}
	if !f.tt.HasExactText("Quicklaunch 0.2.0") || !f.tt.HasText("Not checked") {
		t.Fatalf("texts %q, want the version", f.tt.Texts())
	}
	if f.tt.HasText("don't update") || f.tt.HasText("can't update") {
		t.Errorf("texts %q: this build updates", f.tt.Texts())
	}
	if err := f.tt.Click("Check for Updates…"); err != nil {
		t.Fatal(err)
	}
	if f.updates.Checks != 1 {
		t.Errorf("checked %d times, want 1", f.updates.Checks)
	}
	// The updater tells when a check found something.
	f.updates.Available = "0.3.0"
	f.updates.Changed()
	f.tt.Frame()
	if !f.tt.HasExactText("Version 0.3.0 is available.") {
		t.Errorf("texts %q, want the version found", f.tt.Texts())
	}
	f.updates.Available = ""
	f.updates.Changed()
	f.tt.Frame()
	if !f.tt.HasText("Last checked") {
		t.Errorf("texts %q, want when the app checked", f.tt.Texts())
	}

	if !f.tt.Checked("Check for updates automatically") {
		t.Error("the switch shows automatic checks off, which the updater has on")
	}
	if err := f.tt.Click("Download and install updates automatically"); err != nil {
		t.Fatal(err)
	}
	if !f.updates.Download {
		t.Error("the switch did not turn automatic downloads on")
	}
	if err := f.tt.Click("Check for updates automatically"); err != nil {
		t.Fatal(err)
	}
	if f.updates.Auto {
		t.Error("the switch did not turn automatic checks off")
	}
	if a, ok := f.tt.AccessNamed("Download and install updates automatically"); !ok || !a.Disabled {
		t.Errorf("downloads without checks: %+v", a)
	}

	if err := f.tt.Click("Get beta versions"); err != nil {
		t.Fatal(err)
	}
	if !f.store.Get().Beta {
		t.Error("the switch did not save the channel")
	}
	if f.tt.HasText("go back to an older version") {
		t.Errorf("texts %q: a release runs, nothing to wait for", f.tt.Texts())
	}
	if u := f.tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read once, outside any binding, at %v", u)
	}
}

func TestUpdatesOfDevelopmentBuild(t *testing.T) {
	f := newFixture(t, "darwin", func(d *Deps) {
		d.Updates = &update.Fake{Enable: false}
		d.Version, d.Dev = "", true
	})
	if err := f.tt.Click("Updates"); err != nil {
		t.Fatal(err)
	}
	if !f.tt.HasExactText("Quicklaunch (Development Build)") || !f.tt.HasExactText("Development builds don't update themselves.") {
		t.Fatalf("texts %q, want why the app does not update", f.tt.Texts())
	}
	// The update window says it too, as the user asks.
	if err := f.tt.Click("Check for Updates…"); err != nil {
		t.Fatal(err)
	}
	if got := f.p.deps.Updates.(*update.Fake).Checks; got != 1 {
		t.Errorf("checked %d times, want 1", got)
	}
}

func TestUpdatesBackToReleases(t *testing.T) {
	f := newFixture(t, "darwin", func(d *Deps) {
		d.Version = "0.2.0-beta.1"
		if err := d.Settings.Update(func(v *settings.Settings) { v.Beta = true }); err != nil {
			t.Fatal(err)
		}
	})
	if err := f.tt.Click("Updates"); err != nil {
		t.Fatal(err)
	}
	if !f.tt.Checked("Get beta versions") || f.tt.HasText("go back to an older version") {
		t.Fatalf("on the betas: texts %q", f.tt.Texts())
	}
	if err := f.tt.Click("Get beta versions"); err != nil {
		t.Fatal(err)
	}
	if f.store.Get().Beta {
		t.Error("the switch did not save the channel")
	}
	if !f.tt.HasText("newer than 0.2.0-beta.1 is out") {
		t.Errorf("texts %q, want why no older version comes", f.tt.Texts())
	}
	if u := f.tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read once, outside any binding, at %v", u)
	}
}

func TestAboutPage(t *testing.T) {
	f := newFixture(t, "darwin")
	if err := f.tt.Click("About"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Quicklaunch", "Version 0.2.0"} {
		if !f.tt.HasExactText(want) {
			t.Errorf("texts %q, want %q", f.tt.Texts(), want)
		}
	}
	if !f.tt.HasText("MIT License") {
		t.Errorf("texts %q, want the license", f.tt.Texts())
	}
	for _, button := range []string{"Website", "Release Notes", "Report an Issue"} {
		if err := f.tt.Click(button); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{homeURL, releasesURL, issuesURL}
	if got := f.tt.OpenedURLs(); !slices.Equal(got, want) {
		t.Errorf("opened %q, want %q", got, want)
	}
	f.tt.SetLocale("zh-Hans")
	f.tt.Frame()
	if !f.tt.HasExactText("版本 0.2.0") || !f.tt.HasExactText("报告问题") {
		t.Errorf("in Chinese: texts %q", f.tt.Texts())
	}
	if u := f.tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read once, outside any binding, at %v", u)
	}
}
