// Package ntfstest is an NTFS volume in memory, for the tests of the code
// that reads one. A test makes folders and files, renames and removes
// them, and the volume keeps what NTFS would: the records of its master
// file table, with their reference numbers and the sequence numbers that
// change as a record is used again, and a change journal, whose records
// are bytes laid out as the system lays them out.
//
// The volume answers the control codes of ntfs.Device as the system does,
// down to the buffers: the enumeration comes in pages that end where the
// buffer does, a read of the journal returns the changes that match its
// mask and says where to go on, waits when it has none, and fails when the
// position it is given is one the journal no longer holds. So the code
// around DeviceIoControl, which only runs on Windows, runs here, and the
// parser reads the bytes it will meet.
package ntfstest

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/carloscage2026/quicklaunch/internal/ntfs"
)

// firstUserRecord is the number of the first record a file made after the
// volume was formatted gets: those before it are NTFS's own.
const firstUserRecord = 64

// Reasons of USN records that the index does not ask the journal for.
const (
	ReasonDataOverwrite uint32 = 0x00000001
	ReasonClose         uint32 = 0x80000000
)

// RootFRN is the reference number of the volume's root folder.
const RootFRN = uint64(ntfs.RootRecord)<<48 | ntfs.RootRecord

const recordMask = 1<<48 - 1

// record is a file or a folder of the volume, one record of its MFT.
type record struct {
	num    uint64
	seq    uint16
	parent uint64 // the folder's reference number
	name   string
	attr   uint32
	secID  uint32
	usn    int64 // the position of the last journal record about it, 0 for none
}

func (r *record) frn() uint64 { return uint64(r.seq)<<48 | r.num }
func (r *record) dir() bool   { return r.attr&ntfs.AttrDirectory != 0 }

// logged is a record of the journal, as the bytes a read returns.
type logged struct {
	usn    int64
	reason uint32
	b      []byte
}

// Volume is an NTFS volume. Set its fields before the first use; its
// methods are safe for concurrent use.
type Volume struct {
	// Clock times the waits of the journal reads; nil is the system's.
	Clock interface {
		After(time.Duration) <-chan time.Time
	}
	// NoReuse keeps the number of a removed file's record from being used
	// again, which real volumes do, the lowest free one first.
	NoReuse bool
	// Cumulative makes the record of a rename's new name carry the reason
	// of the old name too, as the record that closes a file does: the
	// reasons of a file add up from when it was opened.
	Cumulative bool
	// V3 makes the volume write its records as USN_RECORD_V3, which the
	// system does for programs that ask for them, whatever they are asked.
	V3 bool
	// Inject, when set, is called before each control code runs: an error
	// it returns is the call's.
	Inject func(code uint32) error
	// OnWait, when set, is called each time a read of the journal is about
	// to block for a record, with its time to run out already counting, so
	// a test knows what it moves the clock under.
	OnWait func()

	mu   sync.Mutex
	recs []*record // by record number, nil for a free one
	kids map[uint64]map[string]uint64
	free []uint64
	last map[uint64]uint16 // the sequence number each freed record had

	serial      uint64
	active      bool
	journalID   uint64
	first, next int64
	log         []logged
	changed     chan struct{} // closed, and replaced, as a record is written
	silent      int
}

// New returns a volume as formatted: a root folder and a few of the
// hidden system files NTFS keeps, and an active, empty journal.
func New() *Volume {
	v := &Volume{
		recs:      make([]*record, firstUserRecord),
		kids:      map[uint64]map[string]uint64{},
		last:      map[uint64]uint16{},
		serial:    0x5eed0000cafe0001,
		active:    true,
		journalID: 0x01dc000000000001,
		first:     0x10000,
		next:      0x10000,
		changed:   make(chan struct{}),
	}
	sys := ntfs.AttrHidden | ntfs.AttrSystem
	v.put(&record{num: ntfs.RootRecord, seq: ntfs.RootRecord, parent: RootFRN, name: ".", attr: ntfs.AttrDirectory | sys})
	v.put(&record{num: 2, seq: 2, parent: RootFRN, name: "$LogFile", attr: sys, secID: 0x100})
	extend := &record{num: 11, seq: 11, parent: RootFRN, name: "$Extend", attr: ntfs.AttrDirectory | sys, secID: 0x100}
	v.put(extend)
	v.put(&record{num: 25, seq: 1, parent: extend.frn(), name: "$UsnJrnl", attr: sys, secID: 0x100})
	return v
}

// put adds r to the tables, without a record in the journal.
func (v *Volume) put(r *record) {
	for uint64(len(v.recs)) <= r.num {
		v.recs = append(v.recs, nil)
	}
	v.recs[r.num] = r
	if r.num != ntfs.RootRecord { // the root is its own parent
		v.childrenOf(r.parent & recordMask)[fold(r.name)] = r.num
	}
}

func (v *Volume) childrenOf(folder uint64) map[string]uint64 {
	m := v.kids[folder]
	if m == nil {
		m = map[string]uint64{}
		v.kids[folder] = m
	}
	return m
}

// fold is how NTFS compares names in a folder: without case.
func fold(name string) string { return strings.ToLower(name) }

func split(path string) []string {
	var out []string
	for p := range strings.SplitSeq(path, "/") {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// find returns the record at path, a slash-separated path from the root,
// nil when there is none.
func (v *Volume) find(path string) *record {
	cur := v.recs[ntfs.RootRecord]
	for _, name := range split(path) {
		if !cur.dir() {
			return nil
		}
		num, ok := v.kids[cur.num][fold(name)]
		if !ok {
			return nil
		}
		cur = v.recs[num]
	}
	return cur
}

// mustFind is find for a path that must be there.
func (v *Volume) mustFind(path string) *record {
	r := v.find(path)
	if r == nil {
		panic(fmt.Sprintf("ntfstest: no file at %q", path))
	}
	return r
}

// folder returns the record of the folder at path, making it and the
// folders above it as needed.
func (v *Volume) folder(path string) *record {
	cur := v.recs[ntfs.RootRecord]
	for _, name := range split(path) {
		num, ok := v.kids[cur.num][fold(name)]
		if !ok {
			cur = v.add(cur, name, ntfs.AttrDirectory)
			continue
		}
		cur = v.recs[num]
		if !cur.dir() {
			panic(fmt.Sprintf("ntfstest: %q is a file, not a folder", name))
		}
	}
	return cur
}

// allocate returns a free record: the lowest one that was freed, unless
// the volume does not reuse them, with the next sequence number, or the
// next one never used.
func (v *Volume) allocate() (num uint64, seq uint16) {
	if len(v.free) > 0 && !v.NoReuse {
		slices.Sort(v.free)
		num, v.free = v.free[0], v.free[1:]
		return num, v.last[num] + 1
	}
	return uint64(len(v.recs)), 1
}

// add makes a file or a folder in a folder, and writes the journal's
// records of its creation.
func (v *Volume) add(parent *record, name string, attr uint32) *record {
	if _, ok := v.kids[parent.num][fold(name)]; ok {
		panic(fmt.Sprintf("ntfstest: %q exists", name))
	}
	num, seq := v.allocate()
	r := &record{num: num, seq: seq, parent: parent.frn(), name: name, attr: attr, secID: 0x101}
	v.put(r)
	v.write(r, ntfs.ReasonCreate, r.parent, r.name)
	v.write(r, ntfs.ReasonCreate|ReasonClose, r.parent, r.name)
	return r
}

// Mkdir makes the folder at path, a slash-separated path from the root,
// and the folders above it that are not there, and returns its reference
// number.
func (v *Volume) Mkdir(path string) uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.folder(path).frn()
}

// MkdirAttr is Mkdir for a folder that has the attributes given besides.
// The folders above it are made with none.
func (v *Volume) MkdirAttr(path string, attr uint32) uint64 {
	return v.create(path, attr|ntfs.AttrDirectory)
}

// Create makes the file at path, and the folders above it that are not
// there, and returns its reference number.
func (v *Volume) Create(path string) uint64 {
	return v.create(path, 0)
}

// CreateAttr is Create for a file that has the attributes given, as
// hidden or a reparse point.
func (v *Volume) CreateAttr(path string, attr uint32) uint64 {
	return v.create(path, attr)
}

func (v *Volume) create(path string, attr uint32) uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	parts := split(path)
	if len(parts) == 0 {
		panic("ntfstest: no name to create")
	}
	parent := v.folder(strings.Join(parts[:len(parts)-1], "/"))
	return v.add(parent, parts[len(parts)-1], attr).frn()
}

// Remove removes the file, or the empty folder, at path.
func (v *Volume) Remove(path string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.remove(v.mustFind(path))
}

func (v *Volume) remove(r *record) {
	if r.num == ntfs.RootRecord {
		panic("ntfstest: the root cannot be removed")
	}
	if len(v.kids[r.num]) > 0 {
		panic(fmt.Sprintf("ntfstest: the folder %q is not empty", r.name))
	}
	v.write(r, ntfs.ReasonDelete|ReasonClose, r.parent, r.name)
	delete(v.kids[r.parent&recordMask], fold(r.name))
	delete(v.kids, r.num)
	v.recs[r.num] = nil
	v.last[r.num] = r.seq
	v.free = append(v.free, r.num)
}

// RemoveAll removes what is at path with all that is under it, the files
// first, as a recursive delete does.
func (v *Volume) RemoveAll(path string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.removeAll(v.mustFind(path))
}

func (v *Volume) removeAll(r *record) {
	for _, num := range v.kidsSorted(r.num) {
		v.removeAll(v.recs[num])
	}
	v.remove(r)
}

// kidsSorted returns the numbers of the records in a folder, in order, so
// what a test does is the same each run.
func (v *Volume) kidsSorted(folder uint64) []uint64 {
	out := make([]uint64, 0, len(v.kids[folder]))
	for _, n := range v.kids[folder] {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// Rename moves the file or folder at from to to, a path whose folder is
// there and whose name is not taken. The journal gets a record for the old
// name and one for the new.
func (v *Volume) Rename(from, to string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	r := v.mustFind(from)
	parts := split(to)
	if len(parts) == 0 {
		panic("ntfstest: no name to rename to")
	}
	parent := v.mustFind(strings.Join(parts[:len(parts)-1], "/"))
	name := parts[len(parts)-1]
	if _, taken := v.kids[parent.num][fold(name)]; taken {
		panic(fmt.Sprintf("ntfstest: %q exists", to))
	}
	for p := parent; ; p = v.recs[p.parent&recordMask] {
		if p.num == r.num {
			panic(fmt.Sprintf("ntfstest: %q cannot move into itself", from))
		}
		if p.num == ntfs.RootRecord {
			break
		}
	}
	oldParent, oldName := r.parent, r.name
	v.write(r, ntfs.ReasonRenameOld, oldParent, oldName)
	delete(v.kids[oldParent&recordMask], fold(oldName))
	r.parent, r.name = parent.frn(), name
	v.childrenOf(parent.num)[fold(name)] = r.num
	reason := ntfs.ReasonRenameNew | ReasonClose
	if v.Cumulative {
		reason |= ntfs.ReasonRenameOld
	}
	v.write(r, reason, r.parent, r.name)
}

// SetAttr sets and clears attributes of the file at path.
func (v *Volume) SetAttr(path string, set, clear uint32) {
	v.mu.Lock()
	defer v.mu.Unlock()
	r := v.mustFind(path)
	r.attr = r.attr&^clear | set
	v.write(r, ntfs.ReasonBasicInfo|ReasonClose, r.parent, r.name)
}

// SetSecurity gives the file at path another security descriptor.
func (v *Volume) SetSecurity(path string, id uint32) {
	v.mu.Lock()
	defer v.mu.Unlock()
	r := v.mustFind(path)
	r.secID = id
	v.write(r, ntfs.ReasonSecurity|ReasonClose, r.parent, r.name)
}

// Touch writes to the file at path: a change of its data, which the
// journal records and the index does not ask for.
func (v *Volume) Touch(path string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	r := v.mustFind(path)
	v.write(r, ReasonDataOverwrite|ReasonClose, r.parent, r.name)
}

// Silent runs fn with the journal off: what it does is on the volume as if
// it had always been, which is how a volume that holds files before the
// index meets it comes to be.
func (v *Volume) Silent(fn func()) {
	v.mu.Lock()
	v.silent++
	v.mu.Unlock()
	defer func() {
		v.mu.Lock()
		v.silent--
		v.mu.Unlock()
	}()
	fn()
}

// FRN returns the reference number of the file at path.
func (v *Volume) FRN(path string) uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.mustFind(path).frn()
}

// Exists reports whether there is a file at path.
func (v *Volume) Exists(path string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.find(path) != nil
}

// Len returns how many files and folders the volume holds, the root and
// those NTFS keeps for itself included.
func (v *Volume) Len() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	n := 0
	for _, r := range v.recs {
		if r != nil {
			n++
		}
	}
	return n
}

// Entry is a file or a folder as Walk reports it.
type Entry struct {
	// Path is slash separated, from the root, "" for the root itself.
	Path string
	FRN  uint64
	Attr uint32
}

// Walk returns every file and folder of the volume under the root, those
// NTFS keeps for itself included, folders before what is in them and
// each folder's entries by name.
func (v *Volume) Walk() []Entry {
	v.mu.Lock()
	defer v.mu.Unlock()
	var out []Entry
	var visit func(r *record, path string)
	visit = func(r *record, path string) {
		names := make([]string, 0, len(v.kids[r.num]))
		byName := map[string]*record{}
		for _, num := range v.kids[r.num] {
			k := v.recs[num]
			names = append(names, k.name)
			byName[k.name] = k
		}
		slices.Sort(names)
		for _, n := range names {
			k := byName[n]
			p := n
			if path != "" {
				p = path + "/" + n
			}
			out = append(out, Entry{Path: p, FRN: k.frn(), Attr: k.attr})
			if k.dir() {
				visit(k, p)
			}
		}
	}
	visit(v.recs[ntfs.RootRecord], "")
	return out
}
