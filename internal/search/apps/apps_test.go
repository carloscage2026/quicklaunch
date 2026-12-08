package apps

import (
	"context"
	"testing"

	"github.com/carloscage2026/quicklaunch/internal/search"
)

var testApps = []App{
	{Name: "Safari", ID: "com.apple.Safari", Path: "/Applications/Safari.app"},
	{Name: "Visual Studio Code", ID: "com.microsoft.VSCode", Path: "/Applications/Visual Studio Code.app"},
	{Name: "Calculator", ID: "com.apple.calculator", Path: "/System/Applications/Calculator.app"},
	{Name: "Activity Monitor", ID: "com.apple.ActivityMonitor", Path: "/System/Applications/Utilities/Activity Monitor.app"},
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
	if rs, err := p.Search(context.Background(), search.Query{Text: "saf"}); err != nil || len(rs) != 0 {
		t.Fatalf("Search before Set = %v, %v", rs, err)
	}
	p.Set(testApps)
	if p.Len() != 4 {
		t.Fatalf("Len = %d, want 4", p.Len())
	}

	rs, err := p.Search(context.Background(), search.Query{Text: "SAF"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 {
		t.Fatalf("Search(SAF) = %q", titles(rs))
	}
	want := search.Result{ID: "app:com.apple.Safari", Kind: search.KindApp, Title: "Safari", Detail: "Applications",
		Path: "/Applications/Safari.app", AppID: "com.apple.Safari", Rank: 0}
	if rs[0] != want {
		t.Errorf("Search(SAF)[0] = %+v, want %+v", rs[0], want)
	}

	rs, _ = p.Search(context.Background(), search.Query{Text: "vsc"})
	if len(rs) != 1 || rs[0].Title != "Visual Studio Code" || rs[0].Rank != 3 {
		t.Errorf("Search(vsc) = %+v", rs)
	}
	rs, _ = p.Search(context.Background(), search.Query{Text: "mon"})
	if len(rs) != 1 || rs[0].Title != "Activity Monitor" || rs[0].Rank != 1 || rs[0].Detail != "System/Utilities" {
		t.Errorf("Search(mon) = %+v", rs)
	}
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

func TestRank(t *testing.T) {
	for _, tc := range []struct {
		name, q string
		want    int
	}{
		{"safari", "saf", 0},
		{"activity monitor", "mon", 1},
		{"x-code", "code", 1},
		{"calculator", "cul", 2},
		{"visual studio code", "vsc", 3},
		{"safari", "xyz", -1},
		{"safari", "", 0},
	} {
		if got := rank(tc.name, tc.q); got != tc.want {
			t.Errorf("rank(%q, %q) = %d, want %d", tc.name, tc.q, got, tc.want)
		}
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
