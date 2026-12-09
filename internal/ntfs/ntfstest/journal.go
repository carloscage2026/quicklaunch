package ntfstest

import (
	"encoding/binary"
	"sort"
	"unicode/utf16"

	"github.com/carloscage2026/quicklaunch/internal/ntfs"
)

var le = binary.LittleEndian

// appendRecord appends a USN record as the system lays it out: a header, the
// name in UTF-16LE after it, and padding to a multiple of 8 bytes. The
// layout is written here from winioctl.h, apart from the parser's, so a
// mistake the two share is not hidden.
func appendRecord(dst []byte, v3 bool, frn, parent uint64, usn int64, reason, secID, attr uint32, name string) []byte {
	units := utf16.Encode([]rune(name))
	hdr, major := 60, uint16(2)
	if v3 {
		hdr, major = 76, 3
	}
	length := (hdr + 2*len(units) + 7) &^ 7
	start := len(dst)
	dst = append(dst, make([]byte, length)...)
	b := dst[start:]
	le.PutUint32(b[0:], uint32(length))
	le.PutUint16(b[4:], major)
	le.PutUint16(b[6:], 0)
	if v3 {
		le.PutUint64(b[8:], frn) // FILE_ID_128: the low 8 bytes, then the high
		le.PutUint64(b[24:], parent)
		le.PutUint64(b[40:], uint64(usn))
		le.PutUint64(b[48:], 0x01dc000000000000) // TimeStamp
		le.PutUint32(b[56:], reason)
		le.PutUint32(b[64:], secID)
		le.PutUint32(b[68:], attr)
		le.PutUint16(b[72:], uint16(2*len(units)))
		le.PutUint16(b[74:], uint16(hdr))
	} else {
		le.PutUint64(b[8:], frn)
		le.PutUint64(b[16:], parent)
		le.PutUint64(b[24:], uint64(usn))
		le.PutUint64(b[32:], 0x01dc000000000000) // TimeStamp
		le.PutUint32(b[40:], reason)
		le.PutUint32(b[48:], secID)
		le.PutUint32(b[52:], attr)
		le.PutUint16(b[56:], uint16(2*len(units)))
		le.PutUint16(b[58:], uint16(hdr))
	}
	for i, u := range units {
		le.PutUint16(b[hdr+2*i:], u)
	}
	return dst
}

// write adds a record to the journal for what happened to r, which has the
// attributes it has now, with the folder and name it had when it happened.
// v.mu is held.
func (v *Volume) write(r *record, reason uint32, parent uint64, name string) {
	if v.silent > 0 || !v.active {
		return
	}
	b := appendRecord(nil, v.V3, r.frn(), parent, v.next, reason, r.secID, r.attr, name)
	v.log = append(v.log, logged{usn: v.next, reason: reason, b: b})
	r.usn = v.next
	v.next += int64(len(b))
	close(v.changed)
	v.changed = make(chan struct{})
}

// Position returns where the journal starts and where the next record will
// be written, and its id.
func (v *Volume) Position() (first, next int64, id uint64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.first, v.next, v.journalID
}

// StructuralEnd returns the position after the last record that a read
// asking for the changes of structure returns: a read that waits does not
// return for the others, so it is as far as a reader can be said to have
// read.
func (v *Volume) StructuralEnd() int64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	for i := len(v.log) - 1; i >= 0; i-- {
		if l := v.log[i]; l.reason&ntfs.Structural != 0 {
			return l.usn + int64(len(l.b))
		}
	}
	return v.first
}

// SetSerial gives the volume another serial number, as another volume has:
// what was kept of the one before is not of this.
func (v *Volume) SetSerial(serial uint64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.serial = serial
}

// DeleteJournal deletes the change journal, as fsutil usn deletejournal
// does: reads of it fail until it is made again.
func (v *Volume) DeleteJournal() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.active = false
	v.log = nil
	close(v.changed)
	v.changed = make(chan struct{})
}

// CreateJournal makes the change journal, with an id other than any before:
// a position in one of them is of no use in this one. The positions go on
// from where they were.
func (v *Volume) CreateJournal() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.active = true
	v.journalID++
	v.first = v.next
	v.log = nil
}

// Truncate drops the records of the journal before usn, as a journal that
// wrapped round does when it is full. usn is the position of a record, or
// where the next will be written.
func (v *Volume) Truncate(usn int64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.boundary(usn) {
		panic("ntfstest: Truncate must cut between two records")
	}
	i := sort.Search(len(v.log), func(i int) bool { return v.log[i].usn >= usn })
	v.log = append([]logged(nil), v.log[i:]...)
	v.first = max(v.first, usn)
}

// boundary reports whether usn is where a record of the journal starts, or
// where the next will. v.mu is held.
func (v *Volume) boundary(usn int64) bool {
	if usn == v.next {
		return true
	}
	i := sort.Search(len(v.log), func(i int) bool { return v.log[i].usn >= usn })
	return i < len(v.log) && v.log[i].usn == usn
}

// collect writes into out the position to read from next and the records
// from start whose reasons match mask (and that close a file, if onlyClose
// is set), as many as fit. It returns the bytes written and how many records
// there are. v.mu is held.
func (v *Volume) collect(out []byte, start int64, mask uint32, onlyClose bool) (n, count int, err error) {
	if len(out) < 8 {
		return 0, 0, ntfs.WinError(122) // ERROR_INSUFFICIENT_BUFFER
	}
	n = 8
	pos := start // the position after the last record looked at
	i := sort.Search(len(v.log), func(i int) bool { return v.log[i].usn >= start })
	for ; i < len(v.log); i++ {
		l := v.log[i]
		if l.reason&mask != 0 && (!onlyClose || l.reason&ReasonClose != 0) {
			if n+len(l.b) > len(out) {
				if count == 0 {
					return 0, 0, ntfs.WinError(122)
				}
				pos = l.usn // the buffer is full: the next call goes on from this record
				break
			}
			n += copy(out[n:], l.b)
			count++
		}
		pos = l.usn + int64(len(l.b))
	}
	le.PutUint64(out, uint64(pos))
	return n, count, nil
}
