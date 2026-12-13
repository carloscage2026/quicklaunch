package panel

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/internal/actions"
	"github.com/carloscage2026/quicklaunch/internal/search"
	"github.com/carloscage2026/quicklaunch/internal/views/theme"
)

// fixture is a panel over a fixed list of results, which records what it
// was asked to do. Its searches wait for the test to answer them, so that
// their results land when the test expects them, never during a frame the
// tester runs on its own.
type fixture struct {
	t        *testing.T
	p        *Panel
	tt       *ui.Tester
	searches chan request
	opened   []string
	hidden   int
	// acted records the actions run, as "<action> <id>", changed the
	// paths the panel said it changed, and actErr fails the actions.
	acted    []string
	changed  []string
	actErr   error
	settings int // times the settings were opened
	// used records the results acted on, and favorites the IDs kept.
	used      []string
	favorites map[string]bool
	allowed   int // times the user asked to give Full Disk Access
}

// request is a search the panel runs, waiting for its answer.
type request struct {
	query string
	reply chan []search.Result
}

var testResults = []search.Result{
	{ID: "app:safari", Kind: search.KindApp, Title: "Safari", Detail: "Applications", Path: "/Applications/Safari.app"},
	{ID: "app:slack", Kind: search.KindApp, Title: "Slack", Detail: "Applications", Path: "/Applications/Slack.app"},
	{ID: "path:/docs/spec.md", Kind: search.KindFile, Title: "spec.md", Detail: "~/docs", Path: "/docs/spec.md"},
}

// filter is what the fake search finds: the results whose titles hold q.
func filter(q string) []search.Result {
	if q == "" {
		return nil
	}
	var out []search.Result
	for _, r := range testResults {
		if strings.Contains(strings.ToLower(r.Title), strings.ToLower(q)) {
			out = append(out, r)
		}
	}
	return out
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, searches: make(chan request, 16), favorites: map[string]bool{}}
	f.p = New(Deps{
		Search: func(ctx context.Context, q string) ([]search.Result, error) {
			req := request{query: q, reply: make(chan []search.Result, 1)}
			f.searches <- req
			select {
			case rs := <-req.reply:
				return rs, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
		Open: func(r search.Result) error { f.opened = append(f.opened, r.ID); return nil },
		Act: func(id actions.ID, r search.Result) error {
			f.acted = append(f.acted, string(id)+" "+r.ID)
			return f.actErr
		},
		Changed: func(path string) { f.changed = append(f.changed, path) },
		Used:    func(r search.Result) { f.used = append(f.used, r.ID) },
		ToggleFavorite: func(r search.Result) bool {
			f.favorites[r.ID] = !f.favorites[r.ID]
			return f.favorites[r.ID]
		},
		Hide:         func() { f.hidden++ },
		OpenSettings: func() { f.settings++ },
		AllowAccess:  func() { f.allowed++ },
		Icon:         func(search.Result) *ui.Bitmap { return nil },
		GOOS:         "darwin",
	})
	f.p.Hotkey.Set("Alt+Shift+Space")
	f.tt = ui.NewTester(f.p.View, 680, 420)
	t.Cleanup(f.tt.Close)
	f.settle("")
	return f
}

// settle answers the search of query, which the panel runs on a goroutine,
// and runs the frame its results post.
func (f *fixture) settle(query string) {
	f.t.Helper()
	req := <-f.searches
	if req.query != query {
		f.t.Fatalf("searched %q, want %q", req.query, query)
	}
	req.reply <- filter(query)
	for !f.tt.FrameRequested() {
		runtime.Gosched()
	}
	f.tt.Frame()
}

// setLocale shows tt in the language of tag, and English again as the
// test ends, for the tests after it. MyGo v1.0.0-beta.12 keeps the last
// language any tester was told in a package variable, and tells a window
// of a change only when tag differs from it: a second tester asked for
// zh-Hans would stay in English. Going through "en" first tells it.
func setLocale(t *testing.T, tt *ui.Tester, tag string) {
	t.Helper()
	tt.SetLocale("en")
	tt.SetLocale(tag)
	tt.Frame()
	t.Cleanup(func() { tt.SetLocale("en") })
}

func (f *fixture) typeQuery(q string) {
	f.t.Helper()
	if err := f.tt.Focus("Search"); err != nil {
		f.t.Fatal(err)
	}
	f.tt.Type(q)
	f.settle(f.p.Query.Peek())
}

func TestPanelFiltersAndOpens(t *testing.T) {
	f := newFixture(t)
	if !f.tt.HasExactText("Type to search") {
		t.Errorf("texts %q, want the empty query's hint", f.tt.Texts())
	}
	f.typeQuery("s")
	for _, want := range []string{"Safari", "Slack", "spec.md", "App", "File"} {
		if !f.tt.HasExactText(want) {
			t.Errorf("texts %q, want %q", f.tt.Texts(), want)
		}
	}
	if f.p.chosen.Peek() != "app:safari" {
		t.Errorf("chosen %q, want the first result", f.p.chosen.Peek())
	}

	f.tt.Key(0, ui.KeyDown)
	f.tt.Key(0, ui.KeyDown)
	f.tt.Key(0, ui.KeyDown) // stays on the last
	if f.p.chosen.Peek() != "path:/docs/spec.md" {
		t.Errorf("after Down: chosen %q", f.p.chosen.Peek())
	}
	f.tt.Key(0, ui.KeyUp)
	if f.p.chosen.Peek() != "app:slack" {
		t.Errorf("after Up: chosen %q", f.p.chosen.Peek())
	}
	f.tt.Key(0, ui.KeyEnter)
	if !slices.Equal(f.opened, []string{"app:slack"}) || f.hidden != 1 {
		t.Errorf("opened %q, hidden %d times", f.opened, f.hidden)
	}
	if !slices.Equal(f.used, []string{"app:slack"}) {
		t.Errorf("used %q, want the opened app", f.used)
	}
	if u := f.tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read once, outside any binding, at %v", u)
	}
}

func TestPanelNarrowingKeepsFirstChosen(t *testing.T) {
	f := newFixture(t)
	f.typeQuery("s")
	f.tt.Key(0, ui.KeyDown)
	f.typeQuery("p") // "sp": spec.md alone
	if f.p.chosen.Peek() != "path:/docs/spec.md" {
		t.Errorf("chosen %q, want the first result of the new query", f.p.chosen.Peek())
	}
	f.p.Refresh() // the same query searched again keeps the choice
	f.settle("sp")
	if f.p.chosen.Peek() != "path:/docs/spec.md" {
		t.Errorf("after a refresh: chosen %q", f.p.chosen.Peek())
	}
}

func TestPanelNoResultsAndEscape(t *testing.T) {
	f := newFixture(t)
	f.typeQuery("zzz")
	if !f.tt.HasExactText("No results") {
		t.Errorf("texts %q, want No results", f.tt.Texts())
	}
	f.tt.Key(0, ui.KeyEnter) // nothing to open
	if len(f.opened) != 0 || f.hidden != 0 {
		t.Errorf("Enter without results opened %q, hid %d times", f.opened, f.hidden)
	}

	f.tt.Key(0, ui.KeyEscape)
	f.settle("")
	if f.p.Query.Peek() != "" || f.hidden != 0 {
		t.Errorf("first Escape: query %q, hidden %d times", f.p.Query.Peek(), f.hidden)
	}
	f.tt.Key(0, ui.KeyEscape)
	if f.hidden != 1 {
		t.Errorf("second Escape hid %d times, want 1", f.hidden)
	}
}

func TestPanelIndexingFooter(t *testing.T) {
	f := newFixture(t)
	if f.tt.HasText("Indexing files") || !f.tt.HasText("Choose") {
		t.Errorf("texts %q before indexing", f.tt.Texts())
	}
	f.p.Indexing.Set(12345)
	f.tt.Frame()
	if !f.tt.HasExactText("Indexing files… 12,345 items") || f.tt.HasText("Choose") {
		t.Errorf("texts %q while indexing", f.tt.Texts())
	}
	f.p.Indexing.Set(1)
	f.tt.Frame()
	if !f.tt.HasExactText("Indexing files… 1 item") {
		t.Errorf("texts %q with one item", f.tt.Texts())
	}
	setLocale(t, f.tt, "zh-Hans")
	if !f.tt.HasExactText("正在建立索引… 1 项") {
		t.Errorf("texts in Chinese %q", f.tt.Texts())
	}
	f.p.Indexing.Set(-1)
	f.tt.Frame()
	if f.tt.HasText("正在建立索引") {
		t.Errorf("texts %q after indexing", f.tt.Texts())
	}
}

func TestPanelLoadingApps(t *testing.T) {
	f := newFixture(t)
	f.p.Loading.Set(true)
	f.typeQuery("zzz")
	if !f.tt.HasExactText("Finding apps…") {
		t.Errorf("texts %q, want the loading hint", f.tt.Texts())
	}
	f.p.Loading.Set(false)
	f.tt.Frame()
	if !f.tt.HasExactText("No results") {
		t.Errorf("texts %q after loading", f.tt.Texts())
	}
}

func TestPanelFooterAndChinese(t *testing.T) {
	f := newFixture(t)
	if !f.tt.HasText("to show or hide") {
		t.Errorf("texts %q, want the hotkey hint", f.tt.Texts())
	}
	setLocale(t, f.tt, "zh-Hans")
	if !f.tt.HasExactText("输入以搜索") || !f.tt.HasText("显示或隐藏") {
		t.Errorf("texts in Chinese %q", f.tt.Texts())
	}
}

func TestPanelReset(t *testing.T) {
	f := newFixture(t)
	f.typeQuery("sa")
	f.p.Reset()
	f.tt.Frame()
	f.settle("")
	if f.p.Query.Peek() != "" || !f.tt.Focused("Search") {
		t.Errorf("after Reset: query %q, search field focused %v", f.p.Query.Peek(), f.tt.Focused("Search"))
	}
}

// menuItems returns the labels of the actions menu's items, as assistive
// technology reads them.
func menuItems(tt *ui.Tester) []string {
	var out []string
	for _, a := range tt.AccessAll() {
		if a.Role == ui.RoleMenuItem {
			out = append(out, a.Name)
		}
	}
	return out
}

func TestActionsMenu(t *testing.T) {
	f := newFixture(t)
	f.typeQuery("spec")
	f.tt.Key(0, ui.KeyTab)
	want := []string{"Open", "Show in Finder", "Copy Path", "Open in Terminal", "Add to Favorites", "Move to Trash"}
	if got := menuItems(f.tt); !slices.Equal(got, want) {
		t.Fatalf("menu %q, want %q", got, want)
	}
	if !f.tt.Focused("Search") {
		t.Error("the search field lost the keyboard to the menu")
	}
	f.tt.Key(0, ui.KeyDown)
	f.tt.Key(0, ui.KeyDown)
	f.tt.Key(0, ui.KeyDown)
	f.tt.Key(0, ui.KeyEnter)
	if !slices.Equal(f.acted, []string{"terminal path:/docs/spec.md"}) || f.hidden != 1 {
		t.Errorf("acted %q, hidden %d times; want the terminal, the panel hidden", f.acted, f.hidden)
	}
	if !slices.Equal(f.used, []string{"path:/docs/spec.md"}) {
		t.Errorf("used %q", f.used)
	}
	if got := menuItems(f.tt); len(got) != 0 {
		t.Errorf("the menu stayed open: %q", got)
	}
	if u := f.tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read once, outside any binding, at %v", u)
	}
}

func TestActionsMenuOfAnApp(t *testing.T) {
	f := newFixture(t)
	f.typeQuery("safari")
	f.tt.Key(theme.Primary, ui.KeyK)
	if got, want := menuItems(f.tt), []string{"Open", "Show in Finder", "Copy Path", "Add to Favorites"}; !slices.Equal(got, want) {
		t.Errorf("menu of an app %q, want %q", got, want)
	}
	if err := f.tt.Click("Show in Finder"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.acted, []string{"reveal app:safari"}) {
		t.Errorf("acted %q", f.acted)
	}
}

func TestEscapeClosesMenuFirst(t *testing.T) {
	f := newFixture(t)
	f.typeQuery("spec")
	f.tt.Key(0, ui.KeyTab)
	f.tt.Key(0, ui.KeyEscape)
	if len(menuItems(f.tt)) != 0 || f.p.Query.Peek() != "spec" || f.hidden != 0 {
		t.Errorf("after Escape: menu %q, query %q, hidden %d", menuItems(f.tt), f.p.Query.Peek(), f.hidden)
	}
	f.tt.Key(0, ui.KeyTab)
	f.tt.Key(0, ui.KeyTab) // Tab again closes it too
	if len(menuItems(f.tt)) != 0 {
		t.Errorf("a second Tab left the menu open: %q", menuItems(f.tt))
	}
	f.tt.Key(0, ui.KeyTab)
	f.typeQuery("x") // typing goes on, and closes the menu
	if len(menuItems(f.tt)) != 0 {
		t.Errorf("typing left the menu open: %q", menuItems(f.tt))
	}
}

func TestCopyPathAndReveal(t *testing.T) {
	f := newFixture(t)
	f.typeQuery("spec")
	f.tt.Key(theme.Primary|ui.Shift, ui.KeyC)
	f.tt.Frame()
	if got := f.tt.Clipboard(); got != "/docs/spec.md" {
		t.Errorf("clipboard %q", got)
	}
	if !f.tt.HasExactText("Path copied") || f.hidden != 0 {
		t.Errorf("texts %q, hidden %d: want a toast, the panel kept", f.tt.Texts(), f.hidden)
	}
	f.tt.Key(theme.Primary, ui.KeyEnter)
	if !slices.Equal(f.acted, []string{"reveal path:/docs/spec.md"}) || len(f.opened) != 0 {
		t.Errorf("Cmd+Enter acted %q, opened %q", f.acted, f.opened)
	}
}

func TestTrashAsksFirst(t *testing.T) {
	f := newFixture(t)
	f.typeQuery("spec")
	f.tt.Key(0, ui.KeyTab)
	if err := f.tt.Click("Move to Trash"); err != nil {
		t.Fatal(err)
	}
	if !f.tt.HasExactText("Move “spec.md” to the Trash?") {
		t.Fatalf("texts %q, want the question", f.tt.Texts())
	}
	if err := f.tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	if len(f.acted) != 0 || f.tt.HasText("to the Trash?") {
		t.Errorf("Cancel acted %q; texts %q", f.acted, f.tt.Texts())
	}
	if !f.tt.Focused("Search") {
		t.Error("the search field did not get the keyboard back")
	}

	// Escape closes the alert alone: the query stays.
	f.tt.Key(0, ui.KeyTab)
	if err := f.tt.Click("Move to Trash"); err != nil {
		t.Fatal(err)
	}
	f.tt.Key(0, ui.KeyEscape)
	if f.tt.HasText("to the Trash?") || f.p.Query.Peek() != "spec" || len(f.acted) != 0 {
		t.Errorf("Escape: texts %q, query %q, acted %q", f.tt.Texts(), f.p.Query.Peek(), f.acted)
	}

	f.tt.Key(0, ui.KeyTab)
	if err := f.tt.Click("Move to Trash"); err != nil {
		t.Fatal(err)
	}
	if err := f.tt.Click("Move to Trash"); err != nil { // the alert's button
		t.Fatal(err)
	}
	if !slices.Equal(f.acted, []string{"trash path:/docs/spec.md"}) || !slices.Equal(f.changed, []string{"/docs/spec.md"}) {
		t.Errorf("acted %q, changed %q", f.acted, f.changed)
	}
	if !f.tt.HasExactText("Moved to the Trash") || f.hidden != 0 {
		t.Errorf("texts %q, hidden %d", f.tt.Texts(), f.hidden)
	}
}

func TestActionFailure(t *testing.T) {
	f := newFixture(t)
	f.actErr = errors.New("trash /docs/spec.md: no trash on this volume")
	f.typeQuery("spec")
	f.tt.Key(0, ui.KeyTab)
	if err := f.tt.Click("Move to Trash"); err != nil {
		t.Fatal(err)
	}
	if err := f.tt.Click("Move to Trash"); err != nil {
		t.Fatal(err)
	}
	if !f.tt.HasExactText("That didn't work: trash <path>: no trash on this volume") || len(f.changed) != 0 {
		t.Errorf("texts %q, changed %q", f.tt.Texts(), f.changed)
	}
}

func TestFavorite(t *testing.T) {
	f := newFixture(t)
	f.typeQuery("spec")
	f.tt.Key(theme.Primary, ui.KeyD)
	f.settle("spec") // the panel searches again, showing the favorite
	if !f.favorites["path:/docs/spec.md"] || !f.tt.HasExactText("Added to Favorites") {
		t.Errorf("favorites %v, texts %q", f.favorites, f.tt.Texts())
	}
	f.tt.Key(0, ui.KeyTab)
	if got := menuItems(f.tt); !slices.Contains(got, "Add to Favorites") {
		t.Errorf("menu %q", got)
	}
	f.tt.Key(0, ui.KeyEscape)
	f.tt.Key(theme.Primary, ui.KeyD)
	f.settle("spec")
	if f.favorites["path:/docs/spec.md"] || !f.tt.HasExactText("Removed from Favorites") {
		t.Errorf("favorites %v, texts %q", f.favorites, f.tt.Texts())
	}
}

func TestFavoriteStar(t *testing.T) {
	f := newFixture(t)
	f.typeQuery("safari")
	if f.tt.HasExactText("Favorite") {
		t.Error("a result that is no favorite shows the star")
	}
	// The search marks favorites: a result found so shows the star, and
	// the actions menu offers to take it out.
	if err := f.tt.Focus("Search"); err != nil {
		t.Fatal(err)
	}
	f.tt.Type("x")
	req := <-f.searches
	fav := testResults[0]
	fav.Favorite = true
	req.reply <- []search.Result{fav}
	for !f.tt.FrameRequested() {
		runtime.Gosched()
	}
	f.tt.Frame()
	if !f.tt.HasExactText("Favorite") {
		t.Errorf("texts %q, want the star", f.tt.Texts())
	}
	f.tt.Key(0, ui.KeyTab)
	if got := menuItems(f.tt); !slices.Contains(got, "Remove from Favorites") {
		t.Errorf("menu of a favorite %q", got)
	}
}

func TestOpenSettingsShortcut(t *testing.T) {
	f := newFixture(t)
	f.tt.Key(theme.Primary, ui.KeyComma)
	if f.settings != 1 {
		t.Errorf("the settings opened %d times", f.settings)
	}
}

func TestActionsInChinese(t *testing.T) {
	f := newFixture(t)
	setLocale(t, f.tt, "zh-Hans")
	if err := f.tt.Focus("搜索"); err != nil {
		t.Fatal(err)
	}
	f.tt.Type("spec")
	f.settle("spec")
	f.tt.Key(0, ui.KeyTab)
	if got, want := menuItems(f.tt), []string{"打开", "在访达中显示", "复制路径", "在终端中打开", "加入收藏", "移到废纸篓"}; !slices.Equal(got, want) {
		t.Errorf("menu in Chinese %q, want %q", got, want)
	}
	if got := ActionLabel(actions.Trash, "windows", false); got != "移到回收站" {
		t.Errorf("Windows' trash in Chinese = %q", got)
	}
}

func TestKeys(t *testing.T) {
	want := "Alt+Shift+Space"
	if runtime.GOOS == "darwin" {
		want = "⌥⇧Space"
	}
	if got := Keys("Alt+Shift+Space"); got != want {
		t.Errorf("Keys = %q, want %q", got, want)
	}
	if got := Keys("not a shortcut"); got != "not a shortcut" {
		t.Errorf("Keys(invalid) = %q", got)
	}
}

func TestKindLabel(t *testing.T) {
	for k, want := range map[search.Kind]string{
		search.KindApp: "App", search.KindFolder: "Folder", search.KindFile: "File",
		search.KindWeb: "Web Search", search.KindCommand: "Command", search.KindCalc: "Calculator", 0: "",
	} {
		if got := KindLabel(k); got != want {
			t.Errorf("KindLabel(%d) = %q, want %q", k, got, want)
		}
	}
}

func TestRowTitle(t *testing.T) {
	for _, tc := range []struct {
		r    search.Result
		want string
	}{
		{search.Result{Kind: search.KindWeb, Title: "Google", Query: "mygo"}, "Search Google for “mygo”"},
		{search.Result{Kind: search.KindWeb, Title: "Google"}, "Open Google"},
		{search.Result{Kind: search.KindCommand, Title: "Notes", Query: "todo"}, "Notes: “todo”"},
		{search.Result{Kind: search.KindCommand, Title: "Projects"}, "Projects"},
		{search.Result{Kind: search.KindFile, Title: "spec.md", Query: "spec"}, "spec.md"},
	} {
		if got := RowTitle(tc.r); got != tc.want {
			t.Errorf("RowTitle(%+v) = %q, want %q", tc.r, got, tc.want)
		}
	}
}

// webRow is the row the keywords give for "bd 天气".
var webRow = search.Result{ID: "web:bd", Kind: search.KindWeb, Title: "百度", Detail: "www.baidu.com",
	URL: "https://www.baidu.com/s?wd=%E5%A4%A9%E6%B0%94", Keyword: "bd", Query: "天气"}

// reply answers the panel's next search with rs, whatever it searched,
// and runs the frame its results post.
func (f *fixture) reply(rs ...search.Result) {
	f.t.Helper()
	req := <-f.searches
	req.reply <- rs
	for !f.tt.FrameRequested() {
		runtime.Gosched()
	}
	f.tt.Frame()
}

func TestWebSearchRow(t *testing.T) {
	f := newFixture(t)
	if err := f.tt.Focus("Search"); err != nil {
		t.Fatal(err)
	}
	f.tt.Type("bd 天气")
	f.reply(webRow)
	for _, want := range []string{"Search 百度 for “天气”", "www.baidu.com", "Web Search"} {
		if !f.tt.HasExactText(want) {
			t.Errorf("texts %q, want %q", f.tt.Texts(), want)
		}
	}
	named := false
	for _, a := range f.tt.AccessAll() {
		named = named || a.Role == ui.RoleListItem && a.Name == "Search 百度 for “天气”"
	}
	if !named {
		t.Error("the row does not read as what it does")
	}

	// A web search is opened, and has no other action: their shortcuts do
	// nothing.
	f.tt.Key(0, ui.KeyTab)
	if got := menuItems(f.tt); !slices.Equal(got, []string{"Open"}) {
		t.Errorf("menu %q, want Open alone", got)
	}
	f.tt.Key(0, ui.KeyEscape)
	f.tt.Key(theme.Primary, ui.KeyD)
	f.tt.Key(theme.Primary, ui.KeyEnter)
	f.tt.Key(theme.Primary|ui.Shift, ui.KeyC)
	f.tt.Frame()
	if len(f.favorites) != 0 || len(f.acted) != 0 || f.hidden != 0 || f.tt.HasExactText("Removed from Favorites") {
		t.Errorf("favorites %v, acted %q, hidden %d, texts %q: want nothing done", f.favorites, f.acted, f.hidden, f.tt.Texts())
	}

	f.tt.Key(0, ui.KeyEnter)
	if !slices.Equal(f.opened, []string{"web:bd"}) || f.hidden != 1 {
		t.Errorf("opened %q, hidden %d times", f.opened, f.hidden)
	}
	setLocale(t, f.tt, "zh-Hans")
	for _, want := range []string{"用 百度 搜索“天气”", "网页搜索"} {
		if !f.tt.HasExactText(want) {
			t.Errorf("texts in Chinese %q, want %q", f.tt.Texts(), want)
		}
	}
	if u := f.tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read once, outside any binding, at %v", u)
	}
}

func TestCalcRow(t *testing.T) {
	f := newFixture(t)
	if err := f.tt.Focus("Search"); err != nil {
		t.Fatal(err)
	}
	f.tt.Type("(1+2)*3^2")
	f.reply(search.Result{ID: "calc", Kind: search.KindCalc, Title: "27", Detail: "(1+2)*3^2", Rank: -2})
	for _, want := range []string{"27", "(1+2)*3^2", "Calculator", "↑↓ Choose   ↵ Copy   ⇥ Actions   esc Close"} {
		if !f.tt.HasExactText(want) {
			t.Errorf("texts %q, want %q", f.tt.Texts(), want)
		}
	}
	f.tt.Key(0, ui.KeyTab)
	if got := menuItems(f.tt); !slices.Equal(got, []string{"Copy Result"}) {
		t.Errorf("menu %q, want Copy Result alone", got)
	}
	f.tt.Key(0, ui.KeyEscape)

	// Enter copies the value, and the panel stays, saying so.
	f.tt.Key(0, ui.KeyEnter)
	f.tt.Frame()
	if got := f.tt.Clipboard(); got != "27" {
		t.Errorf("clipboard %q, want the value", got)
	}
	if !f.tt.HasExactText("Result copied") || f.hidden != 0 || len(f.opened) != 0 {
		t.Errorf("texts %q, hidden %d, opened %q", f.tt.Texts(), f.hidden, f.opened)
	}
	if u := f.tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read once, outside any binding, at %v", u)
	}
}

func TestAccessBanner(t *testing.T) {
	f := newFixture(t)
	if f.tt.HasText("Full Disk Access") || f.tt.HasExactText("Allow…") {
		t.Error("the banner shows while the app has the access it needs")
	}
	f.p.Banner.Set(NoFullDisk)
	f.tt.Frame()
	if !f.tt.HasText("doesn't have Full Disk Access") {
		t.Fatalf("texts %q, want the banner", f.tt.Texts())
	}
	if err := f.tt.Click("Allow…"); err != nil {
		t.Fatal(err)
	}
	if f.allowed != 1 {
		t.Errorf("Allow asked %d times, want 1", f.allowed)
	}

	// After an update, the folders macOS asks about wait for the user.
	f.p.Banner.Set(FoldersHeld)
	f.tt.Frame()
	if !f.tt.HasText("was updated") || f.tt.HasText("Full Disk Access") {
		t.Fatalf("texts %q, want the banner of the update", f.tt.Texts())
	}
	if err := f.tt.Click("Allow…"); err != nil {
		t.Fatal(err)
	}
	if f.allowed != 2 {
		t.Errorf("Allow asked %d times, want 2", f.allowed)
	}

	f.p.Banner.Set(NoBanner) // allowed
	f.tt.Frame()
	if f.tt.HasText("was updated") || f.tt.HasExactText("Allow…") {
		t.Errorf("texts %q: the banner stayed", f.tt.Texts())
	}
	if u := f.tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read once, outside any binding, at %v", u)
	}
}
