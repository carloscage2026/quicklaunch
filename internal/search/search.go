// Package search turns what the user types into the panel's results: it
// asks the providers (installed apps, the file index), merges what they
// find and ranks it. It knows nothing of MyGo, so it runs in plain tests.
package search

import (
	"cmp"
	"context"
	"slices"
	"strings"
)

// Kind is what a result is.
type Kind uint8

// The kinds of results. Among results that match equally well, apps come
// before folders, and folders before files.
const (
	KindApp Kind = iota + 1
	KindFolder
	KindFile
)

// Result is a row of the panel.
type Result struct {
	// ID is unique among the results and stable from query to query: the
	// list keeps a row, and the choice, by it.
	ID   string
	Kind Kind
	// Title is what the row shows first, and Detail where the result is,
	// as an app's folder or a file's directory.
	Title  string
	Detail string
	// Path is what actions act on and icons are drawn for: an app's
	// bundle on macOS (shell:AppsFolder\<ID> on Windows), a file's path.
	Path string
	// AppID is the installed app's ID, for KindApp.
	AppID string
	// Rank is how well Title matches, lower being better: providers set
	// it, as the match package grades a name.
	Rank int
	// Depth is how many directories down the result is, for ties: a file
	// near the top of the disk before one deep inside it.
	Depth int
}

// Query is what the user typed, as the providers get it.
type Query struct {
	Text string
	// Limit is how many results the panel shows: a provider need not
	// return more.
	Limit int
}

// Provider finds the results of a query among what it knows. Search runs
// on a goroutine of its own, as the panel types, and must stop soon once
// ctx is done.
type Provider interface {
	Search(ctx context.Context, q Query) ([]Result, error)
}

// Engine asks its providers and merges what they find, best first.
type Engine struct {
	providers []Provider
	limit     int
}

// DefaultLimit is how many results the panel shows.
const DefaultLimit = 50

// NewEngine returns an engine of providers that returns at most limit
// results, DefaultLimit when limit is not positive.
func NewEngine(limit int, providers ...Provider) *Engine {
	if limit <= 0 {
		limit = DefaultLimit
	}
	return &Engine{providers: providers, limit: limit}
}

// Search returns the results of text, best first. An empty query, or one
// of spaces alone, has none. It returns ctx's error once ctx is done.
func (e *Engine) Search(ctx context.Context, text string) ([]Result, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	q := Query{Text: text, Limit: e.limit}
	var all []Result
	seenID := map[string]bool{}
	seenPath := map[string]bool{}
	for _, p := range e.providers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		found, err := p.Search(ctx, q)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, err
		}
		for _, r := range found {
			// An app the file index finds too, as a bundle under a root,
			// shows once, as the app: the providers before win.
			if seenID[r.ID] || r.Path != "" && seenPath[r.Path] {
				continue
			}
			seenID[r.ID] = true
			if r.Path != "" {
				seenPath[r.Path] = true
			}
			all = append(all, r)
		}
	}
	Sort(all)
	if len(all) > e.limit {
		all = all[:e.limit]
	}
	return all, nil
}

// Sort orders results best first: by rank; then apps before folders before
// files; then shorter titles, then shallower paths; then by title and ID,
// so equal results always come in the same order.
func Sort(results []Result) {
	slices.SortStableFunc(results, Compare)
}

// Compare orders two results as Sort does.
func Compare(a, b Result) int {
	return cmp.Or(
		cmp.Compare(a.Rank, b.Rank),
		cmp.Compare(a.Kind, b.Kind),
		cmp.Compare(len([]rune(a.Title)), len([]rune(b.Title))),
		cmp.Compare(a.Depth, b.Depth),
		strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)),
		strings.Compare(a.ID, b.ID),
	)
}
