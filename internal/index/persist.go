package index

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"path/filepath"
	"slices"
	"strings"

	"github.com/carloscage2026/quicklaunch/internal/match"
	"github.com/carloscage2026/quicklaunch/internal/ntfs"
)

// The snapshot file: the magic and the format's version, then each
// segment (the hash of the options it was scanned with, its root, its text
// and its entries, and for one listed from an NTFS volume the volume's
// journal and the reference number of each entry), and the CRC-32 of all of
// it. A file of another version or that fails its checks is ignored, as is
// a segment of other options, and their roots are scanned again. Version 3
// added the NTFS block: the files of version 2 are not read.
const (
	snapshotMagic   = "QLIX"
	snapshotVersion = 3
	entrySize       = 29 // the bytes of an entry in the file
)

// ErrCorrupt is returned for a snapshot file that does not hold what it
// says.
var ErrCorrupt = errors.New("index: the snapshot is corrupt")

// errOtherVersion is returned for a snapshot of another format, which is
// no error but is not used.
var errOtherVersion = errors.New("index: the snapshot is of another version")

// rootHash identifies what decides what a scan of root takes: the system,
// the names left out, hidden files, and the folders left out or closed in
// it. A segment scanned with others is scanned again; those of other roots
// do not count, so a drive plugged in, which is closed without Full Disk
// Access, scans nothing again.
func rootHash(opts Options, goos, root string) [32]byte {
	fold := goos == "darwin" || goos == "windows"
	inRoot := func(paths []string) []string {
		var out []string
		for _, p := range paths {
			if p != "" && within(filepath.Clean(p), root, fold) {
				out = append(out, strings.ToLower(filepath.Clean(p)))
			}
		}
		slices.Sort(out)
		return out
	}
	names := make([]string, 0, len(opts.ExcludeNames))
	for _, n := range opts.ExcludeNames {
		names = append(names, strings.ToLower(n))
	}
	slices.Sort(names)
	b, _ := json.Marshal(struct { // marshaling strings, bools and slices cannot fail
		GOOS                          string
		Exclude, ExcludeNames, Closed []string
		Hidden                        bool
	}{goos, inRoot(opts.Exclude), names, inRoot(opts.Closed), opts.Hidden})
	return sha256.Sum256(b)
}

// encode writes the segments as a snapshot file.
func encode(segs []*segment) []byte {
	size := len(snapshotMagic) + 4 + 4 + 4
	for _, s := range segs {
		size += 32 + 12 + len(s.root) + len(s.text) + len(s.entries)*entrySize + 1
		if s.ntfs != nil {
			size += 24 + len(s.ntfs.frn)*8
		}
	}
	b := make([]byte, 0, size)
	b = append(b, snapshotMagic...)
	b = binary.LittleEndian.AppendUint32(b, snapshotVersion)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(segs)))
	for _, s := range segs {
		b = append(b, s.hash[:]...)
		b = binary.LittleEndian.AppendUint32(b, uint32(len(s.root)))
		b = append(b, s.root...)
		b = binary.LittleEndian.AppendUint32(b, uint32(len(s.text)))
		b = append(b, s.text...)
		b = binary.LittleEndian.AppendUint32(b, uint32(len(s.entries)))
		for _, e := range s.entries {
			b = binary.LittleEndian.AppendUint64(b, uint64(e.mtime))
			b = binary.LittleEndian.AppendUint32(b, e.nameOff)
			b = binary.LittleEndian.AppendUint32(b, e.normOff)
			b = binary.LittleEndian.AppendUint16(b, e.nameLen)
			b = binary.LittleEndian.AppendUint16(b, e.normLen)
			b = binary.LittleEndian.AppendUint32(b, uint32(e.parent))
			b = binary.LittleEndian.AppendUint32(b, uint32(e.end))
			b = append(b, e.flags)
		}
		if m := s.ntfs; m != nil {
			b = append(b, 1)
			b = binary.LittleEndian.AppendUint64(b, m.journalID)
			b = binary.LittleEndian.AppendUint64(b, m.serial)
			b = binary.LittleEndian.AppendUint64(b, uint64(m.cursor))
			for _, frn := range m.frn {
				b = binary.LittleEndian.AppendUint64(b, frn)
			}
		} else {
			b = append(b, 0)
		}
	}
	return binary.LittleEndian.AppendUint32(b, crc32.ChecksumIEEE(b))
}

// reader reads a snapshot file, failing on reads past its end.
type reader struct {
	b   []byte
	err error
}

func (r *reader) take(n int) []byte {
	if r.err != nil || n < 0 || n > len(r.b) {
		r.err = ErrCorrupt
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *reader) u32() uint32 {
	if b := r.take(4); b != nil {
		return binary.LittleEndian.Uint32(b)
	}
	return 0
}

func (r *reader) u64() uint64 {
	if b := r.take(8); b != nil {
		return binary.LittleEndian.Uint64(b)
	}
	return 0
}

// decode reads a snapshot file into segments. Every offset and index is
// checked, so a corrupt file fails rather than panics.
func decode(data []byte) ([]*segment, error) {
	if len(data) < len(snapshotMagic)+4+4+4 || string(data[:4]) != snapshotMagic {
		return nil, ErrCorrupt
	}
	body, sum := data[:len(data)-4], binary.LittleEndian.Uint32(data[len(data)-4:])
	if crc32.ChecksumIEEE(body) != sum {
		return nil, ErrCorrupt
	}
	r := &reader{b: body[4:]}
	if r.u32() != snapshotVersion {
		return nil, errOtherVersion
	}
	n := r.u32()
	var segs []*segment
	for range n {
		if r.err != nil {
			break
		}
		var h [32]byte
		copy(h[:], r.take(32))
		root := string(r.take(int(r.u32())))
		text := slices.Clone(r.take(int(r.u32())))
		count := r.u32()
		raw := r.take(int(count) * entrySize)
		if r.err != nil || count == 0 || int(count)*entrySize != len(raw) {
			return nil, ErrCorrupt
		}
		seg := &segment{root: root, hash: h, text: text, entries: make([]entry, count), pinyin: map[int32]*match.Pinyin{}}
		for i := range seg.entries {
			p := raw[i*entrySize:]
			seg.entries[i] = entry{
				mtime:   int64(binary.LittleEndian.Uint64(p)),
				nameOff: binary.LittleEndian.Uint32(p[8:]),
				normOff: binary.LittleEndian.Uint32(p[12:]),
				nameLen: binary.LittleEndian.Uint16(p[16:]),
				normLen: binary.LittleEndian.Uint16(p[18:]),
				parent:  int32(binary.LittleEndian.Uint32(p[20:])),
				end:     int32(binary.LittleEndian.Uint32(p[24:])),
				flags:   p[28],
			}
		}
		if err := seg.check(); err != nil {
			return nil, err
		}
		switch flag := r.take(1); {
		case flag == nil:
			return nil, ErrCorrupt
		case flag[0] == 1:
			m := &ntfsMeta{journalID: r.u64(), serial: r.u64(), cursor: int64(r.u64())}
			frns := r.take(int(count) * 8)
			if r.err != nil {
				return nil, r.err
			}
			m.frn = make([]uint64, count)
			for i := range m.frn {
				m.frn[i] = binary.LittleEndian.Uint64(frns[i*8:])
			}
			m.byRecord = sortedByRecord(m.frn)
			seg.ntfs = m
			if err := seg.checkNTFS(); err != nil {
				return nil, err
			}
		case flag[0] != 0:
			return nil, ErrCorrupt
		}
		for i, e := range seg.entries {
			if e.flags&flagHan != 0 {
				seg.pinyin[int32(i)] = match.ToPinyin(seg.str(e.normOff, e.normLen))
			}
		}
		segs = append(segs, seg)
	}
	if r.err != nil || len(r.b) != 0 {
		return nil, ErrCorrupt
	}
	return segs, nil
}

// check makes sure a decoded segment is a tree whose names are in its
// text: entries in pre-order, each inside its parent's subtree.
func (s *segment) check() error {
	n := int64(len(s.entries))
	for i, e := range s.entries {
		if int64(e.nameOff)+int64(e.nameLen) > int64(len(s.text)) || int64(e.normOff)+int64(e.normLen) > int64(len(s.text)) {
			return fmt.Errorf("%w: entry %d names text past its end", ErrCorrupt, i)
		}
		if int64(e.end) <= int64(i) || int64(e.end) > n {
			return fmt.Errorf("%w: entry %d ends at %d", ErrCorrupt, i, e.end)
		}
		if i == 0 {
			if e.parent != -1 || e.end != int32(n) || e.flags&flagDir == 0 {
				return fmt.Errorf("%w: the root is not a folder holding the rest", ErrCorrupt)
			}
			continue
		}
		if e.parent < 0 || int(e.parent) >= i || s.entries[e.parent].flags&flagDir == 0 || e.end > s.entries[e.parent].end {
			return fmt.Errorf("%w: entry %d is outside its parent", ErrCorrupt, i)
		}
		if e.flags&flagDir == 0 && e.end != int32(i)+1 {
			return fmt.Errorf("%w: file %d holds entries", ErrCorrupt, i)
		}
	}
	// Children follow each other: a folder's first child comes right after
	// it, and each child's subtree is followed by its next sibling or by
	// the end of the parent's.
	for i, e := range s.entries {
		if e.flags&flagDir == 0 {
			continue
		}
		for c := int32(i) + 1; c < e.end; c = s.entries[c].end {
			if s.entries[c].parent != int32(i) {
				return fmt.Errorf("%w: entry %d is not a child of %d", ErrCorrupt, c, i)
			}
		}
	}
	return nil
}

// checkNTFS makes sure the reference numbers of a decoded segment are those
// of a volume's file table: the root folder's first, and none twice, as
// each record is one file.
func (s *segment) checkNTFS() error {
	m := s.ntfs
	if len(m.frn) != len(s.entries) || len(m.byRecord) != len(s.entries) {
		return fmt.Errorf("%w: %d reference numbers for %d entries", ErrCorrupt, len(m.frn), len(s.entries))
	}
	if ntfs.RecordNumber(m.frn[0]) != ntfs.RootRecord {
		return fmt.Errorf("%w: the root is not the volume's root folder", ErrCorrupt)
	}
	for k := 1; k < len(m.byRecord); k++ {
		if recordOrder(m.frn[m.byRecord[k-1]], m.frn[m.byRecord[k]]) == 0 {
			return fmt.Errorf("%w: two entries are of the record %d", ErrCorrupt, ntfs.RecordNumber(m.frn[m.byRecord[k]]))
		}
	}
	return nil
}
