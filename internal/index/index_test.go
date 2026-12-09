package index

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/carloscage2026/quicklaunch/internal/match"
)

// makeTree creates files (paths ending without a slash) and folders (ending
// with one) under dir.
func makeTree(t *testing.T, dir string, paths ...string) {
	t.Helper()
	for _, p := range paths {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if strings.HasSuffix(p, "/") {
			if err := os.MkdirAll(full, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// scanned configures an index of roots and waits for its scan.
func scanned(t *testing.T, opts Options) *Index {
	t.Helper()
	x := New(Config{GOOS: runtime.GOOS})
	t.Cleanup(x.Close)
	x.Configure(opts)
	settle(t, x)
	return x
}

// settle waits for the index to have nothing left to do.
func settle(t *testing.T, x *Index) {
	t.Helper()
	if err := x.Settle(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func find(t *testing.T, x *Index, query string, limit int) []Hit {
	t.Helper()
	q := match.NewQuery(query)
	hits, err := x.Search(context.Background(), &q, limit)
	if err != nil {
		t.Fatal(err)
	}
	return hits
}

// rel returns the hits' paths relative to root, with slashes.
func rel(t *testing.T, root string, hits []Hit) []string {
	t.Helper()
	var out []string
	for _, h := range hits {
		r, err := filepath.Rel(root, h.Path)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, filepath.ToSlash(r))
	}
	return out
}

func TestScanAndSearch(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root,
		"Documents/report.docx",
		"Documents/Reports/2026 annual report.pdf",
		"Documents/notes.txt",
		"Desktop/报告.txt",
		"Desktop/TableView.swift",
		"Projects/app/main.go",
		"Projects/app/node_modules/left-pad/index.js",
		"Projects/app/.git/HEAD",
		".hidden/secret.txt",
		".bashrc",
		"Library/Caches/report.cache",
		"empty/",
	)
	x := scanned(t, Options{
		Roots:        []string{root},
		Exclude:      []string{filepath.Join(root, "Library")},
		ExcludeNames: DefaultExcludeNames,
	})
	st := x.Status()
	if st.Scanning || st.Entries == 0 || st.Found == 0 {
		t.Errorf("status after the scan = %+v", st)
	}

	got := rel(t, root, find(t, x, "report", 10))
	want := []string{"Documents/Reports", "Documents/report.docx", "Documents/Reports/2026 annual report.pdf"}
	if !slices.Equal(got, want) {
		t.Errorf("Search(report) = %q, want %q", got, want)
	}
	if got := rel(t, root, find(t, x, "bg", 10)); !slices.Equal(got, []string{"Desktop/报告.txt"}) {
		t.Errorf("Search(bg) = %q, want the pinyin match", got)
	}
	if got := rel(t, root, find(t, x, "view", 10)); !slices.Equal(got, []string{"Desktop/TableView.swift"}) {
		t.Errorf("Search(view) = %q", got)
	}
	if got := rel(t, root, find(t, x, "empty", 10)); !slices.Equal(got, []string{"empty"}) {
		t.Errorf("Search(empty) = %q, want the empty folder", got)
	}
	for _, q := range []string{"left-pad", "index.js", "HEAD", "secret", "bashrc", "cache"} {
		if hits := find(t, x, q, 10); len(hits) != 0 {
			t.Errorf("Search(%q) found what is left out: %q", q, rel(t, root, hits))
		}
	}
	hits := find(t, x, "notes", 1)
	if len(hits) != 1 || hits[0].Name != "notes.txt" || hits[0].Dir || hits[0].Depth != 1 || hits[0].Level != match.Prefix {
		t.Errorf("Search(notes) = %+v", hits)
	}
	if hits := find(t, x, "", 10); hits != nil {
		t.Errorf("an empty query found %d entries", len(hits))
	}
}

func TestRebuild(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, "a/one.txt")
	x := scanned(t, Options{Roots: []string{root}})
	makeTree(t, root, "a/two.txt")
	x.Rebuild()
	settle(t, x)
	if got := rel(t, root, find(t, x, "two", 5)); !slices.Equal(got, []string{"a/two.txt"}) {
		t.Errorf("after Rebuild: %q", got)
	}
}

func TestHiddenOption(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, ".config/settings.json", "visible.txt")
	x := scanned(t, Options{Roots: []string{root}, Hidden: true})
	if got := rel(t, root, find(t, x, "settings", 10)); !slices.Equal(got, []string{".config/settings.json"}) {
		t.Errorf("with Hidden: %q", got)
	}
}

// TestClosedFolders checks that a folder the system guards is indexed by
// name and never opened, nor is a root that is one.
func TestClosedFolders(t *testing.T) {
	root := t.TempDir()
	other := t.TempDir()
	makeTree(t, root, "Documents/private.txt", "Pictures/photo.jpg")
	makeTree(t, other, "drive.txt")
	x := scanned(t, Options{Roots: []string{root, other}, Closed: []string{filepath.Join(root, "Documents"), other}})
	if got := rel(t, root, find(t, x, "documents", 10)); !slices.Equal(got, []string{"Documents"}) {
		t.Errorf("Search(documents) = %q, want the folder by name", got)
	}
	if hits := find(t, x, "private", 10); len(hits) != 0 {
		t.Errorf("looked into a closed folder: %q", rel(t, root, hits))
	}
	if hits := find(t, x, "drive", 10); len(hits) != 0 {
		t.Errorf("scanned a closed root: %+v", hits)
	}
	if len(find(t, x, "photo", 10)) != 1 {
		t.Error("an open folder beside the closed one was not scanned")
	}
}

func TestSymlinksAreNotFollowed(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	makeTree(t, outside, "elsewhere/far.txt")
	makeTree(t, root, "real/near.txt")
	if err := os.Symlink(filepath.Join(outside, "elsewhere"), filepath.Join(root, "link")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if err := os.Symlink(root, filepath.Join(root, "real", "loop")); err != nil {
		t.Fatal(err)
	}
	x := scanned(t, Options{Roots: []string{root}})
	if hits := find(t, x, "far", 10); len(hits) != 0 {
		t.Errorf("followed a link out of the root: %q", rel(t, root, hits))
	}
	if hits := find(t, x, "loop", 10); len(hits) != 0 {
		t.Errorf("indexed a link: %q", rel(t, root, hits))
	}
	if got := rel(t, root, find(t, x, "near", 10)); !slices.Equal(got, []string{"real/near.txt"}) {
		t.Errorf("Search(near) = %q", got)
	}
}

func TestPackagesAreFiles(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("bundles are folders that only macOS shows as files")
	}
	root := t.TempDir()
	makeTree(t, root, "Tools/Editor.app/Contents/Info.plist", "Photos.photoslibrary/database/x.db")
	x := scanned(t, Options{Roots: []string{root}})
	hits := find(t, x, "editor", 10)
	if len(hits) != 1 || hits[0].Dir {
		t.Errorf("Search(editor) = %+v, want the bundle as a file", hits)
	}
	if hits := find(t, x, "info", 10); len(hits) != 0 {
		t.Errorf("looked into a bundle: %q", rel(t, root, hits))
	}
}

func TestConfigureReplacesRoots(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	makeTree(t, a, "alpha.txt")
	makeTree(t, b, "beta.txt")
	var changes atomic.Int64
	x := New(Config{GOOS: runtime.GOOS, OnChange: func() { changes.Add(1) }})
	t.Cleanup(x.Close)
	x.Configure(Options{Roots: []string{a, b}})
	settle(t, x)
	if len(find(t, x, "alpha", 5)) != 1 || len(find(t, x, "beta", 5)) != 1 {
		t.Fatal("both roots are not searchable")
	}
	x.Configure(Options{Roots: []string{b}})
	if hits := find(t, x, "alpha", 5); len(hits) != 0 {
		t.Errorf("a root no longer covered is still searched: %+v", hits)
	}
	settle(t, x)
	if len(find(t, x, "beta", 5)) != 1 {
		t.Error("the remaining root is not searchable")
	}
	if changes.Load() == 0 {
		t.Error("onChange was never called")
	}
}

func TestExcludedRootAndNestedRoots(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, "a/one.txt", "a/b/two.txt")
	x := scanned(t, Options{
		Roots:   []string{root, filepath.Join(root, "a"), filepath.Join(root, "a", "b")},
		Exclude: []string{filepath.Join(root, "a", "b")},
	})
	if got := rel(t, root, find(t, x, "one", 5)); !slices.Equal(got, []string{"a/one.txt"}) {
		t.Errorf("Search(one) = %q, want it once", got)
	}
	if hits := find(t, x, "two", 5); len(hits) != 0 {
		t.Errorf("an excluded folder was indexed: %q", rel(t, root, hits))
	}
}

func TestSearchCanceled(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, "a.txt")
	x := scanned(t, Options{Roots: []string{root}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	q := match.NewQuery("a")
	if _, err := x.Search(ctx, &q, 5); !errors.Is(err, context.Canceled) {
		t.Errorf("Search with a canceled context: %v", err)
	}
}

func TestScanCanceled(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, "a/b/c/d.txt")
	f := newFilter(Options{}, runtime.GOOS)
	var seen atomic.Int64
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := newScanner(f, runtime.GOOS, 2, &seen).scan(ctx, root, "root"); !errors.Is(err, context.Canceled) {
		t.Errorf("scan with a canceled context: %v", err)
	}
}

func TestUnreadableFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permissions are ACLs on Windows")
	}
	root := t.TempDir()
	makeTree(t, root, "locked/inside.txt", "open.txt")
	locked := filepath.Join(root, "locked")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	x := scanned(t, Options{Roots: []string{root}})
	if got := rel(t, root, find(t, x, "locked", 5)); !slices.Equal(got, []string{"locked"}) {
		t.Errorf("Search(locked) = %q, want the folder's name alone", got)
	}
	if len(find(t, x, "open", 5)) != 1 {
		t.Error("the scan stopped at an unreadable folder")
	}
}

func TestLimitAndOrder(t *testing.T) {
	root := t.TempDir()
	var paths []string
	for i := range 300 {
		paths = append(paths, filepath.ToSlash(filepath.Join("d"+string(rune('a'+i%26)), "file"+strings.Repeat("x", i%7)+".txt")))
	}
	makeTree(t, root, paths...)
	x := scanned(t, Options{Roots: []string{root}})
	all := find(t, x, "file", 1000)
	ten := find(t, x, "file", 10)
	if len(ten) != 10 {
		t.Fatalf("limit 10 gave %d", len(ten))
	}
	for i := range ten {
		if ten[i].Path != all[i].Path {
			t.Fatalf("the best 10 differ from the start of all: %q vs %q", ten[i].Path, all[i].Path)
		}
	}
	for i := 1; i < len(all); i++ {
		a, b := all[i-1], all[i]
		ra, rb := a.Level.Rank(), b.Level.Rank()
		if ra > rb || ra == rb && a.Dir == b.Dir && (a.Depth > b.Depth || a.Depth == b.Depth && len([]rune(a.Name)) > len([]rune(b.Name))) {
			t.Fatalf("results out of order at %d: %+v before %+v", i, a, b)
		}
	}
}

func TestDefaultExcludes(t *testing.T) {
	env := func(k string) string {
		return map[string]string{"SystemRoot": `C:\Windows`, "ProgramData": `C:\ProgramData`}[k]
	}
	win := DefaultExcludes("windows", `C:\Users\ada`, env)
	if want := []string{`C:\Windows`, `C:\ProgramData`, `C:\Users\ada\AppData`}; !slices.Equal(win, want) {
		t.Errorf("Windows excludes %q, want %q", win, want)
	}
	for _, p := range win {
		if strings.Contains(strings.ToLower(p), "program files") {
			t.Errorf("Program Files is excluded by default: %q", p)
		}
	}
	mac := DefaultExcludes("darwin", "/Users/ada", env)
	if !slices.Contains(mac, "/Users/ada/Library") || !slices.Contains(mac, "/Users/ada/.Trash") {
		t.Errorf("macOS excludes %q", mac)
	}
}

func TestWindowsFilter(t *testing.T) {
	f := newFilter(Options{Exclude: []string{`C:\Windows`, `C:\Users\ada\AppData`}, ExcludeNames: DefaultExcludeNames}, "windows")
	for _, tc := range []struct {
		path, name string
		top        bool
		skip       bool
	}{
		{`C:\Windows`, "Windows", true, true},
		{`C:\WINDOWS`, "WINDOWS", true, true}, // without case
		{`C:\$Recycle.Bin`, "$Recycle.Bin", true, true},
		{`D:\System Volume Information`, "System Volume Information", true, true},
		{`C:\Program Files`, "Program Files", true, false},
		{`C:\Program Files (x86)`, "Program Files (x86)", true, false},
		{`C:\Users\ada\AppData`, "AppData", false, true},
		{`C:\Users\ada\Documents`, "Documents", false, false},
		{`C:\code\Node_Modules`, "Node_Modules", false, true},
		{`C:\Data\$Recycle.Bin`, "$Recycle.Bin", false, false}, // only at the top of a drive
	} {
		if got := f.skipDir(tc.path, tc.name, tc.top); got != tc.skip {
			t.Errorf("skipDir(%q) = %v, want %v", tc.path, got, tc.skip)
		}
	}
}

func TestFixedDrives(t *testing.T) {
	types := map[string]uint32{`C:\`: driveFixed, `D:\`: 2 /* removable */, `E:\`: driveFixed, `Z:\`: 4 /* remote */}
	mask := uint32(1<<2 | 1<<3 | 1<<4 | 1<<25)
	got := fixedDrives(mask, func(root string) uint32 { return types[root] })
	if want := []string{`C:\`, `E:\`}; !slices.Equal(got, want) {
		t.Errorf("fixedDrives = %q, want %q", got, want)
	}
}

func TestVolumeRoots(t *testing.T) {
	vols := []volume{
		{path: "/Volumes/Macintosh HD", local: true, boot: true},
		{path: "/Volumes/External", local: true},
		{path: "/Volumes/Share", local: false},
		{path: "/Volumes/Installer", local: true, readOnly: true},
		{path: "/Volumes/Backup", local: true, backup: true},
		{path: "/Volumes/com.apple.TimeMachine.localsnapshots", local: true},
		{path: "/Volumes/Recovery", local: true, hidden: true},
	}
	if got := volumeRoots(vols); !slices.Equal(got, []string{"/Volumes/External"}) {
		t.Errorf("volumeRoots = %q", got)
	}
}

func TestCleanRoots(t *testing.T) {
	sep := string(filepath.Separator)
	a := filepath.Join(sep+"home", "ada")
	got := cleanRoots([]string{a, a + sep, filepath.Join(a, "docs"), "", filepath.Join(sep+"srv", "x")}, false)
	if want := []string{a, filepath.Join(sep+"srv", "x")}; !slices.Equal(got, want) {
		t.Errorf("cleanRoots = %q, want %q", got, want)
	}
	if got := cleanRoots([]string{`C:\Users`, `c:\users\ada`}, true); !slices.Equal(got, []string{`C:\Users`}) && runtime.GOOS == "windows" {
		t.Errorf("cleanRoots without case = %q", got)
	}
}

func TestTruncateName(t *testing.T) {
	long := strings.Repeat("é", 40000) // 80000 bytes
	got := truncateName(long)
	if len(got) > 1<<16-1 || !strings.HasPrefix(long, got) || !utf8Valid(got) {
		t.Errorf("truncateName kept %d bytes", len(got))
	}
	if truncateName("short") != "short" {
		t.Error("a short name changed")
	}
}

func utf8Valid(s string) bool { return strings.ToValidUTF8(s, "\uFFFD") == s }
