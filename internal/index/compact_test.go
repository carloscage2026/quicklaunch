package index

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/carloscage2026/quicklaunch/internal/ntfs"
	"github.com/carloscage2026/quicklaunch/internal/ntfs/ntfstest"
)

// rootOf returns the root of the fixture's index.
func (f *tailFix) rootOf() *root {
	f.x.mu.Lock()
	defer f.x.mu.Unlock()
	return f.x.roots[0]
}

// layerOf returns the layer of the root.
func (f *tailFix) layerOf() layer {
	f.x.mu.Lock()
	defer f.x.mu.Unlock()
	r := f.x.roots[0]
	return layer{r.seg, r.ov}
}

// changeAndCompact makes changes of every kind, so the overlay holds added
// entries, dead ones, and moved folders.
func changesForTheOverlay(f *tailFix) {
	f.step(func(v *ntfstest.Volume) {
		v.Create("Docs/new1.txt")
		v.Create("Docs/Fresh/inner/new2.txt")
		v.Remove("Docs/notes.txt")
		v.Rename("Docs/Sub", "Pics/Sub")
		v.Create("Pics/Sub/Deeper/more.txt")
		v.Rename("Docs/report.docx", "Docs/report-2.docx")
		v.Create("Ünï/cödé/文件.txt")
	})
	f.step(func(v *ntfstest.Volume) {
		v.Create("Pics/Sub/added-later.txt")
		v.Rename("Pics/Sub/Deeper", "Docs/Deeper")
		v.Remove("Docs/Fresh/inner/new2.txt")
		v.SetAttr("top.txt", ntfs.AttrHidden, 0)
		v.Create("Docs/Zeta.txt")
		v.Create("Docs/alpha.txt")
	})
}

// TestCompactEqualsAFreshListing checks that the segment a compaction makes
// is the one a listing of the volume makes, entry by entry.
func TestCompactEqualsAFreshListing(t *testing.T) {
	f := newTailFix(t, baseFiles()...)
	changesForTheOverlay(f)
	l := f.layerOf()
	if l.ov == nil || l.ov.nDead == 0 || l.ov.live == 0 {
		t.Fatalf("the overlay is %+v: the test has nothing to compact", l.ov)
	}
	got := compact(l)
	if err := got.check(); err != nil {
		t.Fatalf("the compacted segment is not valid: %v", err)
	}
	_, y := f.fresh()
	want := y.snap.Load().layers[0].seg

	if len(got.entries) != len(want.entries) || !slices.Equal(got.text, want.text) {
		t.Fatalf("%d entries and %d bytes of text, a listing has %d and %d", len(got.entries), len(got.text), len(want.entries), len(want.text))
	}
	for i := range want.entries {
		if got.entries[i] != want.entries[i] {
			t.Fatalf("entry %d (%s): %+v, a listing has %+v", i, want.name(int32(i)), got.entries[i], want.entries[i])
		}
	}
	if !reflect.DeepEqual(got.pinyin, want.pinyin) {
		t.Error("the readings in pinyin differ")
	}
	if !slices.Equal(got.ntfs.frn, want.ntfs.frn) || !slices.Equal(got.ntfs.byRecord, want.ntfs.byRecord) {
		t.Error("the reference numbers differ")
	}
	if got.under != nil || got.root != want.root || got.hash != want.hash {
		t.Errorf("root %q, hash %x, under %v", got.root, got.hash, got.under)
	}
}

func TestCompactionKeepsWhatIsFound(t *testing.T) {
	f := newTailFix(t, baseFiles()...)
	changesForTheOverlay(f)
	before := f.same()
	hits := map[string][]Hit{}
	for _, q := range []string{"new", "txt", "sub", "deeper", "report", "文件", "wj"} {
		h := find(t, f.x, q, 100)
		sortHits(h)
		hits[q] = h
	}

	f.x.compactRoot(f.rootOf())
	if l := f.layerOf(); l.ov != nil {
		t.Fatalf("the overlay is %+v after a compaction nothing came in during", l.ov)
	}
	if got := f.same(); !slices.Equal(got, before) {
		t.Errorf("a compaction changed what is found: %q, was %q", got, before)
	}
	for q, want := range hits {
		got := find(t, f.x, q, 100)
		sortHits(got)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Search(%q) after: %+v, before: %+v", q, got, want)
		}
	}
	// And the segment is followed from there.
	f.step(func(v *ntfstest.Volume) { v.Rename("Pics/Sub", "Pics/Sub2"); v.Create("Pics/Sub2/after.txt") })
	got := f.same()
	for _, want := range []string{"Pics/Sub2", "Pics/Sub2/after.txt", "Pics/Sub2/added-later.txt"} {
		if !slices.Contains(got, want) {
			t.Errorf("%q is not found after a change that followed a compaction", want)
		}
	}
}

// TestCompactionIsDueWhenTheOverlayIsBig checks the loop folds the overlay in
// by itself.
func TestCompactionIsDueWhenTheOverlayIsBig(t *testing.T) {
	f := newTailFix(t, baseFiles()...)
	f.step(func(v *ntfstest.Volume) {
		for i := range compactMin + 100 {
			v.Create(fmt.Sprintf("Bulk/f%d.txt", i))
		}
	})
	// The changes come in batches of 10,000, and what the last one holds is
	// applied after the segment the first made due was folded: an overlay is
	// left, of what that did not hold, and it is small.
	if l := f.layerOf(); l.ov != nil && (compactDue(l) || l.ov.weight() > 1000) {
		t.Errorf("an overlay of %d is left after the compaction", l.ov.weight())
	}
	f.same()
}

// TestChangesDuringACompactionAreNotLost has the journal say something while
// a compaction is made, and again while the changes are applied to its
// result: all of it is there, once.
func TestChangesDuringACompactionAreNotLost(t *testing.T) {
	f := newTailFix(t, baseFiles()...)
	changesForTheOverlay(f)
	var stages []string
	hook := func(stage string) {
		stages = append(stages, stage)
		switch len(stages) {
		case 1: // the segment is made, and is not stored yet
			f.vol.Create("Docs/during-one.txt")
			f.vol.Rename("Docs/Deeper", "Pics/Deeper")
			f.waitRead()
			if err := f.clock.BlockUntil(guardCtx(t), 1); err != nil {
				t.Error(err)
			}
			f.clock.Advance(tailQuiet)
			f.waitApplied()
		case 2: // the changes are applied to the new segment, and not stored yet
			f.vol.Create("Docs/during-two.txt")
			f.vol.Remove("Docs/during-one.txt")
			f.waitRead()
			if err := f.clock.BlockUntil(guardCtx(t), 1); err != nil {
				t.Error(err)
			}
			f.clock.Advance(tailQuiet)
			f.waitApplied()
		}
	}
	f.x.mu.Lock()
	f.x.hook = hook
	f.x.mu.Unlock()

	f.x.compactRoot(f.rootOf())
	if want := []string{"compacted", "replayed", "replayed"}; !slices.Equal(stages, want) {
		t.Fatalf("the stages were %q, want %q: a change during the compaction must be applied to its result, and again", stages, want)
	}
	f.x.mu.Lock()
	f.x.hook = nil
	f.x.mu.Unlock()
	settleBy(t, f.x)
	got := f.same()
	if !slices.Contains(got, "Docs/during-two.txt") || slices.Contains(got, "Docs/during-one.txt") || !slices.Contains(got, "Pics/Deeper/more.txt") {
		t.Errorf("changes made during the compaction are not as they were left: %q", got)
	}
	if n := len(find(t, f.x, "during", 10)); n != 1 {
		t.Errorf("Search(during) finds %d, want 1", n)
	}
}

// TestCompactionDroppedForANewListing checks that a compaction whose root was
// listed again while it was made stores nothing: that listing is newer than
// anything made from the segment before it.
func TestCompactionDroppedForANewListing(t *testing.T) {
	f := newTailFix(t, baseFiles()...)
	changesForTheOverlay(f)
	listed := compact(f.layerOf()) // what a listing made meanwhile gives
	listed.ntfs.cursor = f.rootOf().cursor
	f.x.mu.Lock()
	f.x.hook = func(stage string) {
		if stage != "compacted" {
			return
		}
		f.x.mu.Lock()
		r := f.x.roots[0]
		r.seg, r.ov = listed, nil // as runScan stores it
		f.x.storeLocked()
		f.x.mu.Unlock()
	}
	f.x.mu.Unlock()

	f.x.compactRoot(f.rootOf())
	if l := f.layerOf(); l.seg != listed || l.ov != nil {
		t.Errorf("the compaction stored its segment over the newer listing: %+v", l)
	}
}

// savedSegment reads the snapshot file that persist wrote.
func savedSegment(t *testing.T, path string) *segment {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	segs, err := decode(data)
	if err != nil || len(segs) != 1 {
		t.Fatalf("decode = %v, %v", segs, err)
	}
	if err := segs[0].check(); err != nil {
		t.Fatal(err)
	}
	return segs[0]
}

func TestSaveFoldsTheOverlayIn(t *testing.T) {
	f := newTailFix(t, baseFiles()...)
	changesForTheOverlay(f)
	if f.layerOf().ov == nil {
		t.Fatal("no overlay to fold in")
	}
	// Only now is there a file to write: a snapshot path from the start would
	// have the loop save, and fold the overlay in, on its own time.
	path := filepath.Join(t.TempDir(), "index-v1.bin")
	f.x.mu.Lock()
	f.x.cfg.SnapshotPath = path
	f.x.mu.Unlock()

	f.x.persist(false)
	seg := savedSegment(t, path)
	f.x.mu.Lock()
	cursor := f.x.roots[0].cursor
	f.x.mu.Unlock()
	if seg.ntfs.cursor != cursor {
		t.Errorf("the snapshot is as of %d, and the tail is at %d", seg.ntfs.cursor, cursor)
	}
	var names []string
	for i := int32(1); i < int32(len(seg.entries)); i++ {
		names = append(names, seg.name(i))
	}
	for _, want := range []string{"new1.txt", "文件.txt", "added-later.txt", "Zeta.txt"} {
		if !slices.Contains(names, want) {
			t.Errorf("the snapshot lacks %q, which the journal said", want)
		}
	}
	if slices.Contains(names, "notes.txt") {
		t.Error("the snapshot has a file the journal said was removed")
	}

	// A change that the index has nothing to do with moves the tail's
	// position on, and not the segment: the snapshot is saved as of it.
	f.step(func(v *ntfstest.Volume) { v.Create("Library/not-indexed.bin") })
	f.x.mu.Lock()
	ahead := f.x.roots[0].cursor
	hasOverlay := f.x.roots[0].ov != nil
	f.x.mu.Unlock()
	if hasOverlay || ahead <= cursor {
		t.Fatalf("a change to what is left out made an overlay (%v) or did not move the position (%d, was %d)", hasOverlay, ahead, cursor)
	}
	f.x.persist(false)
	if got := savedSegment(t, path).ntfs.cursor; got != ahead {
		t.Errorf("the snapshot is as of %d, the tail is at %d", got, ahead)
	}
}

// TestSaveOnCloseFoldsTheOverlayIn checks that the snapshot written as the
// index closes holds what the journal said, as of where the tail was.
func TestSaveOnCloseFoldsTheOverlayIn(t *testing.T) {
	f := newTailFix(t, baseFiles()...)
	path := filepath.Join(t.TempDir(), "index-v1.bin")
	changesForTheOverlay(f)
	if f.layerOf().ov == nil {
		t.Fatal("no overlay to fold in")
	}
	f.x.mu.Lock()
	f.x.cfg.SnapshotPath = path
	f.x.dirty, f.x.saveSoon = true, false
	cursor := f.x.roots[0].cursor
	f.x.mu.Unlock()
	f.x.Close()
	seg := savedSegment(t, path)
	if seg.ntfs.cursor != cursor {
		t.Errorf("the snapshot is as of %d, and the tail was at %d", seg.ntfs.cursor, cursor)
	}
	found := false
	for i := int32(1); i < int32(len(seg.entries)); i++ {
		found = found || seg.name(i) == "added-later.txt"
	}
	if !found {
		t.Error("the snapshot lacks what the journal said")
	}
}

// TestResumeFromASnapshot checks that a launch that finds the snapshot of a
// volume reads the journal from where it was left, and does not list the
// volume again.
func TestResumeFromASnapshot(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(t.TempDir(), "cache", "index-v1.bin")
	vol := ntfstest.New()
	prov := ntfstest.NewProvider()
	prov.Add(root, vol)
	opts := Options{Roots: []string{root}, ExcludeNames: DefaultExcludeNames}
	vol.Silent(func() {
		for _, p := range baseFiles() {
			vol.Create(p)
		}
	})
	listings := &atomic.Int64{}
	vol.Inject = func(code uint32) error {
		if code == ntfs.CtlEnumUSNData {
			listings.Add(1)
		}
		return nil
	}

	clock := ntfstest.NewClock()
	first := New(Config{GOOS: runtime.GOOS, Volumes: prov, Clock: clock, SnapshotPath: path})
	first.Configure(opts)
	settleBy(t, first)
	if listings.Load() == 0 {
		t.Fatal("the first launch did not list the volume")
	}
	listed := listings.Load()
	first.Close()

	// While the app is not running, the volume changes.
	vol.Create("Docs/made-while-closed.txt")
	vol.Rename("Docs/Sub", "Docs/Renamed")
	vol.Remove("Pics/a.jpg")

	second := New(Config{GOOS: runtime.GOOS, Volumes: prov, Clock: clock, SnapshotPath: path})
	t.Cleanup(second.Close)
	second.Configure(opts)
	// The snapshot is searched at once, before the journal is read.
	if got := names(t, second, "report"); !slices.Equal(got, []string{"report.docx"}) {
		t.Errorf("the snapshot is not searchable at once: %q", got)
	}
	settleBy(t, second)
	// Where the journal's changes wait for the quiet time, the clock moves.
	for _, want := range []struct {
		q    string
		want []string
	}{{"made-while", []string{"made-while-closed.txt"}}, {"deep.txt", []string{"deep.txt"}}, {"a.jpg", nil}} {
		if got := names(t, second, want.q); !slices.Equal(got, want.want) {
			t.Errorf("Search(%q) = %q, want %q", want.q, got, want.want)
		}
	}
	if got := rel(t, root, find(t, second, "deep.txt", 5)); !slices.Equal(got, []string{"Docs/Renamed/deep.txt"}) {
		t.Errorf("the renamed folder's file is at %q", got)
	}
	if n := listings.Load(); n != listed {
		t.Errorf("the volume was listed %d times more: the journal had the snapshot's position", n-listed)
	}
	if second.Status().NTFS != NTFSOn {
		t.Error("the resumed root is not read from the volume")
	}
	// And it goes on following the journal.
	vol.Create("Docs/after-resume.txt")
	advanceUntil(t, second, func() bool { return len(find(t, second, "after-resume", 5)) == 1 }, clock)
}

// advanceUntil moves the clock by the quiet time until cond holds, with a guard.
func advanceUntil(t *testing.T, x *Index, cond func() bool, clock *ntfstest.Clock) {
	t.Helper()
	ctx := guardCtx(t)
	for !cond() {
		if err := ctx.Err(); err != nil {
			t.Fatalf("the index did not come to what the test waits for: %v", err)
		}
		if err := clock.BlockUntil(ctx, 1); err != nil {
			t.Fatalf("no timer was set: %v", err)
		}
		clock.Advance(tailQuiet)
		settleBy(t, x)
	}
}

// TestResumeWhenTheJournalMoved checks that a snapshot whose position the
// journal does not hold is replaced by a listing of the volume, quietly, with
// the snapshot found until then.
func TestResumeWhenTheJournalMoved(t *testing.T) {
	tests := []struct {
		name string
		move func(v *ntfstest.Volume)
		// walked says the volume cannot be listed from its file table any
		// more, and the root is walked.
		walked bool
	}{
		{"the journal was deleted and made again", func(v *ntfstest.Volume) { v.DeleteJournal(); v.CreateJournal() }, false},
		{"the journal wrapped past the position", func(v *ntfstest.Volume) {
			v.Create("Docs/x1")
			_, end, _ := v.Position()
			v.Create("Docs/x2")
			v.Truncate(end)
		}, false},
		{"the journal was deleted", func(v *ntfstest.Volume) { v.DeleteJournal() }, true},
		{"another volume", func(v *ntfstest.Volume) { v.SetSerial(0xabad1dea) }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(t.TempDir(), "index-v1.bin")
			vol := ntfstest.New()
			prov := ntfstest.NewProvider()
			prov.Add(root, vol)
			opts := Options{Roots: []string{root}, ExcludeNames: DefaultExcludeNames}
			vol.Silent(func() {
				for _, p := range baseFiles() {
					vol.Create(p)
				}
			})
			clock := ntfstest.NewClock()
			first := New(Config{GOOS: runtime.GOOS, Volumes: prov, Clock: clock, SnapshotPath: path})
			first.Configure(opts)
			settleBy(t, first)
			first.Close()

			tt.move(vol)
			vol.Create("Docs/made-while-closed.txt")
			var listings atomic.Int64
			vol.Inject = func(code uint32) error {
				if code == ntfs.CtlEnumUSNData {
					listings.Add(1)
				}
				return nil
			}

			second := New(Config{GOOS: runtime.GOOS, Volumes: prov, Clock: clock, SnapshotPath: path})
			t.Cleanup(second.Close)
			second.Configure(opts)
			if got := names(t, second, "report"); !slices.Equal(got, []string{"report.docx"}) {
				t.Errorf("the snapshot is not searched while the volume is listed again: %q", got)
			}
			settleBy(t, second)
			if tt.walked {
				// No journal, no listing from the file table: the folders are walked,
				// and the disk of this test is empty.
				if got := names(t, second, "report"); len(got) != 0 {
					t.Errorf("the snapshot is still found after the folders were walked: %q", got)
				}
				if got := second.Status().NTFS; got != NTFSNoJournal {
					t.Errorf("a root with no journal says %v, want NTFSNoJournal: the window tells why it is walked", got)
				}
				return
			}
			if got := names(t, second, "made-while"); !slices.Equal(got, []string{"made-while-closed.txt"}) {
				t.Errorf("the volume was not listed again: %q", got)
			}
			if listings.Load() == 0 {
				t.Error("the volume was not listed")
			}
			if second.Status().NTFS != NTFSOn {
				t.Error("the root is not read from the volume after the listing")
			}
		})
	}
}

// TestResumeWithoutTheRights checks that a snapshot of a volume that cannot
// be opened now is compared with the disk, by walking, as one of a walk is.
func TestResumeWithoutTheRights(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, "Docs/on-disk.txt")
	path := filepath.Join(t.TempDir(), "index-v1.bin")
	vol := ntfstest.New()
	vol.Create("Docs/on-volume.txt")
	prov := ntfstest.NewProvider()
	prov.Add(root, vol)
	opts := Options{Roots: []string{root}}

	first := New(Config{GOOS: runtime.GOOS, Volumes: prov, SnapshotPath: path})
	first.Configure(opts)
	settleBy(t, first)
	first.Close()

	prov.Fail(root, ntfs.ErrNeedsElevation)
	second := New(Config{GOOS: runtime.GOOS, Volumes: prov, SnapshotPath: path, Watcher: blockingWatcher{}})
	t.Cleanup(second.Close)
	second.Configure(opts)
	if got := names(t, second, "on-volume"); !slices.Equal(got, []string{"on-volume.txt"}) {
		t.Errorf("the snapshot is not searched at once: %q", got)
	}
	settleBy(t, second)
	if got := names(t, second, "on-disk"); !slices.Equal(got, []string{"on-disk.txt"}) {
		t.Errorf("the snapshot was not compared with the disk: %q", got)
	}
	if got := names(t, second, "on-volume"); len(got) != 0 {
		t.Errorf("what is not on the disk is found: %q", got)
	}
	if second.snap.Load().layers[0].seg.ntfs != nil {
		t.Error("the root is still the volume's after it was walked")
	}
	if second.Status().NTFS != NTFSOff {
		t.Error("the root is read from the volume")
	}
}

// TestReconcileListsAVolumeAgain checks that a root read from a volume is
// listed again when asked, and on its own after Config.Reconcile.
func TestReconcileListsAVolumeAgain(t *testing.T) {
	root := t.TempDir()
	vol := ntfstest.New()
	vol.Create("Docs/one.txt")
	prov := ntfstest.NewProvider()
	prov.Add(root, vol)
	var listings atomic.Int64
	vol.Inject = func(code uint32) error {
		if code == ntfs.CtlEnumUSNData {
			listings.Add(1)
		}
		return nil
	}
	clock := ntfstest.NewClock()
	x := New(Config{GOOS: runtime.GOOS, Volumes: prov, Clock: clock, Reconcile: 6 * 60 * 60 * 1e9})
	t.Cleanup(x.Close)
	x.Configure(Options{Roots: []string{root}})
	settleBy(t, x)
	if listings.Load() == 0 {
		t.Fatal("not listed")
	}
	first := listings.Load()

	x.Reconcile()
	settleBy(t, x)
	if listings.Load() == first {
		t.Error("Reconcile did not list the volume again")
	}
	second := listings.Load()

	clock.Advance(5 * 60 * 60 * 1e9)
	x.mu.Lock()
	x.wake.Broadcast()
	x.mu.Unlock()
	settleBy(t, x)
	if listings.Load() != second {
		t.Error("the volume was listed again before Config.Reconcile")
	}
	clock.Advance(2 * 60 * 60 * 1e9)
	x.mu.Lock()
	x.wake.Broadcast()
	x.mu.Unlock()
	settleBy(t, x)
	if listings.Load() == second {
		t.Error("the volume was not listed again after Config.Reconcile")
	}
	if got := names(t, x, "one"); !slices.Equal(got, []string{"one.txt"}) {
		t.Errorf("Search(one) = %q", got)
	}
}
