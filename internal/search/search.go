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
// before folders, and folders before files. A web search opens a page of
// a search engine, a command does what the user set a keyword to do, and
// a calculation is the value of the arithmetic typed.
const (
	KindApp Kind = iota + 1
	KindFolder
	KindFile
	KindWeb
	KindCommand
	KindCalc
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
	// Score is how often the user opened it lately, and Favorite whether
	// they keep it: the engine sets them from its Usage.
	Score    float64
	Favorite bool
	// URL is the address a web search opens, for KindWeb. Keyword and
	// Query are the keyword of a web search or a command and what the
	// user typed after it.
	URL            string
	Keyword, Query string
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

// Claimer is a provider that takes some queries for itself, as a keyword
// followed by a space ("gg mygo"): what it returns for them is all the
// panel shows.
type Claimer interface {
	Claim(q Query) ([]Result, bool)
}

// Fallback is a provider asked when no other found anything, as a web
// search of what was typed.
type Fallback interface {
	Fallback(q Query) []Result
}

// Usage is what the user did with results: how often they opened each
// lately, and which they keep as favorites.
type Usage interface {
	Score(id string) float64
	IsFavorite(id string) bool
}

// Engine asks its providers and merges what they find, best first.
type Engine struct {
	providers []Provider
	limit     int
	usage     Usage
	// empty returns what an empty query shows, nil for nothing.
	empty func() []Result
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

// SetUsage has the engine rank results the user opens often first among
// those that match as well, and mark their favorites.
func (e *Engine) SetUsage(u Usage) { e.usage = u }

// SetEmpty sets what an empty query shows, as the favorites and the
// results opened last.
func (e *Engine) SetEmpty(fn func() []Result) { e.empty = fn }

// Search returns the results of text, best first. An empty query, or one
// of spaces alone, has what SetEmpty gave, in its order. It returns ctx's
// error once ctx is done.
func (e *Engine) Search(ctx context.Context, text string) ([]Result, error) {
	if strings.TrimSpace(text) == "" {
		if e.empty == nil {
			return nil, nil
		}
		rs := e.empty()
		if len(rs) > e.limit {
			rs = rs[:e.limit]
		}
		return rs, nil
	}
	q := Query{Text: text, Limit: e.limit}
	for _, p := range e.providers {
		if c, ok := p.(Claimer); ok {
			if rs, ok := c.Claim(q); ok {
				if len(rs) > e.limit {
					rs = rs[:e.limit]
				}
				return rs, nil
			}
		}
	}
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
	if len(all) == 0 {
		for _, p := range e.providers {
			if f, ok := p.(Fallback); ok {
				all = append(all, f.Fallback(q)...)
			}
		}
	}
	if e.usage != nil {
		for i := range all {
			all[i].Score = e.usage.Score(all[i].ID)
			all[i].Favorite = e.usage.IsFavorite(all[i].ID)
		}
	}
	Sort(all)
	if len(all) > e.limit {
		all = all[:e.limit]
	}
	return all, nil
}

// Sort orders results best first: by rank; then those opened more often
// lately; then apps before folders before files; then shallower paths,
// then shorter titles; then by title and ID, so equal results always come
// in the same order.
func Sort(results []Result) {
	slices.SortStableFunc(results, Compare)
}

// Compare orders two results as Sort does.
func Compare(a, b Result) int {
	return cmp.Or(
		cmp.Compare(a.Rank, b.Rank),
		cmp.Compare(b.Score, a.Score),
		cmp.Compare(a.Kind, b.Kind),
		cmp.Compare(a.Depth, b.Depth),
		cmp.Compare(len([]rune(a.Title)), len([]rune(b.Title))),
		strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)),
		strings.Compare(a.ID, b.ID),
	)
}
