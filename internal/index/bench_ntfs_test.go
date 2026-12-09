package index

import (
	"context"
	"fmt"
	"math/rand/v2"
	"runtime"
	"sync"
	"testing"

	"github.com/carloscage2026/quicklaunch/internal/match"
	"github.com/carloscage2026/quicklaunch/internal/ntfs"
)

// The targets, from AGENTS.md and the plan, for a million entries: a search in
// 30 ms at the 95th percentile, 150 MB resident, a listing in 5 s of CPU, and
// a compaction in 500 ms. The benchmarks record what a machine gets: they are
// not a condition for a test to pass.

var (
	benchOnce sync.Once
	benchSeg  *segment
	benchFlt  *filter
)

// benchBase returns a segment of a million entries listed from a volume, which
// the benchmarks that do not time the listing share.
func benchBase(b *testing.B) (*segment, *filter) {
	b.Helper()
	benchOnce.Do(func() {
		benchFlt = newFilter(Options{ExcludeNames: DefaultExcludeNames}, runtime.GOOS)
		seg, err := syntheticFlat(1_000_000).tree("/vol", [32]byte{}, benchFlt, nil)
		if err != nil {
			b.Fatal(err)
		}
		seg.ntfs.journalID, seg.ntfs.serial, seg.ntfs.cursor = 1, 2, 3
		benchSeg = seg
	})
	return benchSeg, benchFlt
}

// benchChanges makes n changes to the entries of base, of the kinds a disk
// sees: files made in folders, files removed, files renamed, and every
// hundredth a folder renamed, with what is in it.
func benchChanges(base *segment, n int, seed uint64, usn int64) []ntfs.Change {
	rng := rand.New(rand.NewPCG(seed, 7))
	var dirs, files []int32
	for i := int32(1); i < int32(len(base.entries)); i++ {
		if base.isDir(i) {
			dirs = append(dirs, i)
		} else {
			files = append(files, i)
		}
	}
	frn := func(i int32) uint64 { return base.ntfs.frn[i] }
	out := make([]ntfs.Change, 0, n)
	next := func() int64 { usn += 100; return usn }
	for k := range n {
		switch {
		case k%100 == 99: // a folder with what is in it
			d := dirs[rng.IntN(len(dirs))]
			out = append(out, ntfs.Change{
				Entry:  ntfs.Entry{FRN: frn(d), Parent: frn(base.entries[d].parent), Attr: ntfs.AttrDirectory, Name: []byte(fmt.Sprintf("renamed-%d-%d", seed, k))},
				Reason: ntfs.ReasonRenameNew, USN: next(),
			})
		case k%10 < 4: // made
			d := dirs[rng.IntN(len(dirs))]
			out = append(out, ntfs.Change{
				Entry:  ntfs.Entry{FRN: ref(10_000_000+seed*1_000_000+uint64(k), 1), Parent: frn(d), Name: []byte(fmt.Sprintf("made-%d-%d.txt", seed, k))},
				Reason: ntfs.ReasonCreate, USN: next(),
			})
		case k%10 < 7: // removed
			f := files[rng.IntN(len(files))]
			out = append(out, ntfs.Change{Entry: ntfs.Entry{FRN: frn(f), Parent: frn(base.entries[f].parent), Name: []byte("gone")}, Reason: ntfs.ReasonDelete, USN: next()})
		default: // renamed
			f := files[rng.IntN(len(files))]
			out = append(out, ntfs.Change{
				Entry:  ntfs.Entry{FRN: frn(f), Parent: frn(base.entries[f].parent), Name: []byte(fmt.Sprintf("renamed-%d-%d.txt", seed, k))},
				Reason: ntfs.ReasonRenameNew, USN: next(),
			})
		}
	}
	return out
}

// benchOverlay applies changes in batches of 1,000 until the overlay holds
// about 15,000 entries: what a morning of use leaves.
func benchOverlay(b *testing.B) layer {
	b.Helper()
	base, f := benchBase(b)
	l := layer{base, nil}
	for seed := uint64(1); l.ov == nil || l.ov.weight() < 15_000; seed++ {
		ov, _ := applyChanges(l, f, nil, benchChanges(base, 1000, seed, int64(seed)*1_000_000))
		l.ov = ov
	}
	return l
}

func heapIn(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.GC()
	runtime.ReadMemStats(&after)
	return after.HeapAlloc - before.HeapAlloc
}

// BenchmarkBuildMFT1M makes the segment of a million records, as a listing of a
// volume does once the file table is read: the tree, the names normalized and
// the pinyin read, the reference numbers in order. B/entry is what a segment
// of it keeps.
func BenchmarkBuildMFT1M(b *testing.B) {
	fl := syntheticFlat(1_000_000)
	f := newFilter(Options{ExcludeNames: DefaultExcludeNames}, runtime.GOOS)
	var seg *segment
	used := heapIn(func() {
		var err error
		if seg, err = fl.tree("/vol", [32]byte{}, f, nil); err != nil {
			b.Fatal(err)
		}
	})
	b.ReportAllocs()
	for b.Loop() {
		if _, err := fl.tree("/vol", [32]byte{}, f, nil); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(used)/float64(len(seg.entries)), "B/entry")
	runtime.KeepAlive(seg)
}

// BenchmarkApply1K applies a thousand changes to a layer of a million entries,
// which is what a burst of the journal costs.
func BenchmarkApply1K(b *testing.B) {
	base, f := benchBase(b)
	changes := benchChanges(base, 1000, 1, 0)
	b.ReportAllocs()
	var ov *overlay
	for b.Loop() {
		ov, _ = applyChanges(layer{base, nil}, f, nil, changes)
	}
	b.ReportMetric(float64(ov.weight()), "overlay-entries")
}

// BenchmarkApplyOnAnOverlay applies a thousand changes to a layer that already
// holds an overlay of 15,000 entries: each batch copies it.
func BenchmarkApplyOnAnOverlay(b *testing.B) {
	l := benchOverlay(b)
	_, f := benchBase(b)
	changes := benchChanges(l.seg, 1000, 99, 1<<40)
	b.ReportAllocs()
	for b.Loop() {
		applyChanges(l, f, nil, changes)
	}
}

// BenchmarkSearch1MWithOverlay is BenchmarkSearch1M for a layer whose overlay
// holds about 15,000 entries, some added and some of the segment's gone.
func BenchmarkSearch1MWithOverlay(b *testing.B) {
	l := benchOverlay(b)
	snap := &snapshot{layers: []layer{l}}
	b.Logf("%d entries searched: %d in the segment, %d dead, %d added", snap.len(), len(l.seg.entries), l.ov.nDead, l.ov.live)
	for _, query := range []string{"report", "tvc", "xmjh", "img 12", "notes-3", "made", "zzzz"} {
		b.Run(query, func(b *testing.B) {
			q := match.NewQuery(query)
			b.ReportAllocs()
			for b.Loop() {
				if _, err := snap.search(context.Background(), &q, 50); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkCompact1M folds an overlay of about 15,000 entries into a segment
// of a million.
func BenchmarkCompact1M(b *testing.B) {
	l := benchOverlay(b)
	b.ReportAllocs()
	var seg *segment
	for b.Loop() {
		seg = compact(l)
	}
	b.ReportMetric(float64(len(seg.entries)), "entries")
}
