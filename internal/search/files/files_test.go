package files

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/carloscage2026/quicklaunch/internal/index"
	"github.com/carloscage2026/quicklaunch/internal/match"
	"github.com/carloscage2026/quicklaunch/internal/search"
)

type fakeIndex struct {
	hits  []index.Hit
	err   error
	limit int
}

func (f *fakeIndex) Search(_ context.Context, _ *match.Query, limit int) ([]index.Hit, error) {
	f.limit = limit
	return f.hits, f.err
}

func TestProviderSearch(t *testing.T) {
	home := filepath.Join(string(filepath.Separator)+"home", "ada")
	docs := filepath.Join(home, "Documents")
	idx := &fakeIndex{hits: []index.Hit{
		{Path: docs, Name: "Documents", Dir: true, Level: match.Prefix, Depth: 0},
		{Path: filepath.Join(docs, "report.pdf"), Name: "report.pdf", Level: match.Substring, Depth: 1},
	}}
	p := New(idx, home)
	rs, err := p.Search(context.Background(), search.Query{Text: "doc", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	want := []search.Result{
		{ID: "path:" + docs, Kind: search.KindFolder, Title: "Documents", Detail: "~", Path: docs, Rank: match.Prefix.Rank()},
		{ID: "path:" + filepath.Join(docs, "report.pdf"), Kind: search.KindFile, Title: "report.pdf",
			Detail: "~" + string(filepath.Separator) + "Documents", Path: filepath.Join(docs, "report.pdf"), Rank: match.Substring.Rank(), Depth: 1},
	}
	if len(rs) != len(want) {
		t.Fatalf("Search = %+v", rs)
	}
	for i := range want {
		if rs[i] != want[i] {
			t.Errorf("result %d = %+v, want %+v", i, rs[i], want[i])
		}
	}
	if idx.limit != 20 {
		t.Errorf("asked the index for %d, want the query's limit", idx.limit)
	}

	if rs, err := p.Search(context.Background(), search.Query{Text: "  "}); err != nil || rs != nil {
		t.Errorf("blank query = %v, %v", rs, err)
	}
	idx.err = errors.New("boom")
	if _, err := p.Search(context.Background(), search.Query{Text: "x"}); !errors.Is(err, idx.err) {
		t.Errorf("err = %v", err)
	}
}

func TestShorten(t *testing.T) {
	sep := string(filepath.Separator)
	home := sep + filepath.Join("home", "ada")
	for _, tc := range []struct{ dir, want string }{
		{home, "~"},
		{filepath.Join(home, "Documents"), "~" + sep + "Documents"},
		{sep + filepath.Join("home", "adam", "x"), sep + filepath.Join("home", "adam", "x")},
		{sep + "srv", sep + "srv"},
	} {
		if got := Shorten(tc.dir, home); got != tc.want {
			t.Errorf("Shorten(%q) = %q, want %q", tc.dir, got, tc.want)
		}
	}
	if got := Shorten("/x", ""); got != "/x" {
		t.Errorf("Shorten without a home = %q", got)
	}
}
