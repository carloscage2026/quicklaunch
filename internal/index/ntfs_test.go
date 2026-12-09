package index

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/carloscage2026/quicklaunch/internal/match"
	"github.com/carloscage2026/quicklaunch/internal/ntfs"
	"github.com/carloscage2026/quicklaunch/internal/ntfs/ntfstest"
)

// rec is a record of a volume as a listing gives it, for trees made by hand.
type rec struct {
	frn, parent uint64
	attr        uint32
	name        string
}

// ref makes a reference number of a record number and a sequence number.
func ref(num, seq uint64) uint64 { return seq<<48 | num }

var rootRef = ref(ntfs.RootRecord, ntfs.RootRecord)

func flatOf(recs ...rec) *flat {
	fl := newFlat(len(recs))
	for _, r := range recs {
		fl.add(ntfs.Entry{FRN: r.frn, Parent: r.parent, Attr: r.attr, Name: []byte(r.name)})
	}
	return fl
}

// treeOf makes the tree of records under a root, and returns its paths
// relative to the root, in the order of its entries.
func treeOf(t *testing.T, f *filter, recs ...rec) (*segment, []string) {
	t.Helper()
	seg, err := flatOf(recs...).tree("/vol", [32]byte{}, f, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := seg.check(); err != nil {
		t.Fatalf("the tree is not a valid segment: %v", err)
	}
	var out []string
	for i := int32(1); i < int32(len(seg.entries)); i++ {
		p, err := filepath.Rel("/vol", seg.path(i))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, filepath.ToSlash(p))
	}
	return seg, out
}

func baseRecs() []rec {
	return []rec{{rootRef, rootRef, ntfs.AttrDirectory | ntfs.AttrHidden | ntfs.AttrSystem, "."}}
}

func TestTreeFromRecords(t *testing.T) {
	f := newFilter(Options{}, runtime.GOOS)
	dir := ntfs.AttrDirectory
	a, b := ref(64, 1), ref(70, 2)
	recs := append(baseRecs(),
		rec{a, rootRef, dir, "Docs"},
		rec{ref(65, 1), a, 0, "report.txt"},
		rec{ref(66, 1), a, 0, "Archive.zip"},
		rec{b, a, dir, "Sub"},
		rec{ref(71, 1), b, 0, "deep.txt"},
		rec{ref(72, 1), rootRef, 0, "top.txt"},
	)
	seg, got := treeOf(t, f, recs...)
	want := []string{"Docs", "Docs/Archive.zip", "Docs/Sub", "Docs/Sub/deep.txt", "Docs/report.txt", "top.txt"}
	if !slices.Equal(got, want) {
		t.Errorf("tree = %q, want %q", got, want)
	}
	if !seg.isDir(1) || seg.isDir(2) || !seg.isDir(3) {
		t.Error("folders and files are not told apart")
	}
	if seg.ntfs == nil || len(seg.ntfs.frn) != len(seg.entries) || len(seg.ntfs.byRecord) != len(seg.entries) {
		t.Fatalf("the segment's volume metadata = %+v", seg.ntfs)
	}
	// Each entry has the reference number of its record.
	for i, want := range []uint64{rootRef, a, ref(66, 1), b, ref(71, 1), ref(65, 1), ref(72, 1)} {
		if seg.ntfs.frn[i] != want {
			t.Errorf("entry %d (%s) has reference %#x, want %#x", i, seg.name(int32(i)), seg.ntfs.frn[i], want)
		}
	}
	// A lookup finds the entry of a record, and none for a record that is not
	// there or that is another file by now.
	if i := seg.ntfs.find(b); i < 0 || seg.name(i) != "Sub" {
		t.Errorf("find(Sub) = %d", i)
	}
	if i := seg.ntfs.find(ref(70, 3)); i >= 0 {
		t.Errorf("find of a record used again = %d, want none", i)
	}
	if i := seg.ntfs.find(ref(999, 1)); i >= 0 {
		t.Errorf("find of a record not there = %d", i)
	}
	for k := 1; k < len(seg.ntfs.byRecord); k++ {
		if ntfs.RecordNumber(seg.ntfs.frn[seg.ntfs.byRecord[k-1]]) >= ntfs.RecordNumber(seg.ntfs.frn[seg.ntfs.byRecord[k]]) {
			t.Fatal("byRecord is not in the order of the record numbers")
		}
	}
}

func TestTreeNamesAreInOrderOfBytes(t *testing.T) {
	recs := baseRecs()
	for i, n := range []string{"b", "é", "B", "a", "z", "Z", "1"} {
		recs = append(recs, rec{ref(uint64(64+i), 1), rootRef, 0, n})
	}
	_, got := treeOf(t, newFilter(Options{}, runtime.GOOS), recs...)
	want := []string{"1", "B", "Z", "a", "b", "z", "é"}
	if !slices.Equal(got, want) {
		t.Errorf("tree = %q, want the names as a scan sorts them, %q", got, want)
	}
}

func TestTreeDropsOrphans(t *testing.T) {
	dir := ntfs.AttrDirectory
	a := ref(64, 1)
	recs := append(baseRecs(),
		rec{a, rootRef, dir, "A"},
		rec{ref(65, 1), a, 0, "kept.txt"},
		rec{ref(66, 1), ref(99, 1), 0, "parent-missing.txt"},
		rec{ref(67, 1), ref(64, 9), 0, "parent-reused.txt"}, // the folder's record is another file by now
		rec{ref(68, 1), ref(66, 1), 0, "child-of-orphan.txt"},
		rec{ref(69, 1), ref(69, 1), dir, "its-own-parent"},
	)
	_, got := treeOf(t, newFilter(Options{}, runtime.GOOS), recs...)
	if want := []string{"A", "A/kept.txt"}; !slices.Equal(got, want) {
		t.Errorf("tree = %q, want %q", got, want)
	}
}

func TestTreeNeedsTheRoot(t *testing.T) {
	_, err := flatOf(rec{ref(64, 1), rootRef, 0, "a"}).tree("/vol", [32]byte{}, newFilter(Options{}, runtime.GOOS), nil)
	if !errors.Is(err, errNoVolumeRoot) {
		t.Errorf("tree without a root = %v", err)
	}
}

func TestTreeReparsePoints(t *testing.T) {
	dir, reparse := ntfs.AttrDirectory, ntfs.AttrReparse
	junction, cloud := ref(64, 1), ref(66, 1)
	recs := append(baseRecs(),
		rec{junction, rootRef, dir | reparse, "junction"}, // points elsewhere: no children of its own
		rec{cloud, rootRef, dir | reparse, "OneDrive"},    // kept online, with what is in it
		rec{ref(67, 1), cloud, reparse, "placeholder.docx"},
		rec{ref(68, 1), rootRef, reparse, "link.txt"}, // a file that is a reparse point
	)
	_, got := treeOf(t, newFilter(Options{}, runtime.GOOS), recs...)
	want := []string{"OneDrive", "OneDrive/placeholder.docx", "link.txt"}
	slices.Sort(want)
	if !slices.Equal(got, []string{"OneDrive", "OneDrive/placeholder.docx", "link.txt"}) {
		t.Errorf("tree = %q, want %q: the folder that points elsewhere out, the placeholders in", got, want)
	}
}

func TestTreeFilter(t *testing.T) {
	dir := ntfs.AttrDirectory
	recs := append(baseRecs(),
		rec{ref(64, 1), rootRef, dir, "Library"},
		rec{ref(65, 1), ref(64, 1), 0, "cache.bin"},
		rec{ref(66, 1), rootRef, dir, "proj"},
		rec{ref(67, 1), ref(66, 1), dir, "node_modules"},
		rec{ref(68, 1), ref(67, 1), 0, "left-pad.js"},
		rec{ref(69, 1), ref(66, 1), 0, "main.go"},
		rec{ref(70, 1), rootRef, dir, "Closed"},
		rec{ref(71, 1), ref(70, 1), 0, "inside.txt"},
	)
	f := newFilter(Options{
		Exclude:      []string{"/vol/Library"},
		ExcludeNames: DefaultExcludeNames,
		Closed:       []string{"/vol/Closed"},
	}, runtime.GOOS)
	_, got := treeOf(t, f, recs...)
	want := []string{"Closed", "proj", "proj/main.go"}
	if !slices.Equal(got, want) {
		t.Errorf("tree = %q, want %q", got, want)
	}
}

// TestTreeFilterOfWindows runs the rule of the drive's top folders, which
// only a Windows filter has, on a root whose paths are short enough.
func TestTreeFilterOfWindows(t *testing.T) {
	dir := ntfs.AttrDirectory
	recs := append(baseRecs(),
		rec{ref(64, 1), rootRef, dir, "$Recycle.Bin"},
		rec{ref(65, 1), ref(64, 1), 0, "trash.txt"},
		rec{ref(66, 1), rootRef, dir, "Program Files"},
		rec{ref(67, 1), ref(66, 1), dir, "$Recycle.Bin"}, // only the top of a drive is the system's
	)
	seg, err := flatOf(recs...).tree("/", [32]byte{}, newFilter(Options{}, "windows"), nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for i := int32(1); i < int32(len(seg.entries)); i++ {
		got = append(got, filepath.ToSlash(seg.path(i)))
	}
	if want := []string{"/Program Files", "/Program Files/$Recycle.Bin"}; !slices.Equal(got, want) {
		t.Errorf("tree = %q, want %q", got, want)
	}
}

func TestKeepRecord(t *testing.T) {
	sys := ntfs.AttrHidden | ntfs.AttrSystem
	tests := []struct {
		name   string
		e      ntfs.Entry
		hidden bool
		want   bool
	}{
		{"a file", ntfs.Entry{FRN: ref(100, 1), Name: []byte("a.txt")}, false, true},
		{"the root", ntfs.Entry{FRN: rootRef, Attr: sys | ntfs.AttrDirectory, Name: []byte(".")}, false, true},
		{"the root, with hidden files", ntfs.Entry{FRN: rootRef, Attr: sys, Name: []byte(".")}, true, true},
		{"the file system's own", ntfs.Entry{FRN: ref(2, 2), Attr: sys, Name: []byte("$LogFile")}, false, false},
		{"the file system's own, with hidden files", ntfs.Entry{FRN: ref(2, 2), Attr: sys, Name: []byte("$LogFile")}, true, false},
		{"the first record of a user", ntfs.Entry{FRN: ref(firstUserRecord, 1), Name: []byte("a")}, false, true},
		{"the last of the system's", ntfs.Entry{FRN: ref(firstUserRecord-1, 1), Name: []byte("a")}, false, false},
		{"a dot name", ntfs.Entry{FRN: ref(100, 1), Name: []byte(".bashrc")}, false, false},
		{"a dot name, with hidden files", ntfs.Entry{FRN: ref(100, 1), Name: []byte(".bashrc")}, true, true},
		{"hidden", ntfs.Entry{FRN: ref(100, 1), Attr: ntfs.AttrHidden, Name: []byte("h")}, false, false},
		{"system", ntfs.Entry{FRN: ref(100, 1), Attr: ntfs.AttrSystem, Name: []byte("s")}, false, false},
		{"hidden, with hidden files", ntfs.Entry{FRN: ref(100, 1), Attr: sys, Name: []byte("h")}, true, true},
		{"a name with a dot in it", ntfs.Entry{FRN: ref(100, 1), Name: []byte("a.b")}, false, true},
		{"no name", ntfs.Entry{FRN: ref(100, 1)}, false, true},
	}
	for _, tt := range tests {
		f := newFilter(Options{Hidden: tt.hidden}, runtime.GOOS)
		if got := f.keepRecord(tt.e); got != tt.want {
			t.Errorf("%s: keepRecord = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestFlatSortsRecords(t *testing.T) {
	dir := ntfs.AttrDirectory
	a := ref(64, 1)
	// The records are out of order, and one record number comes twice: the
	// later is the one the file table has by then.
	fl := flatOf(append(baseRecs(),
		rec{ref(70, 1), a, 0, "second.txt"},
		rec{ref(66, 1), a, 0, "old-name.txt"},
		rec{a, rootRef, dir, "A"},
		rec{ref(66, 1), a, 0, "new-name.txt"},
	)...)
	if !fl.unordered {
		t.Fatal("records out of order were not noticed")
	}
	seg, err := fl.tree("/vol", [32]byte{}, newFilter(Options{}, runtime.GOOS), nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for i := int32(1); i < int32(len(seg.entries)); i++ {
		got = append(got, seg.name(i))
	}
	if want := []string{"A", "new-name.txt", "second.txt"}; !slices.Equal(got, want) {
		t.Errorf("names = %q, want %q", got, want)
	}
}

// TestNTFSMatchesWalk lists the same folders both ways, and compares what
// the two indexes hold, entry by entry, and what they find.
func TestNTFSMatchesWalk(t *testing.T) {
	paths := []string{
		"Documents/report.docx",
		"Documents/Reports/2026 annual report.pdf",
		"Documents/notes.txt",
		"Desktop/报告.txt",
		"Desktop/TableView.swift",
		"项目/计划书.xlsx",
		"Projects/app/main.go",
		"Projects/app/node_modules/left-pad/index.js",
		"Projects/app/.git/HEAD",
		".hidden/secret.txt",
		".bashrc",
		"Library/Caches/report.cache",
		"empty/",
		"Mixed/Case.TXT",
		"Mixed/b.txt",
		"Mixed/B.txt2",
		"Mixed/á.txt",
	}
	queries := []string{"report", "bg", "view", "empty", "notes", "left-pad", "index.js", "HEAD", "secret", "bashrc", "cache", "xmjh", "计划", "case", "b.txt", "txt", "项目"}
	for _, hidden := range []bool{false, true} {
		t.Run(fmt.Sprintf("hidden=%v", hidden), func(t *testing.T) {
			root := t.TempDir()
			makeTree(t, root, paths...)
			vol := ntfstest.New()
			for _, p := range paths {
				if dir, ok := strings.CutSuffix(p, "/"); ok {
					vol.Mkdir(dir)
				} else {
					vol.Create(p)
				}
			}
			prov := ntfstest.NewProvider()
			prov.Add(root, vol)
			opts := Options{
				Roots:        []string{root},
				Exclude:      []string{filepath.Join(root, "Library")},
				ExcludeNames: DefaultExcludeNames,
				Hidden:       hidden,
			}
			walked := scanned(t, opts)
			fast := New(Config{GOOS: runtime.GOOS, Volumes: prov})
			t.Cleanup(fast.Close)
			fast.Configure(opts)
			settle(t, fast)

			w, f := walked.snap.Load().layers[0].seg, fast.snap.Load().layers[0].seg
			if f.ntfs == nil {
				t.Fatal("the root was walked, not listed from the volume")
			}
			if w.ntfs != nil {
				t.Fatal("the root of the walk has a volume's metadata")
			}
			if !bytes.Equal(w.text, f.text) || len(w.entries) != len(f.entries) {
				t.Fatalf("the two segments differ: %d entries and %d bytes of text, against %d and %d",
					len(w.entries), len(w.text), len(f.entries), len(f.text))
			}
			for i := range w.entries {
				we, fe := w.entries[i], f.entries[i]
				we.mtime = 0 // only a walk knows when a folder changed
				if we != fe {
					t.Fatalf("entry %d (%s): walk %+v, volume %+v", i, w.name(int32(i)), w.entries[i], f.entries[i])
				}
			}
			if !reflect.DeepEqual(w.pinyin, f.pinyin) {
				t.Error("the readings in pinyin differ")
			}
			for _, q := range queries {
				if got, want := find(t, fast, q, 50), find(t, walked, q, 50); !reflect.DeepEqual(got, want) {
					t.Errorf("Search(%q): volume %+v, walk %+v", q, got, want)
				}
			}
			if a, b := fast.Status().Entries, walked.Status().Entries; a != b {
				t.Errorf("entries: volume %d, walk %d", a, b)
			}
		})
	}
}

func TestNTFSAttributesHide(t *testing.T) {
	vol := ntfstest.New()
	vol.CreateAttr("hidden.txt", ntfs.AttrHidden)
	vol.CreateAttr("system.txt", ntfs.AttrSystem)
	vol.MkdirAttr("HiddenDir", ntfs.AttrHidden)
	vol.Create("HiddenDir/inner.txt")
	vol.Create("visible.txt")
	root := t.TempDir()
	prov := ntfstest.NewProvider()
	prov.Add(root, vol)

	for _, hidden := range []bool{false, true} {
		x := New(Config{GOOS: runtime.GOOS, Volumes: prov})
		x.Configure(Options{Roots: []string{root}, Hidden: hidden})
		settle(t, x)
		var got []string
		for _, q := range []string{"hidden", "system", "inner", "visible"} {
			for _, h := range find(t, x, q, 10) {
				got = append(got, h.Name)
			}
		}
		slices.Sort(got)
		want := []string{"visible.txt"}
		if hidden {
			want = []string{"HiddenDir", "hidden.txt", "inner.txt", "system.txt", "visible.txt"}
			slices.Sort(want)
		}
		if !slices.Equal(got, want) {
			t.Errorf("Hidden=%v finds %q, want %q", hidden, got, want)
		}
		// NTFS's own files are never found, hidden or not.
		for _, q := range []string{"logfile", "usnjrnl", "extend"} {
			if hits := find(t, x, q, 10); len(hits) != 0 {
				t.Errorf("Hidden=%v: Search(%q) found a file of the file system: %+v", hidden, q, hits)
			}
		}
		x.Close()
	}
}

func newVolumeIndex(t *testing.T, root string, prov ntfs.Provider, opts Options) *Index {
	t.Helper()
	x := New(Config{GOOS: runtime.GOOS, Volumes: prov})
	t.Cleanup(x.Close)
	opts.Roots = []string{root}
	x.Configure(opts)
	settle(t, x)
	return x
}

func TestScanFromVolume(t *testing.T) {
	root := t.TempDir()
	vol := ntfstest.New()
	vol.Create("Docs/from-volume.txt")
	prov := ntfstest.NewProvider()
	prov.Add(root, vol)
	_, journalEnd, journalID := vol.Position()

	x := newVolumeIndex(t, root, prov, Options{NTFS: true})
	if got := names(t, x, "from-volume"); !slices.Equal(got, []string{"from-volume.txt"}) {
		t.Fatalf("Search = %q", got)
	}
	if n, elevate := prov.Opened(root); n != 1 || !elevate {
		t.Errorf("the volume was opened %d times, allowed to ask for rights: %v", n, elevate)
	}
	meta := x.snap.Load().layers[0].seg.ntfs
	if meta == nil || meta.journalID != journalID || meta.cursor != journalEnd || meta.serial == 0 {
		t.Errorf("the segment's metadata = %+v, want the journal %#x as of %d", meta, journalID, journalEnd)
	}
	if st := x.Status(); st.Scanning || st.Found == 0 || st.Entries == 0 {
		t.Errorf("status = %+v", st)
	}

	// Rebuild lists the volume again.
	vol.Create("Docs/later.txt")
	x.Rebuild()
	settle(t, x)
	if got := names(t, x, "later"); !slices.Equal(got, []string{"later.txt"}) {
		t.Errorf("after Rebuild: %q", got)
	}
	if n, _ := prov.Opened(root); n != 2 {
		t.Errorf("the volume was opened %d times, want 2", n)
	}

	// The prompt is not asked for when the user did not allow it.
	y := newVolumeIndex(t, t.TempDir(), prov, Options{})
	_ = y
	if _, elevate := prov.Opened(root); !elevate {
		t.Error("the allowed state was forgotten")
	}
}

func TestScanFallsBackToTheWalk(t *testing.T) {
	failures := map[string]func(p *ntfstest.Provider, v *ntfstest.Volume, root string){
		"needs rights": func(p *ntfstest.Provider, _ *ntfstest.Volume, root string) { p.Fail(root, ntfs.ErrNeedsElevation) },
		"declined":     func(p *ntfstest.Provider, _ *ntfstest.Volume, root string) { p.Fail(root, ntfs.ErrDeclined) },
		"not NTFS":     func(p *ntfstest.Provider, _ *ntfstest.Volume, root string) { p.Fail(root, ntfs.ErrNotNTFS) },
		"unknown":      func(p *ntfstest.Provider, _ *ntfstest.Volume, root string) { p.Fail(root, errors.New("boom")) },
		"no volume":    func(p *ntfstest.Provider, _ *ntfstest.Volume, root string) {},
		"no journal":   func(_ *ntfstest.Provider, v *ntfstest.Volume, _ string) { v.DeleteJournal() },
		"listing fails": func(_ *ntfstest.Provider, v *ntfstest.Volume, _ string) {
			v.Inject = func(code uint32) error {
				if code == ntfs.CtlEnumUSNData {
					return ntfs.WinError(23)
				}
				return nil
			}
		},
	}
	for name, fail := range failures {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			makeTree(t, root, "Docs/on-disk.txt")
			vol := ntfstest.New()
			vol.Create("Docs/on-volume.txt")
			prov := ntfstest.NewProvider()
			if name != "no volume" {
				prov.Add(root, vol)
			}
			fail(prov, vol, root)
			x := newVolumeIndex(t, root, prov, Options{})
			if got := names(t, x, "on-disk"); !slices.Equal(got, []string{"on-disk.txt"}) {
				t.Errorf("the folders were not walked: %q", got)
			}
			if got := names(t, x, "on-volume"); len(got) != 0 {
				t.Errorf("the volume was read: %q", got)
			}
			if x.snap.Load().layers[0].seg.ntfs != nil {
				t.Error("a walked root has a volume's metadata")
			}
		})
	}
}

func TestScanWithoutVolumes(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, "a.txt")
	x := scanned(t, Options{Roots: []string{root}, NTFS: true})
	if x.snap.Load().layers[0].seg.ntfs != nil || len(find(t, x, "a", 5)) != 1 {
		t.Error("without a Provider, the root is walked")
	}
}

// TestScanStoppedByClose checks that a scan of a volume ends as the index
// closes, with nothing stored.
func TestScanStoppedByClose(t *testing.T) {
	root := t.TempDir()
	vol := ntfstest.New()
	vol.Create("a.txt")
	listing := make(chan struct{})
	prov := &blockingProvider{Provider: ntfstest.NewProvider(), vol: vol, listing: listing}
	prov.Add(root, vol)

	x := New(Config{GOOS: runtime.GOOS, Volumes: prov})
	x.Configure(Options{Roots: []string{root}})
	select {
	case <-listing:
	case <-time.After(time.Minute):
		t.Fatal("the volume was never listed")
	}
	x.Close() // ends the scan, whose listing waits for it
	if got := x.Status().Entries; got != 0 {
		t.Errorf("a stopped scan stored %d entries", got)
	}
}

// blockingProvider opens volumes whose listing waits until it is stopped.
type blockingProvider struct {
	*ntfstest.Provider
	vol     *ntfstest.Volume
	listing chan struct{}
}

func (p *blockingProvider) Open(ctx context.Context, root string, mayElevate bool) (ntfs.Source, error) {
	src, err := p.Provider.Open(ctx, root, mayElevate)
	if err != nil {
		return nil, err
	}
	return blockingSource{Source: src, listing: p.listing}, nil
}

type blockingSource struct {
	ntfs.Source
	listing chan struct{}
}

func (s blockingSource) Enumerate(ctx context.Context, _ func(ntfs.Entry) error) error {
	close(s.listing)
	<-ctx.Done()
	return ctx.Err()
}

func testSegments(t *testing.T) (walk, volume *segment) {
	t.Helper()
	root := t.TempDir()
	vol := ntfstest.New()
	vol.Create("Docs/报告.txt")
	vol.Create("Docs/Sub/deep.txt")
	vol.Create("top.txt")
	prov := ntfstest.NewProvider()
	prov.Add(root, vol)
	x := newVolumeIndex(t, root, prov, Options{})
	volume = x.snap.Load().layers[0].seg
	walk = pack("/walked", rootHash(Options{}, runtime.GOOS, "/walked"), &node{name: "walked", dir: true, children: []*node{{name: "a.txt"}}})
	return walk, volume
}

func TestSnapshotKeepsTheVolumesMetadata(t *testing.T) {
	walk, vol := testSegments(t)
	segs, err := decode(encode([]*segment{walk, vol}))
	if err != nil || len(segs) != 2 {
		t.Fatalf("decode = %v, %v", segs, err)
	}
	if segs[0].ntfs != nil {
		t.Error("a walked segment came back with a volume's metadata")
	}
	got, want := segs[1].ntfs, vol.ntfs
	if got == nil || got.journalID != want.journalID || got.serial != want.serial || got.cursor != want.cursor ||
		!slices.Equal(got.frn, want.frn) || !slices.Equal(got.byRecord, want.byRecord) {
		t.Fatalf("metadata = %+v, want %+v", got, want)
	}
	for _, frn := range want.frn {
		if got.find(frn) < 0 {
			t.Errorf("the entry of %#x is not found after decoding", frn)
		}
	}
	if err := segs[1].check(); err != nil {
		t.Error(err)
	}
}

func TestSnapshotRejectsBadVolumeMetadata(t *testing.T) {
	_, vol := testSegments(t)
	good := encode([]*segment{vol})

	// A file that decodes only if its checksum is right: change it, and fix
	// the checksum, so what is tested is the checks of the content.
	reseal := func(b []byte) []byte {
		b = slices.Clone(b)
		binary.LittleEndian.PutUint32(b[len(b)-4:], crc32.ChecksumIEEE(b[:len(b)-4]))
		return b
	}
	// The NTFS block is at the end: a flag, three words, and the references.
	blockAt := len(good) - 4 - len(vol.ntfs.frn)*8 - 24 - 1

	tests := []struct {
		name   string
		change func(b []byte)
	}{
		{"a flag that is neither", func(b []byte) { b[blockAt] = 7 }},
		{"two entries of one record", func(b []byte) {
			frns := b[blockAt+25:]
			copy(frns[8*2:8*3], frns[8*1:8*2])
		}},
		{"a root that is no root folder", func(b []byte) {
			binary.LittleEndian.PutUint64(b[blockAt+25:], ref(64, 1))
		}},
	}
	for _, tt := range tests {
		bad := slices.Clone(good)
		tt.change(bad)
		if _, err := decode(reseal(bad)); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: decode = %v, want ErrCorrupt", tt.name, err)
		}
	}
	// The references cut short, and a flag that has none after it.
	if _, err := decode(reseal(good[:blockAt+1+24+8*3])); err == nil {
		t.Error("a cut block decoded")
	}
	for i := 0; i < len(good); i += 11 {
		bad := slices.Clone(good)
		bad[i] ^= 0xa5
		if _, err := decode(bad); err == nil {
			t.Fatalf("a snapshot with byte %d changed decoded", i)
		}
	}
	if _, err := decode(reseal(good)); err != nil {
		t.Errorf("the untouched file does not decode: %v", err)
	}
}

func TestSnapshotOfVersion2IsIgnored(t *testing.T) {
	root := t.TempDir()
	makeTree(t, root, "on-disk.txt")
	path := filepath.Join(t.TempDir(), "index-v1.bin")

	// A snapshot of the version before: it checks out, but is not read.
	seg := pack(root, rootHash(Options{}, runtime.GOOS, root), &node{name: "x", dir: true, children: []*node{{name: "from-old-snapshot.txt"}}})
	old := encode([]*segment{seg})
	binary.LittleEndian.PutUint32(old[4:], 2)
	binary.LittleEndian.PutUint32(old[len(old)-4:], crc32.ChecksumIEEE(old[:len(old)-4]))
	if _, err := decode(old); !errors.Is(err, errOtherVersion) {
		t.Fatalf("decode of version 2 = %v, want errOtherVersion", err)
	}
	if err := os.WriteFile(path, old, 0o600); err != nil {
		t.Fatal(err)
	}

	x := New(Config{GOOS: runtime.GOOS, SnapshotPath: path})
	t.Cleanup(x.Close)
	x.Configure(Options{Roots: []string{root}})
	if got := names(t, x, "from-old-snapshot"); len(got) != 0 {
		t.Errorf("a snapshot of version 2 was used: %q", got)
	}
	settle(t, x)
	if got := names(t, x, "on-disk"); !slices.Equal(got, []string{"on-disk.txt"}) {
		t.Errorf("the root was not scanned again: %q", got)
	}
}

// TestSnapshotOfAVolumeSearchesAtOnce checks that what was listed from a
// volume is searchable as soon as the next launch has loaded it.
func TestSnapshotOfAVolumeSearchesAtOnce(t *testing.T) {
	root := t.TempDir()
	vol := ntfstest.New()
	vol.Create("Docs/only-on-the-volume.txt")
	prov := ntfstest.NewProvider()
	prov.Add(root, vol)
	path := filepath.Join(t.TempDir(), "index-v1.bin")
	opts := Options{Roots: []string{root}}

	x := New(Config{GOOS: runtime.GOOS, Volumes: prov, SnapshotPath: path})
	x.Configure(opts)
	settle(t, x)
	x.Close()

	y := New(Config{GOOS: runtime.GOOS, SnapshotPath: path, Watcher: blockingWatcher{}})
	t.Cleanup(y.Close)
	y.Configure(opts)
	if got := names(t, y, "only-on-the-volume"); !slices.Equal(got, []string{"only-on-the-volume.txt"}) {
		t.Errorf("the loaded snapshot of a volume finds %q", got)
	}
}

// syntheticFlat makes the records of a volume of about n entries, as a
// listing gives them: in the order of their record numbers, which is not
// the order of the tree, as a volume numbers its files as they were made.
func syntheticFlat(n int) *flat {
	type item struct {
		parent int
		name   string
		dir    bool
	}
	items := []item{{-1, ".", true}}
	for d := 0; len(items) < n; d++ {
		top := len(items)
		items = append(items, item{0, fmt.Sprintf("Folder %d", d), true})
		for s := 0; s < 10 && len(items) < n; s++ {
			sub := len(items)
			items = append(items, item{top, fmt.Sprintf("sub_%d_%d", d, s), true})
			for f := 0; f < 40 && len(items) < n; f++ {
				var name string
				switch f % 5 {
				case 0:
					name = fmt.Sprintf("Project Report %d-%d.docx", d, f)
				case 1:
					name = fmt.Sprintf("TableViewController%d.swift", f)
				case 2:
					name = fmt.Sprintf("项目计划书-%d.xlsx", f)
				case 3:
					name = fmt.Sprintf("IMG_%04d.JPG", (d*400+s*40+f)%10000)
				default:
					name = fmt.Sprintf("notes-%d.md", f)
				}
				items = append(items, item{sub, name, false})
			}
		}
	}
	// Record numbers: the root is 5, the rest are scattered over the table.
	num := make([]uint64, len(items))
	num[0] = ntfs.RootRecord
	step := uint64(1_000_003) // prime, so the numbers do not repeat
	for i := 1; i < len(items); i++ {
		num[i] = firstUserRecord + (uint64(i)*step)%uint64(len(items)*2)
	}
	seen := map[uint64]bool{}
	for i := 1; i < len(num); i++ {
		for seen[num[i]] {
			num[i]++
		}
		seen[num[i]] = true
	}
	order := make([]int, len(items))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int { return int(int64(num[a]) - int64(num[b])) })
	frnOf := func(i int) uint64 {
		if i == 0 {
			return rootRef
		}
		return ref(num[i], 1)
	}
	fl := newFlat(len(items))
	for _, i := range order {
		it := items[i]
		parent := rootRef
		if it.parent >= 0 {
			parent = frnOf(it.parent)
		}
		attr := uint32(0)
		if it.dir {
			attr = ntfs.AttrDirectory
		}
		fl.add(ntfs.Entry{FRN: frnOf(i), Parent: parent, Attr: attr, Name: []byte(it.name)})
	}
	return fl
}

func TestSyntheticTree(t *testing.T) {
	fl := syntheticFlat(50_000)
	seg, err := fl.tree("/vol", [32]byte{}, newFilter(Options{}, runtime.GOOS), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(seg.entries) != fl.len() {
		t.Errorf("%d entries from %d records", len(seg.entries), fl.len())
	}
	if err := seg.check(); err != nil {
		t.Error(err)
	}
	// Every entry is found by its reference number.
	for i, frn := range seg.ntfs.frn {
		if got := seg.ntfs.find(frn); got != int32(i) {
			t.Fatalf("find(%#x) = %d, want %d", frn, got, i)
		}
	}
	q := match.NewQuery("report 12")
	if hits, err := (&snapshot{layers: []layer{{seg: seg}}}).search(context.Background(), &q, 10); err != nil || len(hits) == 0 {
		t.Errorf("search = %d hits, %v", len(hits), err)
	}
}

// BenchmarkTree1M packs a million records of a volume into a segment: what
// a scan does after the file table is read.
func BenchmarkTree1M(b *testing.B) {
	fl := syntheticFlat(1_000_000)
	f := newFilter(Options{ExcludeNames: DefaultExcludeNames}, runtime.GOOS)
	b.ReportAllocs()
	var seg *segment
	for b.Loop() {
		var err error
		if seg, err = fl.tree("/vol", [32]byte{}, f, nil); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(len(seg.entries)), "entries")
}
