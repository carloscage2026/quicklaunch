package index

import (
	"bytes"
	"cmp"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"

	"github.com/carloscage2026/quicklaunch/internal/ntfs"
)

// ntfsMeta is what a segment listed from an NTFS volume's file table keeps
// of the volume: who each entry is there, and where in the volume's
// journal the segment is as of, so the changes since can be read.
type ntfsMeta struct {
	// frn is the reference number of each entry, by index: 48 bits of the
	// number of its MFT record and 16 of a sequence number.
	frn []uint64
	// byRecord holds the indexes of the entries in the order of their
	// record numbers, which is the order the file table lists them in: a
	// lookup by reference number is a binary search in it, not a map of a
	// million entries.
	byRecord []int32
	// journalID and serial name the journal and the volume the cursor is
	// of: under others it means nothing.
	journalID, serial uint64
	// cursor is the position in the journal the segment is as of: what the
	// journal holds from there on is what the segment does not.
	cursor int64
}

// recordOrder compares two reference numbers by the number of their
// records, which is the order of the file table.
func recordOrder(a, b uint64) int {
	return cmp.Compare(ntfs.RecordNumber(a), ntfs.RecordNumber(b))
}

// find returns the index of the entry frn names, -1 when there is none or
// its sequence number differs: a reference to a record freed and used again
// since is to a file that is gone.
func (m *ntfsMeta) find(frn uint64) int32 {
	i, ok := slices.BinarySearchFunc(m.byRecord, frn, func(e int32, want uint64) int { return recordOrder(m.frn[e], want) })
	if !ok || m.frn[m.byRecord[i]] != frn {
		return -1
	}
	return m.byRecord[i]
}

// sortedByRecord returns the indexes of frn, in the order of their record
// numbers.
func sortedByRecord(frn []uint64) []int32 {
	order := make([]int32, len(frn))
	for i := range order {
		order[i] = int32(i)
	}
	slices.SortFunc(order, func(a, b int32) int { return recordOrder(frn[a], frn[b]) })
	return order
}

// firstUserRecord is the number of the first MFT record that is no
// metadata of the file system: the records before it are $MFT, $LogFile,
// $Extend and the like, which the system hides from every listing, and the
// root folder is the one of them that is a folder like others.
const firstUserRecord = 24

// keepRecord reports whether a file or a folder of an NTFS volume is
// indexed, by what its name and attributes say. It is the decision a scan
// of folders makes of each entry of a listing (scanner.child), so both ways
// of listing a drive index the same names: names that start with a dot and
// those the system or the user hides are left out unless Hidden is set.
// What depends on where the folder is (skipDir) is decided as the tree is
// made.
func (f *filter) keepRecord(e ntfs.Entry) bool {
	rec := ntfs.RecordNumber(e.FRN)
	if rec == ntfs.RootRecord {
		return true
	}
	if rec < firstUserRecord {
		return false
	}
	if f.hidden {
		return true
	}
	return !bytes.HasPrefix(e.Name, []byte(".")) && e.Attr&(ntfs.AttrHidden|ntfs.AttrSystem) == 0
}

// flat holds the records of a volume as a listing gives them, in columns:
// no pointer and no string of their own, so a million records are a few
// big arrays the collector does not look into. It is the tree's input.
type flat struct {
	frn, parent []uint64
	attr, sec   []uint32
	nameOff     []uint32
	nameLen     []uint16
	names       []byte
	// unordered is set when a record came whose number is not above the
	// one before: the file table lists them in the order of their numbers,
	// and if it did not, they are sorted before they are used.
	unordered bool
}

func newFlat(sizeHint int) *flat {
	return &flat{
		frn:     make([]uint64, 0, sizeHint),
		parent:  make([]uint64, 0, sizeHint),
		attr:    make([]uint32, 0, sizeHint),
		sec:     make([]uint32, 0, sizeHint),
		nameOff: make([]uint32, 0, sizeHint),
		nameLen: make([]uint16, 0, sizeHint),
		names:   make([]byte, 0, sizeHint*16),
	}
}

func (fl *flat) len() int { return len(fl.frn) }

// add appends a record, copying its name.
func (fl *flat) add(e ntfs.Entry) {
	if n := len(fl.frn); n > 0 && recordOrder(e.FRN, fl.frn[n-1]) <= 0 {
		fl.unordered = true
	}
	name := e.Name[:min(len(e.Name), 1<<16-1)]
	fl.frn = append(fl.frn, e.FRN)
	fl.parent = append(fl.parent, e.Parent)
	fl.attr = append(fl.attr, e.Attr)
	fl.sec = append(fl.sec, e.SecurityID)
	fl.nameOff = append(fl.nameOff, uint32(len(fl.names)))
	fl.nameLen = append(fl.nameLen, uint16(len(name)))
	fl.names = append(fl.names, name...)
}

// name returns the name of record i, a view of fl's text.
func (fl *flat) name(i int32) []byte {
	off := fl.nameOff[i]
	return fl.names[off : off+uint32(fl.nameLen[i])]
}

// sort puts the records in the order of their numbers, and keeps the last
// of those that share one: nothing a volume lists does, and a record listed
// twice is the one the file table changed while it was read.
func (fl *flat) sort() {
	order := make([]int32, fl.len())
	for i := range order {
		order[i] = int32(i)
	}
	slices.SortStableFunc(order, func(a, b int32) int { return recordOrder(fl.frn[a], fl.frn[b]) })
	out := newFlat(fl.len())
	for k, i := range order {
		if k+1 < len(order) && recordOrder(fl.frn[i], fl.frn[order[k+1]]) == 0 {
			continue
		}
		out.add(ntfs.Entry{FRN: fl.frn[i], Parent: fl.parent[i], Attr: fl.attr[i], SecurityID: fl.sec[i], Name: fl.name(i)})
	}
	*fl = *out
}

// find returns the index of the record frn names, -1 when there is none or
// its sequence number differs.
func (fl *flat) find(frn uint64) int32 {
	i, ok := slices.BinarySearchFunc(fl.frn, frn, recordOrder)
	if !ok || fl.frn[i] != frn {
		return -1
	}
	return int32(i)
}

var errNoVolumeRoot = errors.New("index: the volume's file table has no root folder")

// tree packs the records into the segment of root, the folder they are the
// drive of, with the folders left out that the filter says, and those vis says
// the user cannot list, and the entries
// in the order a scan of folders gives them: depth first, the names of a
// folder in order. Records whose folder is not listed, or is another
// record by now, are orphans, and are not in it. hash is the options root
// was listed with.
func (fl *flat) tree(root string, hash [32]byte, f *filter, vis *visibility) (*segment, error) {
	if fl.unordered {
		fl.sort()
	}
	n := fl.len()
	// The root folder is the record 5. Its sequence number is not relied on.
	i, ok := slices.BinarySearchFunc(fl.frn, uint64(ntfs.RootRecord), recordOrder)
	if !ok {
		return nil, errNoVolumeRoot
	}
	top := int32(i)

	// The children of each folder, as a counting sort: kids[start[p]:start[p+1]]
	// are those of p, by name.
	start := make([]int32, n+1)
	parentOf := make([]int32, n)
	for i := range n {
		p := fl.find(fl.parent[i])
		if p == int32(i) {
			p = -1 // the root is its own parent
		}
		parentOf[i] = p
		if p >= 0 {
			start[p+1]++
		}
	}
	for i := range n {
		start[i+1] += start[i]
	}
	kids := make([]int32, start[n])
	next := slices.Clone(start[:n])
	for i, p := range parentOf {
		if p >= 0 {
			kids[next[p]] = int32(i)
			next[p]++
		}
	}
	parentOf, next = nil, nil
	for p := range n {
		if k := kids[start[p]:start[p+1]]; len(k) > 1 {
			slices.SortFunc(k, func(a, b int32) int { return bytes.Compare(fl.name(a), fl.name(b)) })
		}
	}

	p := newPacker(root, hash, n/2)
	meta := &ntfsMeta{frn: make([]uint64, 0, n/2)}
	entOf := make([]int32, n) // the entry each record became, -1 for those left out
	for i := range entOf {
		entOf[i] = -1
	}
	add := func(k int32, name string, dir bool, parent int32) int32 {
		ent := p.addNew(name, dir, 0, parent)
		meta.frn = append(meta.frn, fl.frn[k])
		entOf[k] = ent
		return ent
	}

	type frame struct {
		lo, hi int32 // the children not yet looked at, in kids
		ent    int32 // the entry of the folder
		path   string
	}
	rootEnt := add(top, filepath.Base(root), true, -1)
	stack := []frame{{start[top], start[top+1], rootEnt, root}}
	for len(stack) > 0 {
		fr := &stack[len(stack)-1]
		if fr.lo == fr.hi { // the children are done: close the folder's subtree range
			p.seg.entries[fr.ent].end = int32(len(p.seg.entries))
			stack = stack[:len(stack)-1]
			continue
		}
		k := kids[fr.lo]
		fr.lo++
		parentEnt, parentPath, atTop := fr.ent, fr.path, len(stack) == 1
		name := unsafeString(fl.name(k))
		if fl.attr[k]&ntfs.AttrDirectory == 0 {
			add(k, name, false, parentEnt)
			continue
		}
		hasKids := start[k+1] > start[k]
		if fl.attr[k]&ntfs.AttrReparse != 0 && !hasKids {
			// A junction, a mount point or a link to a folder: what it points to
			// is indexed where it is, and following it could loop. A folder
			// that OneDrive keeps online is a reparse point too, and has what is
			// in it, which the file table lists.
			continue
		}
		path := filepath.Join(parentPath, name)
		if f.skipDir(path, name, atTop) || !vis.listable(path, fl.sec[k]) {
			continue
		}
		ent := add(k, name, true, parentEnt)
		if hasKids && !f.isClosed(path) {
			stack = append(stack, frame{start[k], start[k+1], ent, path})
		}
	}

	meta.byRecord = make([]int32, 0, len(meta.frn))
	for _, ent := range entOf { // the order of the records
		if ent >= 0 {
			meta.byRecord = append(meta.byRecord, ent)
		}
	}
	p.seg.ntfs = meta
	return p.seg, nil
}

// scanVolume lists the root of j from its volume's file table, when Volumes
// opens it, and returns the segment with the volume, which stays open for
// the journal to be read from. It returns nil, nil, nil when Volumes does
// not open it, and the root is walked: a volume that is not NTFS, that has
// no journal, that the process may not read, or whose listing failed. It
// returns the context's error when the scan was stopped.
func (x *Index) scanVolume(j *work) (*segment, ntfs.Source, *visibility, error) {
	if x.cfg.Volumes == nil {
		return nil, nil, nil, nil
	}
	src, err := x.cfg.Volumes.Open(j.ctx, j.r.path, j.opts.NTFS)
	if err != nil {
		return nil, nil, nil, x.walkInstead(j, err)
	}
	kept := false
	defer func() {
		if !kept {
			src.Close() // nothing to do with a failure to close what was read
		}
	}()
	// The journal's end first: what changes while the volume is listed is
	// then in what the journal says from there, and read again, whether the
	// listing saw it or not.
	jr, err := src.Journal(j.ctx)
	if err != nil {
		return nil, nil, nil, x.walkInstead(j, err)
	}
	f := newFilter(j.opts, x.cfg.GOOS)
	fl := newFlat(1 << 16)
	err = src.Enumerate(j.ctx, func(e ntfs.Entry) error {
		if !f.keepRecord(e) {
			return nil
		}
		fl.add(e)
		if total := x.found.Add(1); total%progressEvery == 0 {
			x.cfg.OnChange()
		}
		return nil
	})
	if err != nil {
		return nil, nil, nil, x.walkInstead(j, err)
	}
	vis := x.visibilityOf(src)
	seg, err := fl.tree(j.r.path, j.hash, f, vis)
	if err != nil {
		return nil, nil, nil, x.walkInstead(j, err)
	}
	seg.ntfs.journalID, seg.ntfs.serial, seg.ntfs.cursor = jr.ID, jr.Serial, jr.Next
	kept = true
	return seg, src, vis, nil
}

// visibilityOf returns what says which folders of a volume the user may list,
// nil when src reads no more than the user may see.
func (x *Index) visibilityOf(src ntfs.Source) *visibility {
	if !ntfs.IsRestricted(src) {
		return nil
	}
	return newVisibility(x.cfg.Probe)
}

// walkInstead says what a volume that could not be read means: the root is
// walked, and nothing is returned for it. What stopped the scan is
// returned, which ends it.
func (x *Index) walkInstead(j *work, err error) error {
	if stopped := j.ctx.Err(); stopped != nil {
		return stopped
	}
	x.noteWhy(j.r, err)
	if errors.Is(err, ntfs.ErrUnavailable) {
		slog.Debug("a volume is not read from its file table, walking its folders", "err", err)
	} else {
		slog.Warn("reading a volume's file table failed, walking its folders", "err", err)
	}
	return nil
}

// noteWhy remembers why a root was not read from its volume, if it is
// something to tell the user: that the prompt was declined, that the account
// cannot elevate, that there is no journal, that the helper is gone. A drive
// that is not NTFS, or not a drive of the computer, is no reason to tell.
func (x *Index) noteWhy(r *root, err error) {
	x.mu.Lock()
	r.volumeErr = err
	x.mu.Unlock()
	why := NTFSOff
	switch {
	case errors.Is(err, ntfs.ErrDeclined):
		why = NTFSDeclined
	case errors.Is(err, ntfs.ErrStandardUser):
		why = NTFSStandardUser
	case errors.Is(err, ntfs.ErrNoJournal):
		why = NTFSNoJournal
	case errors.Is(err, ntfs.ErrHelperLost):
		why = NTFSLost
	default:
		return
	}
	x.mu.Lock()
	changed := x.ntfsWhy != why
	x.ntfsWhy = why
	x.mu.Unlock()
	if changed {
		x.cfg.OnChange()
	}
}
