package search

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type fakeProvider struct {
	results []Result
	err     error
	queries []Query
}

func (f *fakeProvider) Search(_ context.Context, q Query) ([]Result, error) {
	f.queries = append(f.queries, q)
	return f.results, f.err
}

func ids(rs []Result) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.ID)
	}
	return out
}

func TestEngineMergesAndRanks(t *testing.T) {
	apps := &fakeProvider{results: []Result{
		{ID: "app:notes", Kind: KindApp, Title: "Notes", Rank: 2},
		{ID: "app:nova", Kind: KindApp, Title: "Nova", Rank: 0},
	}}
	files := &fakeProvider{results: []Result{
		{ID: "path:/n/notes.txt", Kind: KindFile, Title: "notes.txt", Rank: 0, Depth: 2},
		{ID: "path:/n", Kind: KindFolder, Title: "n", Rank: 0, Depth: 1},
		{ID: "app:notes", Kind: KindApp, Title: "Notes", Rank: 2},                                              // a duplicate
		{ID: "path:/Applications/Nova.app", Kind: KindFile, Title: "Nova.app", Path: "/Applications/Nova.app"}, // the app again
	}}
	apps.results[1].Path = "/Applications/Nova.app"
	e := NewEngine(3, apps, files)
	rs, err := e.Search(context.Background(), "no")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"app:nova", "path:/n", "path:/n/notes.txt"}; !slices.Equal(ids(rs), want) {
		t.Errorf("Search = %q, want %q", ids(rs), want)
	}
	if len(apps.queries) != 1 || apps.queries[0] != (Query{Text: "no", Limit: 3}) {
		t.Errorf("queries = %+v", apps.queries)
	}
}

func TestEngineEmptyQuery(t *testing.T) {
	p := &fakeProvider{results: []Result{{ID: "x"}}}
	rs, err := NewEngine(0, p).Search(context.Background(), "   ")
	if err != nil || rs != nil || len(p.queries) != 0 {
		t.Errorf("Search(blank) = %v, %v, after %d queries", rs, err, len(p.queries))
	}
}

func TestEngineErrors(t *testing.T) {
	boom := errors.New("boom")
	if _, err := NewEngine(0, &fakeProvider{err: boom}).Search(context.Background(), "a"); !errors.Is(err, boom) {
		t.Errorf("err = %v, want boom", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewEngine(0, &fakeProvider{}).Search(ctx, "a"); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestCompare(t *testing.T) {
	rs := []Result{
		{ID: "6", Kind: KindFile, Title: "b", Rank: 1},
		{ID: "5", Kind: KindFile, Title: "a", Rank: 1},
		{ID: "4", Kind: KindFile, Title: "a", Rank: 0, Depth: 1},
		{ID: "3", Kind: KindFile, Title: "abc", Rank: 0, Depth: 0},
		{ID: "2", Kind: KindFolder, Title: "abc", Rank: 0},
		{ID: "1", Kind: KindApp, Title: "abcd", Rank: 0},
	}
	Sort(rs)
	if want := []string{"1", "2", "3", "4", "5", "6"}; !slices.Equal(ids(rs), want) {
		t.Errorf("Sort = %q, want %q", ids(rs), want)
	}
}
