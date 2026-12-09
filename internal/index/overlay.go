package index

import (
	"fmt"
	"maps"
	"math/bits"
	"path/filepath"
	"slices"

	"github.com/carloscage2026/quicklaunch/internal/match"
	"github.com/carloscage2026/quicklaunch/internal/ntfs"
)

// loc is where an entry of a layer is: an entry of the root's segment, the
// base, as a negative number, -(i+1) for entry i, or an entry of the
// overlay's added entries as its index there, 0 or more. An added entry's
// parent is a loc, which is how the entries added to a folder of the base are
// tied to it.
type loc int32

func baseLoc(i int32) loc  { return loc(-(i + 1)) }
func (l loc) isBase() bool { return l < 0 }

// base returns the index in the base of the entry a negative loc names.
func (l loc) base() int32 { return int32(-(l + 1)) }

// layer is one root as a search sees it: the segment made when the root
// was listed, and what the journal has changed since, kept apart so that
// the segment, which is big, is not copied for each change. Both are
// immutable: the goroutine that follows the journal makes the next overlay
// beside the one searches read, and stores a new snapshot, as a scan does.
type layer struct {
	seg *segment
	ov  *overlay // nil for a root that was walked, and for one nothing changed in
}

// len returns how many entries a search of the layer can find, the root
// folder's included.
func (l layer) len() int {
	if l.ov == nil {
		return len(l.seg.entries)
	}
	return len(l.seg.entries) - l.ov.nDead + l.ov.live
}

// overlay holds the changes of a volume's journal to a segment made from its
// file table.
//
// An entry that is alive has all its folders alive, as a folder that is
// removed, renamed or moved takes its whole range of the base with it. What
// is in a folder that is renamed or moved, and is not removed with it, is
// copied under the folder's new entry, which is why paths and depths are
// found by following parents alone, with no table of renamings to look in,
// at the price of copying a folder's entries when it is renamed.
type overlay struct {
	// dead has a bit set for each entry of the base that is gone: removed,
	// or moved or renamed, when it is then with what was under it.
	dead  []uint64
	nDead int
	// add holds the entries created, renamed or moved in: its entries are
	// not a tree but a list, each with its parent's loc, and a parent
	// before its entries. Its ntfs has their reference numbers.
	add *segment
	// byFRN finds the live entries of add by their reference numbers, and
	// live counts them: some of add are flagged gone.
	byFRN map[uint64]int32
	live  int
	// batches are the changes applied since the base was made, a
	// compaction replays over the segment it makes.
	batches [][]item
}

// item is what a batch of the journal says of one file in the end: its last
// record, which says what the file is now, and the reasons of all the
// records about it.
type item struct {
	ntfs.Change
	// reasons is every reason the batch has for the file, which the
	// records of a file add up: Change.Reason is the last record's alone.
	reasons uint32
}

func (it *item) deleted() bool { return it.reasons&ntfs.ReasonDelete != 0 }

// coalesce reduces the changes of a batch to what each file is at the end,
// in the order of the records that said it. A record of the old name of a
// rename is passed over: the record of the new name follows it, in this
// batch or the next, and the old name stays as it is till then, rather than
// the file going missing for a moment.
func coalesce(changes []ntfs.Change) []item {
	at := make(map[uint64]int, len(changes))
	var items []item
	var known []bool // by item: some record of it says what the file is
	for _, c := range changes {
		i, ok := at[c.FRN]
		if !ok {
			i = len(items)
			at[c.FRN] = i
			items = append(items, item{})
			known = append(known, false)
		}
		it := &items[i]
		it.reasons |= c.Reason
		if c.Reason&(ntfs.ReasonRenameOld|ntfs.ReasonRenameNew) == ntfs.ReasonRenameOld {
			continue
		}
		it.Change, known[i] = c, true
	}
	out := items[:0]
	for i, it := range items {
		if known[i] {
			out = append(out, it)
		}
	}
	slices.SortStableFunc(out, func(a, b item) int {
		switch {
		case a.USN < b.USN:
			return -1
		case a.USN > b.USN:
			return 1
		}
		return 0
	})
	return out
}

// builder makes the overlay that follows an overlay, by applying the
// changes of a batch. It copies what it changes, so nothing a search reads
// is touched, and is used once.
type builder struct {
	f    *filter
	vis  *visibility
	base *segment

	dead    []uint64
	nDead   int
	add     *segment
	byFRN   map[uint64]int32
	live    int
	batches [][]item

	// kids lists the live entries of add by the loc of their parent: what
	// a folder that is removed or moved must take with it. attached holds,
	// in order, the entries of the base that have some.
	kids     map[loc][]int32
	attached []int32

	changed bool
	// rescan is set when a folder came in whose contents the index never
	// had, which only a new listing of the volume has.
	rescan bool
}

// newBuilder starts from layer l: a copy of its overlay, or nothing for a
// root without one.
func newBuilder(l layer, f *filter, vis *visibility) *builder {
	base := l.seg
	b := &builder{
		f:     f,
		vis:   vis,
		base:  base,
		dead:  make([]uint64, (len(base.entries)+63)/64),
		byFRN: map[uint64]int32{},
		kids:  map[loc][]int32{},
		add:   &segment{root: base.root, hash: base.hash, pinyin: map[int32]*match.Pinyin{}, ntfs: &ntfsMeta{}, under: base},
	}
	if ov := l.ov; ov != nil {
		copy(b.dead, ov.dead)
		b.nDead, b.live, b.batches = ov.nDead, ov.live, ov.batches
		b.add.entries = slices.Clone(ov.add.entries)
		b.add.text = slices.Clone(ov.add.text)
		b.add.ntfs.frn = slices.Clone(ov.add.ntfs.frn)
		maps.Copy(b.add.pinyin, ov.add.pinyin)
		maps.Copy(b.byFRN, ov.byFRN)
		for j := range b.add.entries {
			if b.add.entries[j].flags&flagGone == 0 {
				b.attach(loc(b.add.entries[j].parent), int32(j))
			}
		}
	}
	return b
}

// attach notes that entry j of add is in the folder at parent.
func (b *builder) attach(parent loc, j int32) {
	b.kids[parent] = append(b.kids[parent], j)
	if parent.isBase() {
		i := parent.base()
		if at, found := slices.BinarySearch(b.attached, i); !found {
			b.attached = slices.Insert(b.attached, at, i)
		}
	}
}

func (b *builder) isDead(i int32) bool { return b.dead[i>>6]>>(uint(i)&63)&1 != 0 }

// setDead sets the bits of the entries lo to hi of the base.
func (b *builder) setDead(lo, hi int32) {
	for i := lo; i < hi; {
		w, bit := i>>6, uint(i)&63
		if bit == 0 && i+64 <= hi {
			b.nDead += 64 - bits.OnesCount64(b.dead[w])
			b.dead[w] = ^uint64(0)
			i += 64
			continue
		}
		if b.dead[w]>>bit&1 == 0 {
			b.dead[w] |= 1 << bit
			b.nDead++
		}
		i++
	}
}

// lookup finds the live entry of a file by its reference number: in the
// added entries first, as one that was moved or renamed is both there and,
// dead, in the base.
func (b *builder) lookup(frn uint64) (loc, bool) {
	if j, ok := b.byFRN[frn]; ok {
		return loc(j), true
	}
	if i := b.base.ntfs.find(frn); i >= 0 && !b.isDead(i) {
		return baseLoc(i), true
	}
	return 0, false
}

// at returns the segment an entry is in, and its index there.
func (b *builder) at(l loc) (*segment, int32) {
	if l.isBase() {
		return b.base, l.base()
	}
	return b.add, int32(l)
}

func (b *builder) isDir(l loc) bool {
	s, i := b.at(l)
	return s.isDir(i)
}

func (b *builder) name(l loc) string {
	s, i := b.at(l)
	return s.name(i)
}

// parentOf returns the loc of the folder of an entry.
func (b *builder) parentOf(l loc) loc {
	if l.isBase() {
		return baseLoc(b.base.entries[l.base()].parent)
	}
	return loc(b.add.entries[l].parent)
}

func (b *builder) path(l loc) string {
	s, i := b.at(l)
	return s.path(i)
}

// apply applies what a batch says of each file, in the order it was said,
// except that a file goes after its folder when the batch has the folder
// too: a folder made and renamed in the batch is not there, under the name
// its files were made in, when the first of them is.
func (b *builder) apply(items []item) {
	pending := make(map[uint64]*item, len(items))
	for i := range items {
		if !items[i].deleted() {
			pending[items[i].FRN] = &items[i]
		}
	}
	done := make(map[uint64]bool, len(items))
	var visit func(it *item)
	visit = func(it *item) {
		if done[it.FRN] {
			return
		}
		done[it.FRN] = true
		if it.deleted() {
			b.remove(it.FRN)
			return
		}
		if p, ok := pending[it.Parent]; ok {
			visit(p)
		}
		b.upsert(it)
	}
	for i := range items {
		visit(&items[i])
	}
}

// remove removes a file, and what is under it when it is a folder.
func (b *builder) remove(frn uint64) {
	if ntfs.RecordNumber(frn) == ntfs.RootRecord {
		return
	}
	if l, ok := b.lookup(frn); ok {
		b.kill(l)
	}
}

// kill removes the entry at l, and all that is under it.
func (b *builder) kill(l loc) {
	b.changed = true
	if !l.isBase() {
		b.killAdd(int32(l))
		return
	}
	i := l.base()
	end := b.base.entries[i].end // i+1 for a file
	b.setDead(i, end)
	// What was added in the folders that went.
	at, _ := slices.BinarySearch(b.attached, i)
	for _, k := range b.attached[at:] {
		if k >= end {
			break
		}
		for _, j := range b.kids[baseLoc(k)] {
			b.killAdd(j)
		}
	}
}

func (b *builder) killAdd(j int32) {
	e := &b.add.entries[j]
	if e.flags&flagGone != 0 {
		return
	}
	e.flags |= flagGone
	b.live--
	if frn := b.add.ntfs.frn[j]; b.byFRN[frn] == j {
		delete(b.byFRN, frn)
	}
	for _, k := range b.kids[loc(j)] {
		b.killAdd(k)
	}
}

// insert adds a file in the folder at parent, and returns where it is.
func (b *builder) insert(it *item, parent loc) loc {
	b.changed = true
	p := packer{seg: b.add}
	j := p.addNew(string(it.Name), it.Attr&ntfs.AttrDirectory != 0, 0, int32(parent))
	b.add.ntfs.frn = append(b.add.ntfs.frn, it.FRN)
	b.byFRN[it.FRN] = j
	b.live++
	b.attach(parent, j)
	return loc(j)
}

// moved is an entry that goes with a folder that is renamed or moved: it is
// copied under the folder's new entry.
type moved struct {
	src    *segment
	idx    int32
	self   loc // where it is now
	parent loc // the folder it is in now
}

// gather lists the live entries under the folder at l, a folder before what
// is in it.
func (b *builder) gather(l loc) []moved {
	out := b.gatherKids(l, nil)
	if !l.isBase() {
		return out
	}
	i := l.base()
	end := b.base.entries[i].end
	for k := i + 1; k < end; {
		if b.isDead(k) {
			k = b.base.entries[k].end // a folder that is dead is dead with all it holds
			continue
		}
		out = append(out, moved{b.base, k, baseLoc(k), baseLoc(b.base.entries[k].parent)})
		out = b.gatherKids(baseLoc(k), out)
		k++
	}
	return out
}

func (b *builder) gatherKids(parent loc, out []moved) []moved {
	for _, j := range b.kids[parent] {
		if b.add.entries[j].flags&flagGone != 0 {
			continue
		}
		out = append(out, moved{b.add, j, loc(j), parent})
		out = b.gatherKids(loc(j), out)
	}
	return out
}

// copyUnder copies the entries of a folder that was renamed or moved, from
// where it was to under its new entry.
func (b *builder) copyUnder(list []moved, from, to loc) {
	newOf := map[loc]loc{from: to}
	for _, m := range list {
		parent, ok := newOf[m.parent]
		if !ok {
			continue // not under what was copied: nothing of a folder that is a tree
		}
		frn := m.src.ntfs.frn[m.idx]
		p := packer{seg: b.add}
		j := p.copyEntry(m.src, m.idx, int32(parent))
		b.add.entries[j].flags &^= flagGone
		b.add.ntfs.frn = append(b.add.ntfs.frn, frn)
		b.byFRN[frn] = j
		b.live++
		b.attach(parent, j)
		newOf[m.self] = loc(j)
	}
}

// upsert applies a record that says what a file is now: its name, folder and
// attributes. Applied twice, or after the base already had it, it changes
// nothing, which is what lets a listing of the volume be followed by the
// journal from before it began.
func (b *builder) upsert(it *item) {
	if ntfs.RecordNumber(it.FRN) == ntfs.RootRecord {
		return
	}
	parent, ok := b.lookup(it.Parent)
	dir := it.Attr&ntfs.AttrDirectory != 0
	if !ok || !b.isDir(parent) || !b.f.keepRecord(it.Entry) || !b.keepUnder(it, parent, dir) {
		// In a folder that is left out, or that the index does not have,
		// hidden by a name or an attribute, a link: not indexed.
		b.remove(it.FRN)
		return
	}
	cur, exists := b.lookup(it.FRN)
	if exists && b.isDir(cur) == dir && b.name(cur) == string(it.Name) && b.parentOf(cur) == parent {
		return // a change that is none to the index, or a replay
	}
	var list []moved
	if exists {
		if b.isDir(cur) {
			list = b.gather(cur)
		}
		b.kill(cur)
	}
	l := b.insert(it, parent)
	b.copyUnder(list, cur, l)
	if !exists && dir && it.reasons&ntfs.ReasonCreate == 0 {
		// A folder that was not made now but came in, from where it was
		// left out or hidden: what is in it was never indexed, and the
		// journal does not mention it.
		b.rescan = true
	}
}

// keepUnder reports whether the file of it is indexed in the folder at
// parent, by what depends on where it is: a folder that is left out by its
// path, one that is indexed by its name alone, the folders that are links.
func (b *builder) keepUnder(it *item, parent loc, dir bool) bool {
	if len(b.f.closed) > 0 && b.f.isClosed(b.path(parent)) {
		return false // the folder is indexed by its name alone
	}
	if !dir {
		return true
	}
	if it.Attr&ntfs.AttrReparse != 0 {
		// A junction, a mount point or a link to a folder: what it points to
		// is indexed where it is. A folder OneDrive keeps online is a
		// reparse point too, but the journal has not told what is in it by
		// the time it says the folder is made: the next listing finds it.
		return false
	}
	name := string(it.Name)
	path := filepath.Join(b.path(parent), name)
	return !b.f.skipDir(path, name, parent == baseLoc(0)) && b.vis.listable(path, it.SecurityID)
}

// finish returns the overlay of the changes made so far. prev is the
// overlay the builder began from, and appended the batches it applied, which
// a compaction replays. It returns prev itself when nothing changed, which
// is nil for a layer that had no overlay.
func (b *builder) finish(prev *overlay, appended [][]item) *overlay {
	if !b.changed {
		return prev
	}
	return &overlay{
		dead:    b.dead,
		nDead:   b.nDead,
		add:     b.add,
		byFRN:   b.byFRN,
		live:    b.live,
		batches: append(slices.Clone(b.batches), appended...),
	}
}

// applyChanges applies the changes of the journal to a layer, which it does
// not change, and returns the overlay that follows. rescan says a folder
// came in that only listing the volume again can fill. vis, when not nil,
// says which folders the user may list.
func applyChanges(l layer, f *filter, vis *visibility, changes []ntfs.Change) (ov *overlay, rescan bool) {
	items := coalesce(changes)
	b := newBuilder(l, f, vis)
	b.apply(items)
	return b.finish(l.ov, [][]item{items}), b.rescan
}

// replay applies batches kept from before to a layer, the segment a
// compaction made, to make the overlay of what happened while it was made.
func replay(l layer, f *filter, vis *visibility, batches [][]item) (ov *overlay, rescan bool) {
	b := newBuilder(l, f, vis)
	for _, items := range batches {
		b.apply(items)
	}
	return b.finish(l.ov, batches), b.rescan
}

// check makes sure a layer holds what it should, for tests: the overlay's
// numbers add up, every live entry is in a folder that is alive, and a
// folder that is dead is dead with all it holds.
func (l layer) check() error {
	ov := l.ov
	if ov == nil {
		return nil
	}
	base, add := l.seg, ov.add
	isDead := func(i int32) bool { return ov.dead[i>>6]>>(uint(i)&63)&1 != 0 }
	dead := 0
	for i := range base.entries {
		if isDead(int32(i)) {
			dead++
			if e := base.entries[i]; e.flags&flagDir != 0 {
				for k := int32(i); k < e.end; k++ {
					if !isDead(k) {
						return fmt.Errorf("a folder is dead, and entry %d in it is not", k)
					}
				}
			}
			continue
		}
		if i > 0 && isDead(base.entries[i].parent) {
			return fmt.Errorf("entry %d is alive in a folder that is dead", i)
		}
	}
	if dead != ov.nDead {
		return fmt.Errorf("%d bits are set, and the overlay says %d", dead, ov.nDead)
	}
	live := 0
	for j, e := range add.entries {
		p := loc(e.parent)
		gone := e.flags&flagGone != 0
		if p.isBase() {
			k := p.base()
			if int(k) >= len(base.entries) || base.entries[k].flags&flagDir == 0 {
				return fmt.Errorf("added entry %d is in %d, which is no folder of the base", j, k)
			}
			if !gone && isDead(k) {
				return fmt.Errorf("added entry %d is alive in a folder of the base that is dead", j)
			}
		} else {
			if int(p) >= j || !add.isDir(int32(p)) {
				return fmt.Errorf("added entry %d is in %d, which is no folder before it", j, p)
			}
			if !gone && add.entries[p].flags&flagGone != 0 {
				return fmt.Errorf("added entry %d is alive in a folder that is gone", j)
			}
		}
		if gone {
			continue
		}
		live++
		if got, ok := ov.byFRN[add.ntfs.frn[j]]; !ok || got != int32(j) {
			return fmt.Errorf("added entry %d is not found by its reference number", j)
		}
	}
	if live != ov.live || len(ov.byFRN) != ov.live {
		return fmt.Errorf("%d added entries are alive, the overlay says %d, and finds %d", live, ov.live, len(ov.byFRN))
	}
	if len(add.ntfs.frn) != len(add.entries) {
		return fmt.Errorf("%d reference numbers for %d added entries", len(add.ntfs.frn), len(add.entries))
	}
	return nil
}
