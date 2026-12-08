package apps

import (
	"context"
	"slices"
	"testing"

	"github.com/carloscage2026/quicklaunch/internal/match"
	"github.com/carloscage2026/quicklaunch/internal/search"
)

var testApps = []App{
	{Name: "Safari", ID: "com.apple.Safari", Path: "/Applications/Safari.app"},
	{Name: "Visual Studio Code", ID: "com.microsoft.VSCode", Path: "/Applications/Visual Studio Code.app"},
	{Name: "Calculator", ID: "com.apple.calculator", Path: "/System/Applications/Calculator.app"},
	{Name: "Activity Monitor", ID: "com.apple.ActivityMonitor", Path: "/System/Applications/Utilities/Activity Monitor.app"},
	{Name: "微信", ID: "com.tencent.xinWeChat", Path: "/Applications/WeChat.app"},
	{Name: "QQ音乐", ID: "com.tencent.QQMusicMac", Path: "/Applications/QQMusic.app"},
	{Name: "企业微信", ID: "com.tencent.WeWorkMac", Path: "/Applications/企业微信.app"},
}

func search1(t *testing.T, p *Provider, query string) []search.Result {
	t.Helper()
	rs, err := p.Search(context.Background(), search.Query{Text: query})
	if err != nil {
		t.Fatal(err)
	}
	search.Sort(rs)
	return rs
}

func titles(rs []search.Result) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Title)
	}
	return out
}

func TestProviderSearch(t *testing.T) {
	p := New("darwin", "/Users/ada")
	if p.Len() != 0 {
		t.Fatalf("Len before Set = %d", p.Len())
	}
	if rs := search1(t, p, "saf"); len(rs) != 0 {
		t.Fatalf("Search before Set = %v", rs)
	}
	p.Set(testApps)
	if p.Len() != len(testApps) {
		t.Fatalf("Len = %d, want %d", p.Len(), len(testApps))
	}

	rs := search1(t, p, "SAF")
	want := search.Result{ID: "app:com.apple.Safari", Kind: search.KindApp, Title: "Safari", Detail: "Applications",
		Path: "/Applications/Safari.app", AppID: "com.apple.Safari", Rank: int(match.Prefix)}
	if len(rs) == 0 || rs[0] != want {
		t.Fatalf("Search(SAF) = %+v, want %+v first", rs, want)
	}

	for _, tc := range []struct {
		query string
		first string
		level match.Level
	}{
		{"vsc", "Visual Studio Code", match.Subsequence},
		{"code", "Visual Studio Code", match.WordStart},
		{"mon", "Activity Monitor", match.WordStart},
		{"wx", "微信", match.PinyinPrefix},
		{"weixin", "微信", match.PinyinPrefix},
		{"qqyy", "QQ音乐", match.PinyinPrefix},
		{"微信", "微信", match.Exact},
	} {
		rs := search1(t, p, tc.query)
		if len(rs) == 0 || rs[0].Title != tc.first || rs[0].Rank != int(tc.level) {
			t.Errorf("Search(%q) = %q (first rank %v), want %q first at %v", tc.query, titles(rs), rankOf(rs), tc.first, tc.level)
		}
	}
	// 企业微信 matches wx too, by initials further in: after 微信.
	if got := titles(search1(t, p, "wx")); !slices.Equal(got, []string{"微信", "企业微信"}) {
		t.Errorf("Search(wx) = %q", got)
	}
	if rs := search1(t, p, "  "); len(rs) != 0 {
		t.Errorf("Search(blank) = %q", titles(rs))
	}
}

func rankOf(rs []search.Result) any {
	if len(rs) == 0 {
		return nil
	}
	return match.Level(rs[0].Rank)
}

func TestProviderSearchCanceled(t *testing.T) {
	p := New("darwin", "")
	p.Set(testApps)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Search(ctx, search.Query{Text: "a"}); err != context.Canceled {
		t.Errorf("Search with a canceled context: %v", err)
	}
}

func TestWhere(t *testing.T) {
	for _, tc := range []struct {
		app  App
		goos string
		want string
	}{
		{App{Path: "/Applications/Safari.app"}, "darwin", "Applications"},
		{App{Path: "/Users/ada/Applications/Tool.app"}, "darwin", "~/Applications"},
		{App{Path: "/Users/adam/Applications/Tool.app"}, "darwin", "Users/adam/Applications"},
		{App{Path: "/System/Applications/Utilities/Terminal.app"}, "darwin", "System/Utilities"},
		{App{Path: "/System/Library/CoreServices/Finder.app"}, "darwin", "System"},
		{App{Path: "/System/Library/CoreServices/Applications/Wireless Diagnostics.app"}, "darwin", "System"},
		{App{ID: `{6D809377-6AF0-444B-8957-A3773F02200E}\Microsoft VS Code\Code.exe`}, "windows", "Code.exe"},
		{App{ID: "Microsoft.WindowsCalculator_8wekyb3d8bbwe!App"}, "windows", "App"},
		{App{ID: "org.gnome.Nautilus.desktop"}, "linux", "org.gnome.Nautilus"},
	} {
		if got := Where(tc.app, tc.goos, "/Users/ada"); got != tc.want {
			t.Errorf("Where(%+v, %s) = %q, want %q", tc.app, tc.goos, got, tc.want)
		}
	}
}
