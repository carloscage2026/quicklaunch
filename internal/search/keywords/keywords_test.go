package keywords

import (
	"context"
	"testing"

	"github.com/carloscage2026/quicklaunch/internal/commands"
	"github.com/carloscage2026/quicklaunch/internal/search"
)

func provider() *Provider {
	return New(append(commands.Defaults(),
		commands.Command{Keyword: "ql", Name: "Quicklaunch", Kind: commands.Open, Target: "/Users/ada/Projects/Quicklaunch"},
		commands.Command{Keyword: "rg", Kind: commands.Run, Target: "rg", Args: []string{"{query}", "/Users/ada"}},
	))
}

func TestClaim(t *testing.T) {
	p := provider()
	rs, ok := p.Claim(search.Query{Text: "bd 天气"})
	if !ok || len(rs) != 1 {
		t.Fatalf("Claim(bd 天气) = %+v, %v", rs, ok)
	}
	want := search.Result{ID: "web:bd", Kind: search.KindWeb, Title: "百度", Detail: "www.baidu.com",
		URL: "https://www.baidu.com/s?wd=%E5%A4%A9%E6%B0%94", Keyword: "bd", Query: "天气"}
	if rs[0] != want {
		t.Errorf("Claim(bd 天气) = %+v, want %+v", rs[0], want)
	}
	rs, ok = p.Claim(search.Query{Text: "rg needle in hay"})
	if !ok || rs[0].Kind != search.KindCommand || rs[0].Query != "needle in hay" || rs[0].Title != "rg" || rs[0].Detail != "rg {query} /Users/ada" {
		t.Errorf("Claim(rg …) = %+v", rs)
	}
	if _, ok := p.Claim(search.Query{Text: "report"}); ok {
		t.Error("a query without a keyword was claimed")
	}
	if _, ok := p.Claim(search.Query{Text: "gg"}); ok {
		t.Error("a keyword without a space was claimed")
	}
}

func TestBareKeyword(t *testing.T) {
	p := provider()
	rs, err := p.Search(context.Background(), search.Query{Text: " ql "})
	if err != nil || len(rs) != 1 {
		t.Fatalf("Search(ql) = %+v, %v", rs, err)
	}
	if r := rs[0]; r.Kind != search.KindCommand || r.Path != "/Users/ada/Projects/Quicklaunch" || r.Rank != -1 || r.Title != "Quicklaunch" {
		t.Errorf("Search(ql) = %+v", r)
	}
	if rs, _ := p.Search(context.Background(), search.Query{Text: "qlx"}); len(rs) != 0 {
		t.Errorf("Search(qlx) = %+v", rs)
	}
}

func TestFallback(t *testing.T) {
	p := provider()
	rs := p.Fallback(search.Query{Text: "zzz report"})
	if len(rs) != 1 || rs[0].ID != "web:fallback" || rs[0].URL != "https://www.google.com/search?q=zzz+report" || rs[0].Title != "Google" {
		t.Errorf("Fallback = %+v", rs)
	}
	none := New([]commands.Command{{Keyword: "ql", Kind: commands.Open, Target: "/x"}})
	if rs := none.Fallback(search.Query{Text: "x"}); rs != nil {
		t.Errorf("Fallback without a web search = %+v", rs)
	}
}

func TestBrokenCommandClaimsNothingToShow(t *testing.T) {
	p := New([]commands.Command{{Keyword: "x", Kind: commands.URL, Target: "javascript:{query}"}})
	rs, ok := p.Claim(search.Query{Text: "x alert"})
	if !ok || len(rs) != 0 {
		t.Errorf("a broken web search: %+v, %v", rs, ok)
	}
}

func TestSetCopies(t *testing.T) {
	cmds := []commands.Command{{Keyword: "rg", Kind: commands.Run, Target: "rg", Args: []string{"{query}"}}}
	p := New(cmds)
	cmds[0].Args[0] = "changed"
	if p.Commands()[0].Args[0] != "{query}" {
		t.Error("Set kept the caller's slice")
	}
}
