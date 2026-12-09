// Package files searches the files and folders of the index.
package files

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/carloscage2026/quicklaunch/internal/index"
	"github.com/carloscage2026/quicklaunch/internal/match"
	"github.com/carloscage2026/quicklaunch/internal/search"
)

// Searcher finds files and folders, as *index.Index does.
type Searcher interface {
	Search(ctx context.Context, q *match.Query, limit int) ([]index.Hit, error)
}

// Provider searches an index.
type Provider struct {
	index Searcher
	// home is the user's home folder, which details shorten to "~".
	home string
}

// New returns a provider of the files and folders of idx.
func New(idx Searcher, home string) *Provider {
	return &Provider{index: idx, home: filepath.Clean(home)}
}

// Search returns the files and folders whose names match the query.
func (p *Provider) Search(ctx context.Context, q search.Query) ([]search.Result, error) {
	mq := match.NewQuery(q.Text)
	if mq.Empty() {
		return nil, nil
	}
	hits, err := p.index.Search(ctx, &mq, max(q.Limit, 1))
	if err != nil {
		return nil, err
	}
	results := make([]search.Result, 0, len(hits))
	for _, h := range hits {
		kind := search.KindFile
		if h.Dir {
			kind = search.KindFolder
		}
		results = append(results, search.Result{
			ID:     "path:" + h.Path,
			Kind:   kind,
			Title:  h.Name,
			Detail: Shorten(filepath.Dir(h.Path), p.home),
			Path:   h.Path,
			Rank:   h.Level.Rank(),
			Depth:  h.Depth,
		})
	}
	return results, nil
}

// Shorten writes a folder for a row: under the home folder as "~/…".
func Shorten(dir, home string) string {
	if home == "" || home == "." {
		return dir
	}
	if dir == home {
		return "~"
	}
	sep := string(filepath.Separator)
	if rest, ok := strings.CutPrefix(dir, strings.TrimSuffix(home, sep)+sep); ok {
		return "~" + sep + rest
	}
	return dir
}
