package panel

import (
	"context"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/internal/search"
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
}

// request is a search the panel runs, waiting for its answer.
type request struct {
	query string
	reply chan []search.Result
}

var testResults = []search.Result{
	{ID: "app:safari", Kind: search.KindApp, Title: "Safari", Detail: "Applications"},
	{ID: "app:slack", Kind: search.KindApp, Title: "Slack", Detail: "Applications"},
	{ID: "path:/docs/spec.md", Kind: search.KindFile, Title: "spec.md", Detail: "~/docs"},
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
	f := &fixture{t: t, searches: make(chan request, 16)}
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
		Hide: func() { f.hidden++ },
		Icon: func(search.Result) *ui.Bitmap { return nil },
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

// setLocale shows tt in the language of tag. MyGo v1.0.0-beta.7 keeps the
// last language any tester was told in a package variable, and tells a
// window of a change only when tag differs from it: a second tester asked
// for zh-Hans would stay in English. Going through "en" first tells it.
func setLocale(tt *ui.Tester, tag string) {
	tt.SetLocale("en")
	tt.SetLocale(tag)
	tt.Frame()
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
	setLocale(f.tt, "zh-Hans")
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
	setLocale(f.tt, "zh-Hans")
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
	for k, want := range map[search.Kind]string{search.KindApp: "App", search.KindFolder: "Folder", search.KindFile: "File", 0: ""} {
		if got := KindLabel(k); got != want {
			t.Errorf("KindLabel(%d) = %q, want %q", k, got, want)
		}
	}
}
