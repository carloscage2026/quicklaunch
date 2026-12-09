package ntfs

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"unicode/utf16"
	"unicode/utf8"
)

// The structs of winioctl.h are read and written at fixed offsets with
// encoding/binary. The system aligns USN records to 8 bytes, but a Go
// []byte does not start at an aligned address, so casting a buffer to a
// struct would be wrong on some systems and a data race on none: offsets
// are right everywhere.
var le = binary.LittleEndian

// The control codes of winioctl.h: CTL_CODE(FILE_DEVICE_FILE_SYSTEM, function, method, FILE_ANY_ACCESS).
// A wrong one fails with ERROR_INVALID_FUNCTION, which the integration
// test and tools/ntfsprobe would show on the first run.
const (
	CtlGetNTFSVolumeData uint32 = 0x00090064 // function 25, buffered
	CtlEnumUSNData       uint32 = 0x000900b3 // function 44, neither
	CtlReadUSNJournal    uint32 = 0x000900bb // function 46, neither
	CtlQueryUSNJournal   uint32 = 0x000900f4 // function 61, buffered
)

// WinError is a Windows error code, as DeviceIoControl fails with.
type WinError uint32

// The codes a volume answers with, by their names in winerror.h.
const (
	ErrorInvalidFunction         WinError = 1 // also: the file system is not NTFS
	ErrorAccessDenied            WinError = 5
	ErrorHandleEOF               WinError = 38 // the end of an enumeration
	ErrorInvalidParameter        WinError = 87
	ErrorJournalDeleteInProgress WinError = 1178
	ErrorJournalNotActive        WinError = 1179
	ErrorJournalEntryDeleted     WinError = 1181 // the position is older than what the journal keeps
)

func (e WinError) Error() string { return fmt.Sprintf("windows error %d", uint32(e)) }

// The reasons of USN records (USN_REASON_*). Structural are those the
// index asks the journal for: the creation, removal and renaming of a
// file, and what decides whether it is indexed, its attributes (hidden)
// and its rights. Data writes, the bulk of the records, are left out, and
// so is CLOSE: the record that ends a series of writes carries it, and
// would match.
const (
	ReasonCreate    uint32 = 0x00000100
	ReasonDelete    uint32 = 0x00000200
	ReasonSecurity  uint32 = 0x00000800
	ReasonRenameOld uint32 = 0x00001000
	ReasonRenameNew uint32 = 0x00002000
	ReasonBasicInfo uint32 = 0x00008000 // attributes, as hidden
	ReasonHardLink  uint32 = 0x00010000

	Structural = ReasonCreate | ReasonDelete | ReasonSecurity | ReasonRenameOld | ReasonRenameNew | ReasonBasicInfo | ReasonHardLink
)

// The attributes of files (FILE_ATTRIBUTE_*) the index looks at.
const (
	AttrHidden    uint32 = 0x00000002
	AttrSystem    uint32 = 0x00000004
	AttrDirectory uint32 = 0x00000010
	AttrReparse   uint32 = 0x00000400
)

// A file reference number is 48 bits of the number of the MFT record and
// 16 of a sequence number, which changes as the record is used for
// another file.
const recordMask = 1<<48 - 1

// RootRecord is the number of the MFT record of a volume's root folder.
const RootRecord = 5

// RecordNumber returns the number of the MFT record frn names.
func RecordNumber(frn uint64) uint64 { return frn & recordMask }

// USN_RECORD_V2 and _V3 keep the name after a header of this many bytes.
const (
	hdrV2 = 60
	hdrV3 = 76
)

var errBadRecord = errors.New("ntfs: malformed USN record")

// Record is a USN record as read: its name is UTF-16LE, a view of the
// buffer it was read from.
type Record struct {
	FRN, Parent uint64
	USN         int64
	Reason      uint32
	SecurityID  uint32
	Attr        uint32
	Name        []byte
}

// parseRecord decodes the record at the start of b and returns what
// follows it. ok is false for a record to skip: of a version this does not
// read, or whose ids are wider than NTFS's 64 bits.
func parseRecord(b []byte) (rec Record, rest []byte, ok bool, err error) {
	if len(b) < 8 {
		return rec, nil, false, errBadRecord
	}
	n := int(le.Uint32(b)) // RecordLength: always a multiple of 8
	if n < 8 || n > len(b) || n%8 != 0 {
		return rec, nil, false, errBadRecord
	}
	r, rest := b[:n:n], b[n:]
	var hdr, nameLen, nameOff int
	switch le.Uint16(r[4:]) { // MajorVersion
	case 2:
		if n < hdrV2 {
			return rec, nil, false, errBadRecord
		}
		hdr = hdrV2
		rec.FRN, rec.Parent, rec.USN = le.Uint64(r[8:]), le.Uint64(r[16:]), int64(le.Uint64(r[24:]))
		rec.Reason, rec.SecurityID, rec.Attr = le.Uint32(r[40:]), le.Uint32(r[48:]), le.Uint32(r[52:])
		nameLen, nameOff = int(le.Uint16(r[56:])), int(le.Uint16(r[58:]))
	case 3:
		if n < hdrV3 {
			return rec, nil, false, errBadRecord
		}
		if le.Uint64(r[16:]) != 0 || le.Uint64(r[32:]) != 0 { // 128-bit ids are ReFS's
			return rec, rest, false, nil
		}
		hdr = hdrV3
		rec.FRN, rec.Parent, rec.USN = le.Uint64(r[8:]), le.Uint64(r[24:]), int64(le.Uint64(r[40:]))
		rec.Reason, rec.SecurityID, rec.Attr = le.Uint32(r[56:]), le.Uint32(r[64:]), le.Uint32(r[68:])
		nameLen, nameOff = int(le.Uint16(r[72:])), int(le.Uint16(r[74:]))
	default:
		return rec, rest, false, nil
	}
	if nameLen%2 != 0 || nameOff < hdr || nameOff+nameLen > n {
		return rec, nil, false, errBadRecord
	}
	rec.Name = r[nameOff : nameOff+nameLen]
	return rec, rest, true, nil
}

// walk calls fn for each record of b, the bytes after the 8-byte position
// that DeviceIoControl puts first. Every step consumes at least 8 bytes,
// so it ends. A buffer that ends inside a record is an error: the caller
// drops the batch and lists the volume again rather than apply half of it.
func walk(b []byte, fn func(Record) error) error {
	for len(b) > 0 {
		rec, rest, ok, err := parseRecord(b)
		if err != nil {
			return err
		}
		b = rest
		if ok {
			if err := fn(rec); err != nil {
				return err
			}
		}
	}
	return nil
}

// appendName appends a UTF-16LE name as UTF-8. A lone surrogate becomes
// U+FFFD, as it does in os.ReadDir, so a name is the same whichever way
// the index learned it.
func appendName(dst, utf16le []byte) []byte {
	for i := 0; i+1 < len(utf16le); i += 2 {
		r := rune(le.Uint16(utf16le[i:]))
		if utf16.IsSurrogate(r) && r < 0xDC00 && i+3 < len(utf16le) {
			if low := rune(le.Uint16(utf16le[i+2:])); low >= 0xDC00 && low < 0xE000 {
				r = utf16.DecodeRune(r, low)
				i += 2
			}
		}
		dst = utf8.AppendRune(dst, r)
	}
	return dst
}

// enumRequest returns the MFT_ENUM_DATA_V0 that asks for the records
// after start: all of them, whatever their USNs. Files changed while the
// enumeration runs are included, and what the journal says from before it
// began replays what it saw half done.
func enumRequest(start uint64) []byte {
	b := make([]byte, 24) // StartFileReferenceNumber, LowUsn, HighUsn
	le.PutUint64(b, start)
	le.PutUint64(b[16:], math.MaxInt64)
	return b
}

// readRequest returns the READ_USN_JOURNAL_DATA_V0 that asks for the
// structural changes from a position of the journal with the given id. With
// wait, the call stays outstanding until there is one, as long as the I/O is
// not canceled: Timeout only says how often it looks again, and is ignored
// for a handle opened for overlapped I/O, which is the one used.
func readRequest(from int64, id uint64, wait bool) []byte {
	b := make([]byte, 40)
	le.PutUint64(b, uint64(from))
	le.PutUint32(b[8:], Structural)
	// ReturnOnlyOnClose (12:) stays 0: records come as the changes happen.
	if wait {
		le.PutUint64(b[16:], 1) // Timeout, in seconds
		le.PutUint64(b[24:], 1) // BytesToWaitFor
	}
	le.PutUint64(b[32:], id)
	return b
}

// decoder decodes the output of the control codes. It reuses the buffer
// it decodes names into.
type decoder struct {
	name []byte
}

// enum decodes what FSCTL_ENUM_USN_DATA returned in out, the position of
// the next call first and the records after it. It calls fn for each entry
// and returns the file reference number to start the next call from.
func (d *decoder) enum(out []byte, fn func(Entry) error) (next uint64, err error) {
	if len(out) < 8 {
		return 0, errBadRecord
	}
	next = le.Uint64(out)
	err = walk(out[8:], func(r Record) error {
		d.name = appendName(d.name[:0], r.Name)
		return fn(Entry{FRN: r.FRN, Parent: r.Parent, Attr: r.Attr, SecurityID: r.SecurityID, Name: d.name})
	})
	return next, err
}

// read decodes what FSCTL_READ_USN_JOURNAL returned in out: the position
// to read from next, and the changes. Each change keeps a copy of its
// name.
func (d *decoder) read(out []byte) (Batch, error) {
	if len(out) < 8 {
		return Batch{}, errBadRecord
	}
	b := Batch{Next: int64(le.Uint64(out))}
	err := walk(out[8:], func(r Record) error {
		b.Changes = append(b.Changes, Change{
			Entry:  Entry{FRN: r.FRN, Parent: r.Parent, Attr: r.Attr, SecurityID: r.SecurityID, Name: appendName(nil, r.Name)},
			Reason: r.Reason,
			USN:    r.USN,
		})
		return nil
	})
	return b, err
}

// decodeJournal decodes what FSCTL_QUERY_USN_JOURNAL returned:
// USN_JOURNAL_DATA_V0 is 56 bytes, and later versions add to its end.
func decodeJournal(out []byte, serial uint64) (Journal, error) {
	if len(out) < 56 {
		return Journal{}, errBadRecord
	}
	return Journal{
		ID:     le.Uint64(out),
		First:  int64(le.Uint64(out[8:])),
		Next:   int64(le.Uint64(out[16:])),
		Serial: serial,
	}, nil
}

// decodeSerial decodes the volume's serial number, the first field of
// what FSCTL_GET_NTFS_VOLUME_DATA returned.
func decodeSerial(out []byte) (uint64, error) {
	if len(out) < 8 {
		return 0, errBadRecord
	}
	return le.Uint64(out), nil
}
