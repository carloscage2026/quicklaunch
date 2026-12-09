package history

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/carloscage2026/quicklaunch/internal/search"
)

// clock is a time the test moves.
type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newStore(t *testing.T) (*Store, *clock, string) {
	t.Helper()
	c := &clock{t: time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)}
	path := filepath.Join(t.TempDir(), "history.json")
	s, err := Open(path, c.now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	s.exists = func(string) bool { return true }
	return s, c, path
}

var (
	report = search.Result{ID: "path:/docs/report.pdf", Kind: search.KindFile, Title: "report.pdf", Detail: "~/docs", Path: "/docs/report.pdf"}
	safari = search.Result{ID: "app:com.apple.Safari", Kind: search.KindApp, Title: "Safari", Path: "/Applications/Safari.app", AppID: "com.apple.Safari"}
	notes  = search.Result{ID: "path:/docs/notes.txt", Kind: search.KindFile, Title: "notes.txt", Path: "/docs/notes.txt"}
)

func ids(rs []search.Result) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.ID)
	}
	return out
}

func TestScoreDecays(t *testing.T) {
	s, c, _ := newStore(t)
	for range 3 {
		s.Used(report)
	}
	if got := s.Score(report.ID); got != 3 {
		t.Errorf("score after three uses = %v", got)
	}
	c.advance(HalfLife)
	if got := s.Score(report.ID); math.Abs(got-1.5) > 1e-9 {
		t.Errorf("score after a half-life = %v, want 1.5", got)
	}
	s.Used(report)
	if got := s.Score(report.ID); math.Abs(got-2.5) > 1e-9 {
		t.Errorf("score after one more use = %v, want 2.5", got)
	}
	if s.Score("unknown") != 0 {
		t.Error("a result never used has a score")
	}
}

func TestPersists(t *testing.T) {
	s, c, path := newStore(t)
	s.Used(report)
	s.ToggleFavorite(safari)
	s.Close() // writes what changed
	again, err := Open(path, c.now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(again.Close)
	again.exists = func(string) bool { return true }
	if again.Score(report.ID) != 1 || !again.IsFavorite(safari.ID) {
		t.Errorf("read back: score %v, favorite %v", again.Score(report.ID), again.IsFavorite(safari.ID))
	}
	if got := again.Recent(5); !slices.Equal(ids(got), []string{report.ID}) || got[0].Detail != "~/docs" {
		t.Errorf("recent read back %+v", got)
	}
}

func TestFavoritesAndRecent(t *testing.T) {
	s, c, _ := newStore(t)
	for _, r := range []search.Result{report, safari, notes} {
		s.Used(r)
		c.advance(time.Minute)
	}
	if on := s.ToggleFavorite(report); !on {
		t.Fatal("ToggleFavorite made no favorite")
	}
	if got := ids(s.Favorites()); !slices.Equal(got, []string{report.ID}) {
		t.Errorf("favorites %q", got)
	}
	if got := s.Favorites(); !got[0].Favorite {
		t.Error("a favorite is not marked")
	}
	// Recent leaves the favorites out, newest first.
	if got := ids(s.Recent(5)); !slices.Equal(got, []string{notes.ID, safari.ID}) {
		t.Errorf("recent %q", got)
	}
	if got := ids(s.Recent(1)); !slices.Equal(got, []string{notes.ID}) {
		t.Errorf("recent(1) %q", got)
	}
	if on := s.ToggleFavorite(report); on || s.IsFavorite(report.ID) {
		t.Error("a second toggle kept the favorite")
	}
	s.ToggleFavorite(notes)
	s.RemoveFavorite(notes.ID)
	if s.IsFavorite(notes.ID) {
		t.Error("RemoveFavorite kept the favorite")
	}
}

func TestRecentLeavesOutWhatIsGone(t *testing.T) {
	s, _, _ := newStore(t)
	s.exists = func(path string) bool { return path != notes.Path }
	for _, r := range []search.Result{report, notes, safari} {
		s.Used(r)
	}
	if got := ids(s.Recent(5)); slices.Contains(got, notes.ID) || len(got) != 2 {
		t.Errorf("recent %q, want the deleted file left out", got)
	}
}

func TestClearKeepsFavorites(t *testing.T) {
	s, _, _ := newStore(t)
	for _, r := range []search.Result{report, safari} {
		s.Used(r)
	}
	s.ToggleFavorite(safari)
	s.Clear()
	if s.Count() != 0 || s.Score(report.ID) != 0 || s.Score(safari.ID) != 0 || !s.IsFavorite(safari.ID) {
		t.Errorf("after Clear: count %d, favorite %v", s.Count(), s.IsFavorite(safari.ID))
	}
	if len(s.Recent(5)) != 0 {
		t.Errorf("recent after Clear: %q", ids(s.Recent(5)))
	}
}

func TestSearch(t *testing.T) {
	s, _, _ := newStore(t)
	for _, r := range []search.Result{report, safari, notes} {
		s.Used(r)
	}
	rs, err := s.Search(context.Background(), search.Query{Text: "rep"})
	if err != nil || !slices.Equal(ids(rs), []string{report.ID}) || rs[0].Rank != 1 {
		t.Errorf("Search(rep) = %+v, %v", rs, err)
	}
	if rs, _ := s.Search(context.Background(), search.Query{Text: " "}); rs != nil {
		t.Errorf("Search(blank) = %q", ids(rs))
	}
}

func TestPruneForgetsWhatCountsLeast(t *testing.T) {
	s, c, _ := newStore(t)
	s.Used(notes)
	s.ToggleFavorite(safari)
	c.advance(200 * 24 * time.Hour) // long unused: its score is next to nothing
	s.Used(report)
	if s.Score(notes.ID) != 0 || s.Count() != 1 || !s.IsFavorite(safari.ID) {
		t.Errorf("after pruning: notes %v, count %d, favorite %v", s.Score(notes.ID), s.Count(), s.IsFavorite(safari.ID))
	}
}

func TestOnlyAppsFilesAndFolders(t *testing.T) {
	s, _, _ := newStore(t)
	s.Used(search.Result{ID: "web:gg", Kind: search.KindWeb, Title: "Google"})
	if s.Count() != 0 || s.ToggleFavorite(search.Result{ID: "cmd:ql", Kind: search.KindCommand}) {
		t.Errorf("the history kept a web search or a command: count %d", s.Count())
	}
}

func TestOnChange(t *testing.T) {
	s, _, _ := newStore(t)
	changes := 0
	s.OnChange(func() { changes++ })
	s.Used(report)
	s.ToggleFavorite(report)
	if changes != 2 {
		t.Errorf("told %d times", changes)
	}
}

func TestFlushWritesInTheBackground(t *testing.T) {
	s, c, path := newStore(t)
	s.Used(report)
	s.Flush() // what the writer does a moment after a change
	again, err := Open(path, c.now)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if again.Score(report.ID) != 1 {
		t.Errorf("score read back %v", again.Score(report.ID))
	}
	// A write that fails keeps the change, for the next one.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	s.Used(notes)
	s.Flush()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	s.Flush()
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the change was not written again: %v", err)
	}
}

func TestCorruptFileIsSetAside(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	if err := os.WriteFile(path, []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &clock{t: time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)}
	s, err := Open(path, c.now)
	if err != nil || s.Count() != 0 {
		t.Fatalf("Open(corrupt) = %v", err)
	}
	t.Cleanup(s.Close)
	if _, err := os.Stat(path + ".bad-20260501T090000Z"); err != nil {
		t.Errorf("the corrupt file was not kept: %v", err)
	}
}
