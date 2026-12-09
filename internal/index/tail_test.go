package index

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/carloscage2026/quicklaunch/internal/ntfs"
	"github.com/carloscage2026/quicklaunch/internal/ntfs/ntfstest"
)

// tailFix is an index over a volume in memory, with a clock the test moves.
type tailFix struct {
	t     *testing.T
	root  string
	opts  Options
	vol   *ntfstest.Volume
	prov  *ntfstest.Provider
	clock *ntfstest.Clock
	x     *Index
}

// guardCtx turns a hang into a failure: it is never tuned.
func guardCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	return ctx
}

// newTailFix makes a volume with the files given (a name ending with a slash
// is a folder), and an index of it that has listed it and is following its
// journal.
func newTailFix(t *testing.T, files ...string) *tailFix {
	t.Helper()
	f := &tailFix{t: t, root: t.TempDir(), vol: ntfstest.New(), prov: ntfstest.NewProvider(), clock: ntfstest.NewClock()}
	f.opts = Options{
		Roots:        []string{f.root},
		Exclude:      []string{filepath.Join(f.root, "Library")},
		ExcludeNames: DefaultExcludeNames,
	}
	f.vol.Silent(func() {
		for _, p := range files {
			if dir, ok := strings.CutSuffix(p, "/"); ok {
				f.vol.Mkdir(dir)
			} else {
				f.vol.Create(p)
			}
		}
	})
	f.prov.Add(f.root, f.vol)
	f.x = New(Config{GOOS: runtime.GOOS, Volumes: f.prov, Clock: f.clock})
	t.Cleanup(f.x.Close)
	f.x.Configure(f.opts)
	settleBy(t, f.x)
	return f
}

// tailOf returns the tail of the root.
func (f *tailFix) tailOf() *tailer {
	f.x.mu.Lock()
	defer f.x.mu.Unlock()
	for _, r := range f.x.roots {
		if r.tail != nil {
			return r.tail
		}
	}
	return nil
}

// waitRead waits until the tail has read the journal up to where it ends
// now, which is after the last change a test made, and so after the
// changes: until then they may not all have been seen.
func (f *tailFix) waitRead() {
	f.t.Helper()
	end := f.vol.StructuralEnd()
	ctx := guardCtx(f.t)
	x := f.x
	stop := context.AfterFunc(ctx, func() { x.mu.Lock(); x.wake.Broadcast(); x.mu.Unlock() })
	defer stop()
	x.mu.Lock()
	defer x.mu.Unlock()
	for {
		if err := ctx.Err(); err != nil {
			f.t.Fatalf("the tail did not read the journal to %d: %v", end, err)
		}
		for _, r := range x.roots {
			if r.tail != nil && r.tail.received >= end {
				return
			}
		}
		x.wake.Wait()
	}
}

// waitApplied waits until the tail has applied what it read.
func (f *tailFix) waitApplied() {
	f.t.Helper()
	ctx := guardCtx(f.t)
	x := f.x
	stop := context.AfterFunc(ctx, func() { x.mu.Lock(); x.wake.Broadcast(); x.mu.Unlock() })
	defer stop()
	x.mu.Lock()
	defer x.mu.Unlock()
	for {
		if err := ctx.Err(); err != nil {
			f.t.Fatalf("the tail did not apply what it read: %v", err)
		}
		busy := false
		for _, r := range x.roots {
			busy = busy || r.tail != nil && r.tail.busy
		}
		if !busy {
			return
		}
		x.wake.Wait()
	}
}

// scanWaiting reports whether a root is to be listed again: a listing the
// journal asked for waits for the clock, so the index is not idle until
// the test moves it.
func (f *tailFix) scanWaiting() bool {
	f.x.mu.Lock()
	defer f.x.mu.Unlock()
	for _, r := range f.x.roots {
		if r.needScan {
			return true
		}
	}
	return false
}

// step makes changes to the volume, lets the tail read them, moves the clock
// past the quiet time, and waits for them to be searchable.
func (f *tailFix) step(change func(v *ntfstest.Volume)) {
	f.t.Helper()
	was := f.vol.StructuralEnd()
	change(f.vol)
	if f.vol.StructuralEnd() == was {
		return // nothing the index asks for was written: nothing to wait for
	}
	f.waitRead()
	if err := f.clock.BlockUntil(guardCtx(f.t), 1); err != nil {
		f.t.Fatalf("the tail set no timer: %v", err)
	}
	f.clock.Advance(tailQuiet)
	f.waitApplied()
	if !f.scanWaiting() {
		settleBy(f.t, f.x)
	}
}

// settleBy is settle, with the guard.
func settleBy(t *testing.T, x *Index) {
	t.Helper()
	if err := x.Settle(guardCtx(t)); err != nil {
		t.Fatalf("the index did not settle: %v", err)
	}
}

// relist moves the clock past the time a listing that the journal asked for
// waits, and lets it run.
func (f *tailFix) relist() {
	f.t.Helper()
	f.clock.Advance(rescanEvery)
	f.x.mu.Lock()
	f.x.wake.Broadcast()
	f.x.mu.Unlock()
	settleBy(f.t, f.x)
}

// allPaths returns the path of every file the index can find, sorted, and
// checks the layers hold what they should.
func allPaths(t *testing.T, x *Index) []string {
	t.Helper()
	var out []string
	snap := x.snap.Load()
	for _, l := range snap.layers {
		if err := l.check(); err != nil {
			t.Fatalf("a layer is not what it should be: %v", err)
		}
		for i := int32(1); i < int32(len(l.seg.entries)); i++ {
			if l.ov != nil && l.ov.dead[i>>6]>>(uint(i)&63)&1 != 0 {
				continue
			}
			out = append(out, l.seg.path(i))
		}
		if l.ov != nil {
			for j := range l.ov.add.entries {
				if l.ov.add.entries[j].flags&flagGone == 0 {
					out = append(out, l.ov.add.path(int32(j)))
				}
			}
		}
	}
	slices.Sort(out)
	if got := snap.len(); got != len(out)+len(snap.layers) {
		t.Fatalf("the snapshot counts %d entries, and there are %d, besides %d roots", got, len(out), len(snap.layers))
	}
	return out
}

// relative returns paths relative to the fixture's root, with slashes.
func (f *tailFix) relative(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		r, err := filepath.Rel(f.root, p)
		if err != nil {
			f.t.Fatal(err)
		}
		out[i] = filepath.ToSlash(r)
	}
	return out
}

// fresh lists the volume as it is now, with an index of its own, and returns
// what that finds: what the index that follows the journal has to equal.
func (f *tailFix) fresh() (paths []string, x *Index) {
	f.t.Helper()
	y := New(Config{GOOS: runtime.GOOS, Volumes: f.prov})
	f.t.Cleanup(y.Close)
	y.Configure(f.opts)
	settleBy(f.t, y)
	return allPaths(f.t, y), y
}

// same checks that the index that follows the journal finds what a new
// listing does, and returns it.
func (f *tailFix) same() []string {
	f.t.Helper()
	got := allPaths(f.t, f.x)
	want, y := f.fresh()
	if !slices.Equal(got, want) {
		f.t.Fatalf("the index that follows the journal differs from a new listing:\n only in the first: %q\n only in the second: %q",
			f.relative(difference(got, want)), f.relative(difference(want, got)))
	}
	// And they find the same, by the same levels, at the same depths.
	for _, q := range []string{"a", "txt", "report", "x", "new", "d"} {
		a, b := find(f.t, f.x, q, 1000), find(f.t, y, q, 1000)
		sortHits(a)
		sortHits(b)
		if len(a) != len(b) {
			f.t.Fatalf("Search(%q): %d hits, a new listing finds %d", q, len(a), len(b))
		}
		for i := range a {
			if a[i] != b[i] {
				f.t.Fatalf("Search(%q): %+v, a new listing finds %+v", q, a[i], b[i])
			}
		}
	}
	return f.relative(got)
}

func sortHits(h []Hit) {
	slices.SortFunc(h, func(a, b Hit) int { return strings.Compare(a.Path, b.Path) })
}

// difference returns what is in a and not in b, both sorted.
func difference(a, b []string) []string {
	var out []string
	for _, s := range a {
		if _, found := slices.BinarySearch(b, s); !found {
			out = append(out, s)
		}
	}
	return out
}

func baseFiles() []string {
	return []string{
		"Docs/report.docx",
		"Docs/notes.txt",
		"Docs/Sub/deep.txt",
		"Docs/Sub/Deeper/x.md",
		"Pics/a.jpg",
		"Library/cache.bin",
		"Library/Caches/deep.cache",
		"Projects/app/main.go",
		"Projects/app/node_modules/pkg/index.js",
		"top.txt",
	}
}

func TestTailScenarios(t *testing.T) {
	hide := ntfs.AttrHidden
	dir := ntfs.AttrDirectory
	tests := []struct {
		name   string
		change func(v *ntfstest.Volume)
		want   []string // paths that are there afterwards and were not, with a minus for those that went
		// relist says the journal asks for the volume to be listed again, and
		// what the listing adds.
		relist bool
	}{
		{"a file is made", func(v *ntfstest.Volume) { v.Create("Docs/new.txt") }, []string{"+Docs/new.txt"}, false},
		{"a file in new folders", func(v *ntfstest.Volume) { v.Create("New/Deep/er/new.txt") },
			[]string{"+New", "+New/Deep", "+New/Deep/er", "+New/Deep/er/new.txt"}, false},
		{"a file is removed", func(v *ntfstest.Volume) { v.Remove("Docs/notes.txt") }, []string{"-Docs/notes.txt"}, false},
		{"a folder is removed with what is in it", func(v *ntfstest.Volume) { v.RemoveAll("Docs/Sub") },
			[]string{"-Docs/Sub", "-Docs/Sub/Deeper", "-Docs/Sub/Deeper/x.md", "-Docs/Sub/deep.txt"}, false},
		{"a file is renamed", func(v *ntfstest.Volume) { v.Rename("Docs/report.docx", "Docs/report-final.docx") },
			[]string{"-Docs/report.docx", "+Docs/report-final.docx"}, false},
		{"a file moves to another folder", func(v *ntfstest.Volume) { v.Rename("Docs/notes.txt", "Pics/notes.txt") },
			[]string{"-Docs/notes.txt", "+Pics/notes.txt"}, false},
		{"a folder is renamed, and what is in it follows", func(v *ntfstest.Volume) { v.Rename("Docs/Sub", "Docs/Renamed") },
			[]string{"-Docs/Sub", "-Docs/Sub/Deeper", "-Docs/Sub/Deeper/x.md", "-Docs/Sub/deep.txt",
				"+Docs/Renamed", "+Docs/Renamed/Deeper", "+Docs/Renamed/Deeper/x.md", "+Docs/Renamed/deep.txt"}, false},
		{"a folder moves, with what is in it", func(v *ntfstest.Volume) { v.Rename("Docs/Sub", "Pics/Sub") },
			[]string{"-Docs/Sub", "-Docs/Sub/Deeper", "-Docs/Sub/Deeper/x.md", "-Docs/Sub/deep.txt",
				"+Pics/Sub", "+Pics/Sub/Deeper", "+Pics/Sub/Deeper/x.md", "+Pics/Sub/deep.txt"}, false},
		{"a folder is made, filled and renamed at once", func(v *ntfstest.Volume) {
			v.Mkdir("Fresh")
			v.Create("Fresh/one.txt")
			v.Create("Fresh/two/deep.txt")
			v.Rename("Fresh", "Docs/Fresh2")
		}, []string{"+Docs/Fresh2", "+Docs/Fresh2/one.txt", "+Docs/Fresh2/two", "+Docs/Fresh2/two/deep.txt"}, false},
		{"a folder moves out of what is indexed", func(v *ntfstest.Volume) { v.Rename("Docs/Sub", "Library/Sub") },
			[]string{"-Docs/Sub", "-Docs/Sub/Deeper", "-Docs/Sub/Deeper/x.md", "-Docs/Sub/deep.txt"}, false},
		{"a folder moves in from what is left out", func(v *ntfstest.Volume) { v.Rename("Library/Caches", "Docs/Caches") },
			[]string{"+Docs/Caches", "+Docs/Caches/deep.cache"}, true},
		{"a file moves in from what is left out", func(v *ntfstest.Volume) { v.Rename("Library/cache.bin", "Docs/cache.bin") },
			[]string{"+Docs/cache.bin"}, false},
		{"a file becomes hidden", func(v *ntfstest.Volume) { v.SetAttr("top.txt", hide, 0) }, []string{"-top.txt"}, false},
		{"a folder becomes hidden", func(v *ntfstest.Volume) { v.SetAttr("Docs/Sub", hide, 0) },
			[]string{"-Docs/Sub", "-Docs/Sub/Deeper", "-Docs/Sub/Deeper/x.md", "-Docs/Sub/deep.txt"}, false},
		{"a file is removed and made again", func(v *ntfstest.Volume) { v.Remove("top.txt"); v.Create("top.txt") }, nil, false},
		{"a folder with a reparse point is a link", func(v *ntfstest.Volume) { v.MkdirAttr("Docs/link", ntfs.AttrReparse) }, nil, false},
		{"a file that is a reparse point", func(v *ntfstest.Volume) { v.CreateAttr("Docs/link.lnk", ntfs.AttrReparse) }, []string{"+Docs/link.lnk"}, false},
		{"a folder that is left out by name", func(v *ntfstest.Volume) { v.Create("Docs/node_modules/x/y.js") }, nil, false},
		{"a file in a folder left out", func(v *ntfstest.Volume) { v.Create("Library/more.bin") }, nil, false},
		{"a name with a dot", func(v *ntfstest.Volume) { v.Create("Docs/.hidden-by-name") }, nil, false},
		{"changes to the data of a file", func(v *ntfstest.Volume) { v.Create("Docs/data.txt"); v.Touch("Docs/data.txt") }, []string{"+Docs/data.txt"}, false},
		{"the same folder renamed back and forth", func(v *ntfstest.Volume) {
			v.Rename("Docs/Sub", "Docs/Tmp")
			v.Rename("Docs/Tmp", "Docs/Sub")
		}, nil, false},
		{"a file renamed to a name in another case", func(v *ntfstest.Volume) { v.Rename("top.txt", "TOP.txt") },
			[]string{"-top.txt", "+TOP.txt"}, false},
		{"a folder holding what was added is renamed", func(v *ntfstest.Volume) {
			v.Create("Docs/Sub/added.txt")
			v.Rename("Docs", "Documents")
		}, []string{"+Documents/Sub/added.txt", "+Documents/report.docx", "-Docs/report.docx"}, false},
	}
	_ = dir
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newTailFix(t, baseFiles()...)
			before := f.relative(allPaths(t, f.x))
			f.step(tt.change)
			if tt.relist {
				// The folder came in from where nothing was listed: only a new
				// listing has what is in it. Until then the folder alone is found.
				f.relist()
			}
			after := f.same()
			// What changed is what the case says, but for what depends on the folders'
			// renaming that the case's list does not spell out.
			for _, w := range tt.want {
				present := slices.Contains(after, w[1:])
				was := slices.Contains(before, w[1:])
				switch w[0] {
				case '+':
					if !present {
						t.Errorf("%q is not found after the change", w[1:])
					}
				case '-':
					if present {
						t.Errorf("%q is still found after the change", w[1:])
					}
					if !was {
						t.Errorf("%q was not there before: the test is wrong", w[1:])
					}
				}
			}
		})
	}
}

// TestTailRenameOfAFolderHoldingWhatWasAdded renames the folder of the base
// that an overlay's entries are in, so they go with it: its paths all
// change, as the entries of the base under it do.
func TestTailRenameOfAFolderHoldingWhatWasAdded(t *testing.T) {
	f := newTailFix(t, baseFiles()...)
	f.step(func(v *ntfstest.Volume) { v.Create("Docs/Sub/added.txt"); v.Create("Docs/fresh/one.txt") })
	f.step(func(v *ntfstest.Volume) { v.Rename("Docs", "Documents") })
	got := f.same()
	for _, want := range []string{"Documents/Sub/added.txt", "Documents/fresh/one.txt", "Documents/Sub/Deeper/x.md", "Documents/report.docx"} {
		if !slices.Contains(got, want) {
			t.Errorf("%q is not found", want)
		}
	}
	for _, gone := range []string{"Docs", "Docs/Sub/added.txt"} {
		if slices.Contains(got, gone) {
			t.Errorf("%q is still found", gone)
		}
	}
	// And again: moved on, with what moved before.
	f.step(func(v *ntfstest.Volume) { v.Rename("Documents/Sub", "Pics/Sub") })
	f.same()
	f.step(func(v *ntfstest.Volume) { v.RemoveAll("Pics") })
	if got := f.same(); slices.Contains(got, "Pics/Sub/added.txt") || slices.Contains(got, "Pics") {
		t.Errorf("a folder that was removed has what was in it still: %q", got)
	}
}

func TestTailHiddenFolderComesBack(t *testing.T) {
	f := newTailFix(t, baseFiles()...)
	f.step(func(v *ntfstest.Volume) { v.SetAttr("Docs/Sub", ntfs.AttrHidden, 0) })
	if got := f.same(); slices.Contains(got, "Docs/Sub") || slices.Contains(got, "Docs/Sub/deep.txt") {
		t.Fatalf("a hidden folder is found: %q", got)
	}
	f.step(func(v *ntfstest.Volume) { v.SetAttr("Docs/Sub", 0, ntfs.AttrHidden) })
	// The folder is back, and what is in it is found once the volume is listed again.
	f.relist()
	got := f.same()
	for _, want := range []string{"Docs/Sub", "Docs/Sub/deep.txt", "Docs/Sub/Deeper/x.md"} {
		if !slices.Contains(got, want) {
			t.Errorf("%q is not found after the folder is shown again", want)
		}
	}
}

func TestTailMatchesALaterListingThatReplaysTheJournal(t *testing.T) {
	f := newTailFix(t, baseFiles()...)
	f.step(func(v *ntfstest.Volume) {
		v.Create("Docs/a.txt")
		v.Rename("Docs/Sub", "Docs/S2")
		v.Remove("Pics/a.jpg")
	})
	want := f.same()
	// A listing made after the changes, which then reads the journal from
	// before them, as one that began before them would: nothing changes.
	f.x.Rebuild()
	settleBy(t, f.x)
	if got := f.same(); !slices.Equal(got, want) {
		t.Errorf("after a new listing: %q, want %q", got, want)
	}
}

func TestApplyingTheSameChangesTwiceChangesNothing(t *testing.T) {
	v := ntfstest.New()
	v.Create("Docs/Sub/one.txt")
	root := t.TempDir()
	prov := ntfstest.NewProvider()
	prov.Add(root, v)
	x := newVolumeIndex(t, root, prov, Options{})
	l := x.snap.Load().layers[0]
	src, err := v.Source()
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	j, _ := src.Journal(context.Background())

	v.Create("Docs/Sub/two.txt")
	v.Rename("Docs/Sub", "Docs/Moved")
	v.Remove("Docs/Moved/one.txt")
	b, err := src.Read(context.Background(), j.Next, j.ID, false)
	if err != nil || len(b.Changes) == 0 {
		t.Fatalf("Read = %+v, %v", b, err)
	}
	f := newFilter(Options{}, runtime.GOOS)

	once, _ := applyChanges(l, f, nil, b.Changes)
	if once == nil {
		t.Fatal("the changes changed nothing")
	}
	paths := func(ov *overlay) []string {
		var out []string
		layer := layer{l.seg, ov}
		for i := int32(1); i < int32(len(l.seg.entries)); i++ {
			if ov != nil && ov.dead[i>>6]>>(uint(i)&63)&1 != 0 {
				continue
			}
			out = append(out, l.seg.path(i))
		}
		if ov != nil {
			for j := range ov.add.entries {
				if ov.add.entries[j].flags&flagGone == 0 {
					out = append(out, ov.add.path(int32(j)))
				}
			}
		}
		if err := layer.check(); err != nil {
			t.Fatal(err)
		}
		slices.Sort(out)
		return out
	}
	twice, rescan := applyChanges(layer{l.seg, once}, f, nil, b.Changes)
	if rescan {
		t.Error("the same changes again asked for a new listing")
	}
	if twice != once {
		t.Errorf("the same changes again made another overlay: %v, was %v", paths(twice), paths(once))
	}
	if got := paths(once); !slices.Equal(got, paths(nil)[:0:0]) && len(got) == 0 {
		t.Error("no entries")
	}
}

// TestRenameRecordSplitByABatch reads the old name's record in one batch and
// the new name's in the next: the file keeps its old name between them,
// rather than go.
func TestRenameRecordSplitByABatch(t *testing.T) {
	for _, cumulative := range []bool{false, true} {
		v := ntfstest.New()
		v.Cumulative = cumulative
		v.Create("Docs/old.txt")
		root := t.TempDir()
		prov := ntfstest.NewProvider()
		prov.Add(root, v)
		x := newVolumeIndex(t, root, prov, Options{})
		l := x.snap.Load().layers[0]
		src, _ := v.Source()
		defer src.Close()
		j, _ := src.Journal(context.Background())
		v.Rename("Docs/old.txt", "Docs/new.txt")
		b, _ := src.Read(context.Background(), j.Next, j.ID, false)
		if len(b.Changes) != 2 {
			t.Fatalf("cumulative %v: %d changes, want the two records of a rename", cumulative, len(b.Changes))
		}
		f := newFilter(Options{}, runtime.GOOS)

		first, _ := applyChanges(l, f, nil, b.Changes[:1]) // the old name's record
		if first != nil {
			t.Errorf("cumulative %v: the old name's record alone changed the index", cumulative)
		}
		second, _ := applyChanges(l, f, nil, b.Changes[1:])
		if second == nil || second.live != 1 || second.nDead != 1 || second.add.name(0) != "new.txt" {
			t.Errorf("cumulative %v: the new name's record made %+v", cumulative, second)
		}
	}
}

func TestCoalesce(t *testing.T) {
	a, b := ref(100, 1), ref(101, 1)
	ch := func(frn uint64, reason uint32, name string, usn int64) ntfs.Change {
		return ntfs.Change{Entry: ntfs.Entry{FRN: frn, Parent: rootRef, Name: []byte(name)}, Reason: reason, USN: usn}
	}
	got := coalesce([]ntfs.Change{
		ch(a, ntfs.ReasonCreate, "a1", 10),
		ch(b, ntfs.ReasonCreate, "b", 20),
		ch(a, ntfs.ReasonRenameOld, "a1", 30),
		ch(a, ntfs.ReasonRenameNew, "a2", 40),
		ch(b, ntfs.ReasonRenameOld, "b", 50), // the new name's record is in the next batch
	})
	if len(got) != 2 {
		t.Fatalf("%d items, want 2: %+v", len(got), got)
	}
	// By the record that said what each is: b by its creation, before a's rename.
	if string(got[0].Name) != "b" || string(got[1].Name) != "a2" {
		t.Errorf("items %q, %q", got[0].Name, got[1].Name)
	}
	if got[1].reasons != ntfs.ReasonCreate|ntfs.ReasonRenameOld|ntfs.ReasonRenameNew {
		t.Errorf("reasons of a = %#x", got[1].reasons)
	}
	if got[0].reasons&ntfs.ReasonRenameOld == 0 {
		t.Errorf("reasons of b = %#x: the old name's record counts", got[0].reasons)
	}
	if got := coalesce(nil); len(got) != 0 {
		t.Errorf("coalesce(nil) = %+v", got)
	}
}

func TestBatcher(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var b batcher
	if due, _ := b.due(t0); due {
		t.Error("nothing held is due")
	}
	b.add(t0, 3)
	if due, wait := b.due(t0); due || wait != tailQuiet {
		t.Errorf("at the start: due %v, wait %v", due, wait)
	}
	if due, _ := b.due(t0.Add(tailQuiet)); !due {
		t.Error("not due after the quiet time")
	}
	// More changes keep it waiting, but not for ever.
	b.add(t0.Add(200*time.Millisecond), 1)
	if due, wait := b.due(t0.Add(tailQuiet)); due || wait != 200*time.Millisecond {
		t.Errorf("after another change: due %v, wait %v", due, wait)
	}
	b.add(t0.Add(900*time.Millisecond), 1)
	if due, wait := b.due(t0.Add(900 * time.Millisecond)); due || wait != 100*time.Millisecond {
		t.Errorf("near the limit: due %v, wait %v, want to wait for tailMax", due, wait)
	}
	if due, _ := b.due(t0.Add(tailMax)); !due {
		t.Error("not due at tailMax")
	}
	// Enough of them are due at once.
	var c batcher
	c.add(t0, tailMaxApply)
	if due, _ := c.due(t0); !due {
		t.Error("a full batch is not due at once")
	}
}

func TestTailLatency(t *testing.T) {
	f := newTailFix(t, baseFiles()...)
	visible := func(name string) bool { return len(find(t, f.x, name, 5)) > 0 }

	f.vol.Create("Docs/quiet-one.txt")
	f.waitRead()
	if err := f.clock.BlockUntil(guardCtx(t), 1); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(tailQuiet - time.Millisecond)
	if visible("quiet-one") {
		t.Error("a change is found before the quiet time is over")
	}
	f.clock.Advance(time.Millisecond)
	settleBy(t, f.x)
	if !visible("quiet-one") {
		t.Error("a change is not found once the quiet time is over")
	}
}

// TestTailBurstIsApplied checks that changes that never stop for the quiet
// time are applied by tailMax after the first.
func TestTailBurstIsApplied(t *testing.T) {
	f := newTailFix(t, baseFiles()...)
	visible := func(name string) bool { return len(find(t, f.x, name, 5)) > 0 }

	start := f.clock.Now()
	f.vol.Create("Docs/burst-0.txt")
	f.waitRead()
	if err := f.clock.BlockUntil(guardCtx(t), 1); err != nil {
		t.Fatal(err)
	}
	for i := 1; f.clock.Now().Sub(start) < tailMax; i++ {
		f.clock.Advance(100 * time.Millisecond)
		if f.clock.Now().Sub(start) >= tailMax {
			break
		}
		if visible("burst-0") {
			t.Fatalf("applied after %v, while changes came every 100 ms", f.clock.Now().Sub(start))
		}
		f.vol.Create(fmt.Sprintf("Docs/burst-%d.txt", i))
		f.waitRead()
		if err := f.clock.BlockUntil(guardCtx(t), 1); err != nil {
			t.Fatal(err)
		}
	}
	settleBy(t, f.x)
	if !visible("burst-0") || !visible("burst-9") {
		t.Errorf("not applied by tailMax: %d of 10 found", len(find(t, f.x, "burst", 100)))
	}
	f.same()
}

// TestTailFloodIsApplied checks that a flood of changes is applied in
// batches, and a few snapshots are stored for it, not one for each change.
func TestTailFloodIsApplied(t *testing.T) {
	f := newTailFix(t, baseFiles()...)
	gen := f.x.Status().Gen
	const files = 24_321
	for i := range files {
		f.vol.Create(fmt.Sprintf("Flood/d%d/file-%d.txt", i%50, i))
	}
	f.waitRead()
	if err := f.clock.BlockUntil(guardCtx(t), 1); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(tailQuiet)
	settleBy(t, f.x)
	made := f.x.Status().Gen - gen
	if made == 0 || made > 10 {
		t.Errorf("%d snapshots were stored for %d files, in batches of %d changes", made, files, tailMaxApply)
	}
	got := allPaths(t, f.x)
	want, _ := f.fresh()
	if !slices.Equal(got, want) {
		t.Errorf("the index has %d entries, a new listing %d", len(got), len(want))
	}
}

// TestTailSearchesDuringChanges searches as changes are applied, which the
// race detector watches.
func TestTailSearchesDuringChanges(t *testing.T) {
	f := newTailFix(t, baseFiles()...)
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					find(t, f.x, "txt", 50)
					find(t, f.x, "d", 50)
				}
			}
		})
	}
	for i := range 20 {
		i := i
		f.step(func(v *ntfstest.Volume) {
			v.Create(fmt.Sprintf("Docs/live-%d.txt", i))
			if i%3 == 0 {
				v.Rename("Docs/Sub", "Docs/Sub-x")
				v.Rename("Docs/Sub-x", "Docs/Sub")
			}
			if i%5 == 0 {
				v.Remove(fmt.Sprintf("Docs/live-%d.txt", i))
			}
		})
	}
	close(stop)
	wg.Wait()
	f.same()
}

// TestTailRandomChanges does what a user and the programs do, at random,
// and checks after each batch that the index equals a new listing.
func TestTailRandomChanges(t *testing.T) {
	var done [7]int // how many times each kind of change was made, over all the seeds
	t.Cleanup(func() {
		for kind, n := range done {
			if n < 20 {
				t.Errorf("the random changes of kind %d were made %d times: too few to test with", kind, n)
			}
		}
	})
	for seed := range uint64(12) {
		t.Run(fmt.Sprint("seed ", seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, 99))
			f := newTailFix(t, baseFiles()...)
			// The test's own picture of the volume: its paths, and whether each is a folder.
			model := map[string]bool{}
			for _, e := range f.vol.Walk() {
				if !strings.HasPrefix(e.Path, "$") && !strings.HasPrefix(e.Path, "$Extend") {
					model[e.Path] = e.Attr&ntfs.AttrDirectory != 0
				}
			}
			pick := func(dirs bool) (string, bool) {
				var all []string
				for p, isDir := range model {
					if !strings.HasPrefix(p, "$") && (!dirs || isDir) {
						all = append(all, p)
					}
				}
				if len(all) == 0 {
					return "", false
				}
				slices.Sort(all)
				return all[rng.IntN(len(all))], true
			}
			names := []string{"a", "b", "report", "x.txt", "new", "node_modules", ".dot", "Docs", "d.md", "Library", "e"}
			fresh := func(parent string) string {
				for {
					p := path.Join(parent, names[rng.IntN(len(names))]+fmt.Sprint(rng.IntN(40)))
					if _, taken := model[p]; !taken {
						return p
					}
				}
			}
			inside := func(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

			for batch := range 25 {
				f.step(func(v *ntfstest.Volume) {
					for range 1 + rng.IntN(8) {
						kind := rng.IntN(7)
						switch kind {
						case 0, 1: // a file in an existing folder, or a new one
							parent, _ := pick(true)
							if rng.IntN(5) == 0 {
								parent = path.Join(parent, fmt.Sprint("n", rng.IntN(100)))
							}
							p := fresh(parent)
							for q := p; q != "" && q != "."; q = path.Dir(q) {
								if _, ok := model[q]; !ok && q != p {
									model[q] = true
								}
							}
							v.Create(p)
							model[p] = false
							done[0]++
						case 2: // a folder
							parent, _ := pick(true)
							p := fresh(parent)
							v.Mkdir(p)
							model[p] = true
							done[2]++
						case 3: // a file goes
							p, ok := pick(false)
							if ok && !model[p] {
								v.Remove(p)
								delete(model, p)
								done[3]++
							}
						case 4: // a folder goes with what is in it
							p, ok := pick(true)
							if ok && !strings.HasPrefix(p, "$") {
								v.RemoveAll(p)
								for q := range model {
									if inside(q, p) {
										delete(model, q)
									}
								}
								done[4]++
							}
						case 5: // renamed or moved
							p, ok := pick(false)
							parent, _ := pick(true)
							if !ok || inside(parent, p) {
								continue
							}
							to := fresh(parent)
							v.Rename(p, to)
							moved := map[string]bool{}
							for q, isDir := range model {
								if inside(q, p) {
									moved[to+strings.TrimPrefix(q, p)] = isDir
									delete(model, q)
								}
							}
							for q, isDir := range moved {
								model[q] = isDir
							}
							done[5]++
							if len(moved) > 1 {
								done[1]++ // a folder that was moved with what was in it
							}
						case 6: // hidden, or shown
							p, ok := pick(false)
							if !ok {
								continue
							}
							if rng.IntN(2) == 0 {
								v.SetAttr(p, ntfs.AttrHidden, 0)
							} else {
								v.SetAttr(p, 0, ntfs.AttrHidden)
							}
							done[6]++
						}
					}
				})
				// A folder that came in from where it was not listed asks for a new listing.
				f.x.mu.Lock()
				needScan := false
				for _, r := range f.x.roots {
					needScan = needScan || r.needScan
				}
				f.x.mu.Unlock()
				if needScan {
					f.relist()
				}
				f.same()
				_ = batch
			}
		})
	}
}

func TestTailStopsWithClose(t *testing.T) {
	f := newTailFix(t, baseFiles()...)
	src := f.tailOf().src
	f.x.Close()
	if _, err := src.Journal(context.Background()); !errors.Is(err, ntfs.ErrClosed) {
		t.Errorf("the volume is still open after Close: %v", err)
	}
	if f.tailOf() != nil {
		t.Error("a tail is left")
	}
}

func TestTailStopsWhenTheRootGoes(t *testing.T) {
	f := newTailFix(t, baseFiles()...)
	src := f.tailOf().src
	f.x.Configure(Options{Roots: []string{t.TempDir()}})
	if _, err := src.Journal(context.Background()); !errors.Is(err, ntfs.ErrClosed) {
		t.Errorf("the volume of a root that went is still open: %v", err)
	}
	if f.tailOf() != nil {
		t.Error("a tail is left")
	}
}

// TestTailJournalMadeAgain checks that a journal that is deleted and made
// again makes the volume be listed again, not sooner than a minute after
// the last listing, with what was found till then still found.
func TestTailJournalMadeAgain(t *testing.T) {
	f := newTailFix(t, baseFiles()...)
	f.vol.DeleteJournal()
	f.vol.CreateJournal()
	f.vol.Create("Docs/after-the-journal.txt") // the new journal has it, the index's position is of the old

	// The tail reads, fails, and asks for a listing, which waits.
	ctx := guardCtx(t)
	f.x.mu.Lock()
	for {
		wait := false
		for _, r := range f.x.roots {
			wait = wait || !r.needScan
		}
		if !wait {
			break
		}
		f.x.wake.Wait()
		if ctx.Err() != nil {
			f.x.mu.Unlock()
			t.Fatal("the failed journal did not ask for a listing")
		}
	}
	notBefore := f.x.roots[0].scanNotBefore
	f.x.mu.Unlock()
	if !notBefore.After(f.clock.Now()) {
		t.Errorf("the listing is to wait until %v, which is not after now, %v", notBefore, f.clock.Now())
	}
	if got := names(t, f.x, "report"); !slices.Equal(got, []string{"report.docx"}) {
		t.Errorf("what was indexed is not found while the listing waits: %q", got)
	}

	f.relist()
	if got := f.same(); !slices.Contains(got, "Docs/after-the-journal.txt") {
		t.Errorf("the new listing lacks what the new journal had: %q", got)
	}
	// And the journal is followed again.
	f.step(func(v *ntfstest.Volume) { v.Create("Docs/followed-again.txt") })
	if got := f.same(); !slices.Contains(got, "Docs/followed-again.txt") {
		t.Error("the journal is not followed after the listing")
	}
}

func TestTailStatus(t *testing.T) {
	f := newTailFix(t, baseFiles()...)
	if got := f.x.Status().NTFS; got != NTFSOn {
		t.Errorf("Status.NTFS = %v for a root read from its volume", got)
	}
	root := t.TempDir()
	makeTree(t, root, "a.txt")
	if got := scanned(t, Options{Roots: []string{root}}).Status().NTFS; got != NTFSOff {
		t.Errorf("Status.NTFS = %v for a root that is walked", got)
	}
}

// TestStatusSaysWhyDrivesAreWalked checks the state the settings window
// shows: why a drive was not read from its volume, when there is something to
// tell, and nothing when it is only that the drive is not NTFS.
func TestStatusSaysWhyDrivesAreWalked(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want NTFSState
	}{
		{"declined", ntfs.ErrDeclined, NTFSDeclined},
		{"a standard account", ntfs.ErrStandardUser, NTFSStandardUser},
		{"no journal", ntfs.ErrNoJournal, NTFSNoJournal},
		{"the helper lost", fmt.Errorf("%w: gone", ntfs.ErrHelperLost), NTFSLost},
		{"not NTFS", ntfs.ErrNotNTFS, NTFSOff},
		{"no rights, and not allowed to ask", ntfs.ErrNeedsElevation, NTFSOff},
		{"something else", errors.New("boom"), NTFSOff},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			makeTree(t, root, "a.txt")
			prov := ntfstest.NewProvider()
			prov.Add(root, ntfstest.New())
			prov.Fail(root, tt.err)
			x := newVolumeIndex(t, root, prov, Options{NTFS: true})
			if got := x.Status().NTFS; got != tt.want {
				t.Errorf("Status.NTFS = %v, want %v", got, tt.want)
			}
			if len(find(t, x, "a.txt", 5)) != 1 {
				t.Error("the folders were not walked")
			}
		})
	}
}

// TestStatusForgetsWhyWhenTheSettingChanges checks that what was said of the
// setting as it was is not said of it as it is.
func TestStatusForgetsWhyWhenTheSettingChanges(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, "on-disk.txt")
	vol := ntfstest.New()
	vol.Create("on-volume.txt")
	prov := ntfstest.NewProvider()
	prov.Add(root, vol)
	prov.Fail(root, ntfs.ErrDeclined)
	x := newVolumeIndex(t, root, prov, Options{NTFS: true})
	if got := x.Status().NTFS; got != NTFSDeclined {
		t.Fatalf("Status.NTFS = %v", got)
	}
	// The user turns it off, and on: the provider is told to forget the No, they
	// are asked again, and say yes.
	x.Configure(Options{Roots: []string{root}, NTFS: false})
	settle(t, x)
	if got := x.Status().NTFS; got != NTFSOff {
		t.Errorf("after turning it off: %v", got)
	}
	if n := prov.Resets(); n != 0 {
		t.Errorf("the provider was told to forget when the setting went off (%d times)", n)
	}
	x.Configure(Options{Roots: []string{root}, NTFS: true})
	settle(t, x)
	if prov.Resets() != 1 {
		t.Errorf("the provider was told to forget %d times as the setting went on, want 1", prov.Resets())
	}
	if got := x.Status().NTFS; got != NTFSOn {
		t.Errorf("after turning it on, and yes: %v", got)
	}
	if got := names(t, x, "on-volume"); !slices.Equal(got, []string{"on-volume.txt"}) {
		t.Errorf("the drive was not read from its volume: %q", got)
	}
}

// TestTurningTheSettingOnListsWalkedRootsAgain checks the root that was
// walked is listed from its volume once the user allows it, and that the
// prompt is allowed only then.
func TestTurningTheSettingOnListsWalkedRootsAgain(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, "on-disk.txt")
	vol := ntfstest.New()
	vol.Create("on-volume.txt")
	prov := ntfstest.NewProvider()
	prov.Add(root, vol)
	prov.Fail(root, ntfs.ErrNeedsElevation) // no rights, and not allowed to ask

	x := newVolumeIndex(t, root, prov, Options{NTFS: false})
	if _, elevate := prov.Opened(root); elevate {
		t.Error("the volume was opened with the prompt allowed, when it was not")
	}
	if got := names(t, x, "on-disk"); len(got) != 1 {
		t.Fatalf("the folders were not walked: %q", got)
	}

	prov.Fail(root, nil) // the helper starts, the user says yes
	x.Configure(Options{Roots: []string{root}, NTFS: true})
	if prov.Resets() != 1 {
		t.Errorf("the provider was told to forget %d times as the setting went on", prov.Resets())
	}
	settle(t, x)
	if _, elevate := prov.Opened(root); !elevate {
		t.Error("the volume was not opened with the prompt allowed after the user allowed it")
	}
	if got := names(t, x, "on-volume"); !slices.Equal(got, []string{"on-volume.txt"}) {
		t.Errorf("after turning the setting on: %q", got)
	}
	if x.Status().NTFS != NTFSOn {
		t.Error("the root is not read from its volume")
	}
}

// TestTurningTheSettingOffWalksTheRootAgain checks that a root read through
// the helper goes back to the walk, with what it had, when the user turns the
// setting off, and that the connection to the helper is let go. A root that a
// process with the rights reads itself is left alone.
func TestTurningTheSettingOffWalksTheRootAgain(t *testing.T) {
	for _, restricted := range []bool{true, false} {
		t.Run(fmt.Sprint("through the helper ", restricted), func(t *testing.T) {
			root := t.TempDir()
			makeTree(t, root, "Docs/on-disk.txt")
			vol := ntfstest.New()
			vol.Create("Docs/report.txt")
			prov := ntfstest.NewProvider()
			prov.Add(root, vol)
			if restricted {
				prov.Restrict(root)
			}
			clock := ntfstest.NewClock()
			watcher := newFakeWatcher()
			x := New(Config{GOOS: runtime.GOOS, Volumes: prov, Clock: clock, Watcher: watcher,
				Probe: func(string) error { return nil }})
			t.Cleanup(x.Close)
			x.Configure(Options{Roots: []string{root}, NTFS: true})
			settleBy(t, x)
			f := &tailFix{t: t, root: root, vol: vol, prov: prov, clock: clock, x: x}
			// Something the journal said, which is in the overlay.
			f.step(func(v *ntfstest.Volume) { v.Create("Docs/from-journal.txt") })
			src := f.tailOf().src

			x.Configure(Options{Roots: []string{root}, NTFS: false})
			settleBy(t, x)
			stillRead := x.Status().NTFS == NTFSOn
			_, err := src.Journal(context.Background())
			closed := errors.Is(err, ntfs.ErrClosed)
			if restricted {
				if stillRead || !closed {
					t.Errorf("the helper's connection is still used: read %v, closed %v", stillRead, closed)
				}
				// What the root had, with what the journal added, stays searchable
				// until the folders are compared with the disk.
				if got := names(t, x, "from-journal"); !slices.Equal(got, []string{"from-journal.txt"}) && x.snap.Load().layers[0].seg.ntfs != nil {
					t.Errorf("what the journal said is lost with the connection: %q", got)
				}
				// Then the disk is what the root has: the walk of the folders.
				waitFor(t, x, func() bool { return len(names(t, x, "on-disk")) == 1 && len(names(t, x, "report")) == 0 })
				if x.snap.Load().layers[0].seg.ntfs != nil {
					t.Error("the root is still the volume's after the folders were compared with the disk")
				}
			} else if !stillRead || closed {
				t.Errorf("a root a process with the rights reads was let go of: read %v, closed %v", stillRead, closed)
			}
		})
	}
}
