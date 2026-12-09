package index

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"
)

// fakeWatcher records the watches the index starts, and sends the hints a
// test gives it.
type fakeWatcher struct {
	mu      sync.Mutex
	watches map[string]*fakeWatch
	started chan string
	err     error // what Watch fails with, when set
}

type fakeWatch struct {
	hint   func([]string)
	ignore func(string) bool
	ctx    context.Context
	fail   chan error // ends the watch on its own
}

func newFakeWatcher() *fakeWatcher {
	return &fakeWatcher{watches: map[string]*fakeWatch{}, started: make(chan string, 16)}
}

func (f *fakeWatcher) Watch(ctx context.Context, dir string, _ bool, ignore func(string) bool, hint func([]string)) error {
	if f.err != nil {
		return f.err
	}
	w := &fakeWatch{hint: hint, ignore: ignore, ctx: ctx, fail: make(chan error, 1)}
	f.mu.Lock()
	f.watches[dir] = w
	f.mu.Unlock()
	f.started <- dir
	select {
	case <-ctx.Done():
		return nil
	case err := <-w.fail:
		return err
	}
}

func (f *fakeWatcher) watch(t *testing.T, dir string) *fakeWatch {
	t.Helper()
	for {
		f.mu.Lock()
		w := f.watches[dir]
		f.mu.Unlock()
		if w != nil {
			return w
		}
		select {
		case <-f.started:
		case <-time.After(time.Minute): // a guard that turns a hang into a failure, never tuned
			t.Fatalf("no watch of %s started", dir)
		}
	}
}

// watched is an index of root with a fake watcher and no debounce.
func watched(t *testing.T, root string, cfg Config) (*Index, *fakeWatch) {
	t.Helper()
	fw := newFakeWatcher()
	cfg.GOOS, cfg.Watcher = runtime.GOOS, fw
	x := New(cfg)
	t.Cleanup(x.Close)
	x.Configure(Options{Roots: []string{root}, ExcludeNames: DefaultExcludeNames})
	settle(t, x)
	return x, fw.watch(t, filepath.Clean(root))
}

// names returns the names of the hits of query, in order.
func names(t *testing.T, x *Index, query string) []string {
	t.Helper()
	var out []string
	for _, h := range find(t, x, query, 50) {
		out = append(out, h.Name)
	}
	return out
}

func TestHintsRefresh(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, "Desktop/old.txt", "Projects/app/main.go", "Projects/app/lib/util.go")
	x, w := watched(t, root, Config{})

	// A file created on the Desktop.
	makeTree(t, root, "Desktop/报告.txt")
	w.hint([]string{"Desktop"})
	settle(t, x)
	if got := names(t, x, "bg"); !slices.Equal(got, []string{"报告.txt"}) {
		t.Errorf("after a create: %q", got)
	}

	// A file removed, and one renamed.
	if err := os.Remove(filepath.Join(root, "Desktop", "old.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "Projects", "app", "main.go"), filepath.Join(root, "Projects", "app", "server.go")); err != nil {
		t.Fatal(err)
	}
	w.hint([]string{"Desktop", "Projects/app"})
	settle(t, x)
	if got := names(t, x, "old"); len(got) != 0 {
		t.Errorf("a removed file is still found: %q", got)
	}
	if got := names(t, x, "server"); !slices.Equal(got, []string{"server.go"}) {
		t.Errorf("after a rename: %q", got)
	}
	if got := names(t, x, "main"); len(got) != 0 {
		t.Errorf("a renamed file is found by its old name: %q", got)
	}

	// A folder moved in, with what is in it: a hint names where it went.
	outside := t.TempDir()
	makeTree(t, outside, "moved/deep/inside.txt")
	if err := os.Rename(filepath.Join(outside, "moved"), filepath.Join(root, "Projects", "moved")); err != nil {
		t.Fatal(err)
	}
	w.hint([]string{"Projects"})
	settle(t, x)
	if got := names(t, x, "inside"); !slices.Equal(got, []string{"inside.txt"}) {
		t.Errorf("after a folder moved in: %q", got)
	}

	// A change deep under a folder the hint names, as a hint coalesced.
	makeTree(t, root, "Projects/app/lib/new.go")
	w.hint([]string{"Projects"})
	settle(t, x)
	if got := names(t, x, "new.go"); !slices.Equal(got, []string{"new.go"}) {
		t.Errorf("after a change under the hinted folder: %q", got)
	}

	// A hint of a folder new since, which the index knows nothing of.
	makeTree(t, root, "Fresh/sub/file.md")
	w.hint([]string{"Fresh/sub"})
	settle(t, x)
	if got := names(t, x, "file.md"); !slices.Equal(got, []string{"file.md"}) {
		t.Errorf("after a hint of an unknown folder: %q", got)
	}

	// A folder removed with what is in it.
	if err := os.RemoveAll(filepath.Join(root, "Projects", "moved")); err != nil {
		t.Fatal(err)
	}
	w.hint([]string{"Projects/moved"})
	settle(t, x)
	if got := names(t, x, "inside"); len(got) != 0 {
		t.Errorf("a removed folder's file is still found: %q", got)
	}
}

func TestHintLostChanges(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, "a/b/c.txt")
	x, w := watched(t, root, Config{})
	makeTree(t, root, "a/b/d.txt", "e/f.txt")
	w.hint([]string{"."}) // the system lost changes: everything is looked at
	settle(t, x)
	if got := names(t, x, "d.txt"); !slices.Equal(got, []string{"d.txt"}) {
		t.Errorf("after a lost-changes hint: %q", got)
	}
	if got := names(t, x, "f.txt"); !slices.Equal(got, []string{"f.txt"}) {
		t.Errorf("after a lost-changes hint: %q", got)
	}
}

func TestRefreshKeepsSegmentWhenNothingChanged(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, "a/b.txt")
	x, w := watched(t, root, Config{})
	gen := x.Status().Gen
	w.hint([]string{"a"})
	settle(t, x)
	if got := x.Status().Gen; got != gen {
		t.Errorf("a hint without a change made a new snapshot: gen %d, then %d", gen, got)
	}
}

func TestWatchIgnoresWhatScansSkip(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, "src/x.go")
	_, w := watched(t, root, Config{})
	for rel, want := range map[string]bool{"node_modules": true, "src/node_modules": true, ".git": true, "src": false} {
		if got := w.ignore(rel); got != want {
			t.Errorf("ignore(%q) = %v, want %v", rel, got, want)
		}
	}
}

func TestReconcileWithoutWatcher(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, "a/one.txt")
	x := scanned(t, Options{Roots: []string{root}})
	makeTree(t, root, "a/two.txt")
	if len(names(t, x, "two")) != 0 {
		t.Fatal("the index saw a change before it looked")
	}
	x.Reconcile()
	settle(t, x)
	if got := names(t, x, "two"); !slices.Equal(got, []string{"two.txt"}) {
		t.Errorf("after Reconcile: %q", got)
	}
}

func TestFailedWatchReconciles(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, "a/one.txt")
	failed := make(chan struct{})
	x, w := watched(t, root, Config{Reconcile: time.Hour, OnChange: func() {
		select {
		case <-failed:
		default:
		}
	}})
	makeTree(t, root, "a/two.txt")
	w.fail <- errors.New("the watch broke")
	// The failure has the index compare the root with the disk once, and
	// every Reconcile after.
	waitFor(t, x, func() bool { return len(names(t, x, "two")) == 1 })
}

// waitFor settles the index until cond holds: a change that a goroutine
// of the index records, as a watch's failure, comes after the call that
// caused it returns.
func waitFor(t *testing.T, x *Index, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Minute) // a guard that turns a hang into a failure, never tuned
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("the index never got there")
		}
		settle(t, x)
		runtime.Gosched()
	}
}

func TestHintOfPath(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, "docs/a.txt")
	// A debounce no test waits for: Hint does not wait for it.
	x, _ := watched(t, root, Config{Debounce: time.Hour})
	if err := os.Remove(filepath.Join(root, "docs", "a.txt")); err != nil {
		t.Fatal(err)
	}
	x.Hint(filepath.Join(root, "docs")) // as after moving a file to the trash
	x.Hint(filepath.Join(t.TempDir(), "elsewhere"))
	settle(t, x)
	if got := names(t, x, "a.txt"); len(got) != 0 {
		t.Errorf("after Hint: %q", got)
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, "Documents/report.docx", "Desktop/报告.txt", "Desktop/TableView.swift", "a/b/c/d.txt")
	path := filepath.Join(t.TempDir(), "cache", "index-v1.bin")
	opts := Options{Roots: []string{root}, ExcludeNames: DefaultExcludeNames}

	x := New(Config{GOOS: runtime.GOOS, SnapshotPath: path})
	x.Configure(opts)
	settle(t, x)
	want := map[string][]string{}
	for _, q := range []string{"report", "bg", "view", "d.txt"} {
		want[q] = names(t, x, q)
	}
	x.Close()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("no snapshot was written: %v", err)
	}

	// Changed while the app was not running.
	makeTree(t, root, "Desktop/later.txt")

	// The next launch searches the snapshot before any scan, then
	// compares it with the disk.
	y := New(Config{GOOS: runtime.GOOS, SnapshotPath: path, Watcher: blockingWatcher{}})
	t.Cleanup(y.Close)
	y.Configure(opts)
	st := y.Status()
	if st.Scanning || st.Entries == 0 {
		t.Errorf("the loaded snapshot is not searchable at once: %+v", st)
	}
	for q, w := range want {
		if got := names(t, y, q); !slices.Equal(got, w) {
			t.Errorf("after loading, %q finds %q, want %q", q, got, w)
		}
	}
	settle(t, y)
	if got := names(t, y, "later"); !slices.Equal(got, []string{"later.txt"}) {
		t.Errorf("the loaded snapshot was not compared with the disk: %q", got)
	}
}

// blockingWatcher watches nothing until its context is done.
type blockingWatcher struct{}

func (blockingWatcher) Watch(ctx context.Context, _ string, _ bool, _ func(string) bool, _ func([]string)) error {
	<-ctx.Done()
	return nil
}

func TestRootHash(t *testing.T) {
	sep := string(filepath.Separator)
	home := sep + filepath.Join("Users", "ada")
	vol := sep + filepath.Join("Volumes", "External")
	base := Options{Exclude: []string{filepath.Join(home, "Library")}, Closed: []string{filepath.Join(home, "Documents"), vol}}
	// A drive closed or opened changes the drive's segment, not the home's.
	open := base
	open.Closed = []string{filepath.Join(home, "Documents")}
	if rootHash(base, "darwin", home) != rootHash(open, "darwin", home) {
		t.Error("closing another root changed the home's hash")
	}
	if rootHash(base, "darwin", vol) == rootHash(open, "darwin", vol) {
		t.Error("opening a drive kept its hash")
	}
	hidden := base
	hidden.Hidden = true
	if rootHash(base, "darwin", home) == rootHash(hidden, "darwin", home) {
		t.Error("hidden files kept the hash")
	}
}

func TestSnapshotOfOtherOptionsIsIgnored(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, "a.txt", ".hidden/b.txt")
	path := filepath.Join(t.TempDir(), "index-v1.bin")
	x := New(Config{GOOS: runtime.GOOS, SnapshotPath: path})
	x.Configure(Options{Roots: []string{root}})
	settle(t, x)
	x.Close()

	y := New(Config{GOOS: runtime.GOOS, SnapshotPath: path})
	t.Cleanup(y.Close)
	y.Configure(Options{Roots: []string{root}, Hidden: true})
	settle(t, y)
	if got := names(t, y, "b.txt"); !slices.Equal(got, []string{"b.txt"}) {
		t.Errorf("a snapshot made without hidden files was used: %q", got)
	}
}

func TestDecodeRejectsCorruption(t *testing.T) {
	tree := &node{name: "root", dir: true, children: []*node{
		{name: "a", dir: true, children: []*node{{name: "报告.txt"}, {name: "x.go"}}},
		{name: "b.txt"},
	}}
	h := rootHash(Options{}, runtime.GOOS, "/root")
	seg := pack("/root", h, tree)
	good := encode([]*segment{seg})
	segs, err := decode(good)
	if err != nil || len(segs) != 1 || len(segs[0].entries) != len(seg.entries) || segs[0].pinyin[2] == nil || segs[0].hash != h {
		t.Fatalf("decode(encode) = %v, %v", segs, err)
	}
	for i := 0; i < len(good); i += 7 {
		bad := slices.Clone(good)
		bad[i] ^= 0x5a
		if _, err := decode(bad); err == nil {
			t.Fatalf("a snapshot with byte %d changed decoded", i)
		}
	}
	for _, n := range []int{0, 4, 10, len(good) - 1} {
		if _, err := decode(good[:n]); err == nil {
			t.Errorf("a snapshot cut at %d decoded", n)
		}
	}
}

func TestCheckRejectsBadTrees(t *testing.T) {
	tree := &node{name: "root", dir: true, children: []*node{{name: "a", dir: true, children: []*node{{name: "b"}}}, {name: "c"}}}
	for name, breakIt := range map[string]func(s *segment){
		"text past its end":    func(s *segment) { s.entries[1].nameLen = 60000 },
		"end before itself":    func(s *segment) { s.entries[1].end = 1 },
		"parent after it":      func(s *segment) { s.entries[1].parent = 3 },
		"file holding entries": func(s *segment) { s.entries[3].end = 4; s.entries[2].flags = 0; s.entries[1].end = 4 },
		"root not a folder":    func(s *segment) { s.entries[0].flags = 0 },
		"child of a file":      func(s *segment) { s.entries[2].parent = 3 },
	} {
		seg := pack("/root", [32]byte{}, tree)
		breakIt(seg)
		if err := seg.check(); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: check = %v", name, err)
		}
	}
	if err := pack("/root", [32]byte{}, tree).check(); err != nil {
		t.Errorf("a good tree: %v", err)
	}
}

func TestLookup(t *testing.T) {
	seg := pack("/root", [32]byte{}, &node{name: "root", dir: true, children: []*node{
		{name: "Docs", dir: true, children: []*node{{name: "a.txt"}}},
		{name: "b.txt"},
	}})
	for rel, want := range map[string]string{".": "root", "": "root", "Docs": "Docs", "Docs/a.txt": "a.txt", "b.txt": "b.txt"} {
		if i := seg.lookup(rel, false); i < 0 || seg.name(i) != want {
			t.Errorf("lookup(%q) = %d", rel, i)
		}
	}
	if seg.lookup("docs", false) >= 0 || seg.lookup("docs", true) < 0 || seg.lookup("nope", true) >= 0 {
		t.Error("lookup without case")
	}
}
