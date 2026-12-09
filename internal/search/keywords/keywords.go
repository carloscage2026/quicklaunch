// Package keywords searches with the keywords the user set: "gg mygo"
// searches Google for mygo, and a keyword of a command opens a folder or
// runs a program. A query that found nothing is searched on the web with
// the first web search.
package keywords

import (
	"context"
	"net/url"
	"strings"
	"sync/atomic"

	"github.com/carloscage2026/quicklaunch/internal/commands"
	"github.com/carloscage2026/quicklaunch/internal/search"
)

// Provider is the search.Provider, Claimer and Fallback of the keywords.
// It is safe for concurrent use: Set may run while searches do.
type Provider struct {
	cmds atomic.Pointer[[]commands.Command]
}

// New returns a provider of cmds.
func New(cmds []commands.Command) *Provider {
	p := &Provider{}
	p.Set(cmds)
	return p
}

// Set replaces the commands.
func (p *Provider) Set(cmds []commands.Command) {
	cp := make([]commands.Command, len(cmds))
	for i, c := range cmds {
		cp[i] = c.Clone()
	}
	p.cmds.Store(&cp)
}

// Commands returns the commands.
func (p *Provider) Commands() []commands.Command {
	return *p.cmds.Load()
}

// Claim takes a query that starts with a keyword and a space: the command
// of the keyword, with the rest of the query, is all the panel shows.
func (p *Provider) Claim(q search.Query) ([]search.Result, bool) {
	c, query, ok := commands.Match(p.Commands(), q.Text)
	if !ok {
		return nil, false
	}
	r, ok := result(c, query)
	if !ok {
		return nil, true // a broken command shows nothing rather than files
	}
	return []search.Result{r}, true
}

// Search returns the command whose keyword is the whole query, as "ql", on
// top of what the other providers find: the user may mean either.
func (p *Provider) Search(_ context.Context, q search.Query) ([]search.Result, error) {
	c, ok := commands.Find(p.Commands(), strings.TrimSpace(q.Text))
	if !ok {
		return nil, nil
	}
	r, ok := result(c, "")
	if !ok {
		return nil, nil
	}
	r.Rank = -1 // above a file of the same name
	return []search.Result{r}, nil
}

// Fallback searches the web for what was typed with the first web search,
// when nothing else matched.
func (p *Provider) Fallback(q search.Query) []search.Result {
	c, ok := commands.FirstURL(p.Commands())
	if !ok {
		return nil
	}
	r, ok := result(c, strings.TrimSpace(q.Text))
	if !ok {
		return nil
	}
	r.ID = "web:fallback"
	return []search.Result{r}
}

// result is the row of command c for query.
func result(c commands.Command, query string) (search.Result, bool) {
	name := c.Name
	if name == "" {
		name = c.Keyword
	}
	r := search.Result{Title: name, Keyword: c.Keyword, Query: query}
	switch c.Kind {
	case commands.URL:
		u, err := c.URL(query)
		if err != nil {
			return search.Result{}, false
		}
		r.ID, r.Kind, r.URL = "web:"+strings.ToLower(c.Keyword), search.KindWeb, u
		if parsed, err := url.Parse(u); err == nil && parsed.Host != "" {
			r.Detail = parsed.Host
		}
	case commands.Open:
		r.ID, r.Kind, r.Path, r.Detail = "cmd:"+strings.ToLower(c.Keyword), search.KindCommand, c.Target, c.Target
	case commands.Run:
		r.ID, r.Kind, r.Detail = "cmd:"+strings.ToLower(c.Keyword), search.KindCommand, strings.Join(append([]string{c.Target}, c.Args...), " ")
	default:
		return search.Result{}, false
	}
	return r, true
}
