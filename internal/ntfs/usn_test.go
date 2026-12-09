package ntfs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"reflect"
	"testing"
	"time"
	"unicode/utf16"
)

// reasonClose is USN_REASON_CLOSE, which the records that end a series of
// changes carry.
const reasonClose uint32 = 0x80000000

// rawRecord builds a record by hand, the way winioctl.h lays it out, with
// room for the test to put in wrong lengths and offsets.
type rawRecord struct {
	major            uint16
	frn, parent      uint64
	frnHi, parentHi  uint64 // the high halves of V3's 128-bit ids
	usn              int64
	reason, sec, att uint32
	name             []uint16
	// length, nameLen and nameOff override what is computed when not zero.
	length, nameLen, nameOff int
}

func (r rawRecord) bytes() []byte {
	hdr := hdrV2
	if r.major == 3 {
		hdr = hdrV3
	}
	length := (hdr + 2*len(r.name) + 7) &^ 7
	b := make([]byte, length)
	nameLen, nameOff := 2*len(r.name), hdr
	if r.nameLen != 0 {
		nameLen = r.nameLen
	}
	if r.nameOff != 0 {
		nameOff = r.nameOff
	}
	declared := length
	if r.length != 0 {
		declared = r.length
	}
	binary.LittleEndian.PutUint32(b, uint32(declared))
	binary.LittleEndian.PutUint16(b[4:], r.major)
	switch r.major {
	case 2:
		binary.LittleEndian.PutUint64(b[8:], r.frn)
		binary.LittleEndian.PutUint64(b[16:], r.parent)
		binary.LittleEndian.PutUint64(b[24:], uint64(r.usn))
		binary.LittleEndian.PutUint32(b[40:], r.reason)
		binary.LittleEndian.PutUint32(b[48:], r.sec)
		binary.LittleEndian.PutUint32(b[52:], r.att)
		binary.LittleEndian.PutUint16(b[56:], uint16(nameLen))
		binary.LittleEndian.PutUint16(b[58:], uint16(nameOff))
	case 3:
		binary.LittleEndian.PutUint64(b[8:], r.frn)
		binary.LittleEndian.PutUint64(b[16:], r.frnHi)
		binary.LittleEndian.PutUint64(b[24:], r.parent)
		binary.LittleEndian.PutUint64(b[32:], r.parentHi)
		binary.LittleEndian.PutUint64(b[40:], uint64(r.usn))
		binary.LittleEndian.PutUint32(b[56:], r.reason)
		binary.LittleEndian.PutUint32(b[64:], r.sec)
		binary.LittleEndian.PutUint32(b[68:], r.att)
		binary.LittleEndian.PutUint16(b[72:], uint16(nameLen))
		binary.LittleEndian.PutUint16(b[74:], uint16(nameOff))
	}
	for i, u := range r.name {
		if hdr+2*i+2 <= len(b) {
			binary.LittleEndian.PutUint16(b[hdr+2*i:], u)
		}
	}
	return b
}

func units(s string) []uint16 { return utf16.Encode([]rune(s)) }

// withLength returns a copy of a record that says its length is n.
func withLength(rec []byte, n uint32) []byte {
	b := bytes.Clone(rec)
	binary.LittleEndian.PutUint32(b, n)
	return b
}

func TestParseRecord(t *testing.T) {
	v2 := rawRecord{major: 2, frn: 0x0003_0000_0000_0042, parent: 0x0005_0000_0000_0005, usn: 0x1234, reason: ReasonCreate | reasonClose, sec: 0x101, att: AttrDirectory | AttrHidden, name: units("Documents")}
	v3 := rawRecord{major: 3, frn: 0x0003_0000_0000_0042, parent: 0x0005_0000_0000_0005, usn: 0x5678, reason: ReasonRenameNew, sec: 0x102, att: AttrReparse, name: units("报告.txt")}
	tests := []struct {
		name    string
		in      []byte
		want    Record
		wantStr string
		ok      bool
		err     bool
	}{
		{name: "v2", in: v2.bytes(), ok: true, wantStr: "Documents",
			want: Record{FRN: v2.frn, Parent: v2.parent, USN: 0x1234, Reason: v2.reason, SecurityID: 0x101, Attr: v2.att}},
		{name: "v3", in: v3.bytes(), ok: true, wantStr: "报告.txt",
			want: Record{FRN: v3.frn, Parent: v3.parent, USN: 0x5678, Reason: v3.reason, SecurityID: 0x102, Attr: v3.att}},
		{name: "empty name", in: rawRecord{major: 2, frn: 1, parent: 5}.bytes(), ok: true, want: Record{FRN: 1, Parent: 5}},
		{name: "v3 with a 128-bit id is skipped", in: rawRecord{major: 3, frn: 1, frnHi: 1, name: units("a")}.bytes()},
		{name: "v3 with a 128-bit parent is skipped", in: rawRecord{major: 3, frn: 1, parentHi: 7, name: units("a")}.bytes()},
		{name: "another major version is skipped", in: rawRecord{major: 4, name: units("a")}.bytes()},
		{name: "major version 0 is skipped", in: rawRecord{major: 0, name: units("a")}.bytes()},
		{name: "shorter than a length", in: []byte{1, 2, 3}, err: true},
		{name: "length of zero", in: withLength(v2.bytes(), 0), err: true},
		{name: "length below the header", in: rawRecord{major: 2, length: 56, name: units("a")}.bytes(), err: true},
		{name: "length of v3 below its header", in: rawRecord{major: 3, length: 72, name: units("a")}.bytes(), err: true},
		{name: "length past the buffer", in: rawRecord{major: 2, length: 4096, name: units("a")}.bytes(), err: true},
		{name: "length not a multiple of 8", in: rawRecord{major: 2, length: 68, name: units("a")}.bytes(), err: true},
		{name: "length of 4", in: rawRecord{major: 2, length: 4, name: units("a")}.bytes(), err: true},
		{name: "name before the header ends", in: rawRecord{major: 2, nameOff: 20, name: units("a")}.bytes(), err: true},
		{name: "name offset past the record", in: rawRecord{major: 2, nameOff: 200, name: units("a")}.bytes(), err: true},
		{name: "name longer than the record", in: rawRecord{major: 2, nameLen: 200, name: units("a")}.bytes(), err: true},
		{name: "name that ends past the record", in: rawRecord{major: 2, nameOff: 64, nameLen: 10, name: units("abc")}.bytes(), err: true},
		{name: "name that ends at the record", in: rawRecord{major: 2, nameOff: 64, nameLen: 8, name: units("abc")}.bytes(), ok: true, want: Record{}, wantStr: "c\x00\x00\x00"},
		{name: "name of odd length", in: rawRecord{major: 2, nameLen: 3, name: units("abc")}.bytes(), err: true},
		{name: "v3 name offset below its header", in: rawRecord{major: 3, nameOff: 60, name: units("a")}.bytes(), err: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, rest, ok, err := parseRecord(tt.in)
			if (err != nil) != tt.err {
				t.Fatalf("error = %v, want error: %v", err, tt.err)
			}
			if err != nil {
				if !errors.Is(err, errBadRecord) {
					t.Errorf("error = %v, want errBadRecord", err)
				}
				return
			}
			if ok != tt.ok {
				t.Fatalf("ok = %v, want %v", ok, tt.ok)
			}
			if !ok {
				if len(rest) >= len(tt.in) {
					t.Errorf("a skipped record leaves %d bytes of %d: no progress", len(rest), len(tt.in))
				}
				return
			}
			got := rec
			got.Name = nil
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("record = %+v, want %+v", got, tt.want)
			}
			if s := string(appendName(nil, rec.Name)); s != tt.wantStr {
				t.Errorf("name = %q, want %q", s, tt.wantStr)
			}
			if len(rest) != 0 {
				t.Errorf("%d bytes left after the only record", len(rest))
			}
		})
	}
}

func TestAppendName(t *testing.T) {
	raw := func(u ...uint16) []byte {
		var b []byte
		for _, x := range u {
			b = binary.LittleEndian.AppendUint16(b, x)
		}
		return b
	}
	tests := []struct {
		name string
		in   []byte
		want string
	}{
		{"ascii", raw(units("report.docx")...), "report.docx"},
		{"han", raw(units("项目计划书")...), "项目计划书"},
		{"surrogate pair", raw(0xD83D, 0xDE00), "😀"},
		{"pair between letters", raw('a', 0xD83D, 0xDE00, 'b'), "a😀b"},
		{"lone high surrogate", raw('a', 0xD83D), "a\uFFFD"},
		{"lone low surrogate", raw(0xDE00, 'a'), "\uFFFDa"},
		{"high surrogate then a letter", raw(0xD83D, 'a'), "\uFFFDa"},
		{"two high surrogates", raw(0xD83D, 0xD83D, 0xDE00), "\uFFFD😀"},
		{"odd trailing byte is dropped", append(raw('a'), 0x7A), "a"},
		{"empty", nil, ""},
	}
	for _, tt := range tests {
		if got := string(appendName(nil, tt.in)); got != tt.want {
			t.Errorf("%s: appendName = %q, want %q", tt.name, got, tt.want)
		}
	}
	// Appends, and keeps what is there.
	if got := string(appendName([]byte("dir/"), raw('a'))); got != "dir/a" {
		t.Errorf("appendName to a prefix = %q", got)
	}
}

func TestWalk(t *testing.T) {
	a := rawRecord{major: 2, frn: 1, parent: 5, name: units("a")}.bytes()
	b := rawRecord{major: 3, frn: 2, parent: 5, name: units("bb")}.bytes()
	skipped := rawRecord{major: 4, name: units("zz")}.bytes()
	c := rawRecord{major: 2, frn: 3, parent: 5, name: units("ccc")}.bytes()

	var got []uint64
	collect := func(r Record) error { got = append(got, r.FRN); return nil }
	if err := walk(bytes.Join([][]byte{a, b, skipped, c}, nil), collect); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Errorf("walk visited %v, want 1 2 3", got)
	}

	if err := walk(nil, collect); err != nil {
		t.Errorf("walk of nothing = %v", err)
	}

	// A buffer that ends inside a record fails, after the records before it.
	got = nil
	cut := bytes.Join([][]byte{a, c[:len(c)-8]}, nil)
	if err := walk(cut, collect); !errors.Is(err, errBadRecord) {
		t.Errorf("walk of a cut buffer = %v, want errBadRecord", err)
	}
	if len(got) != 1 {
		t.Errorf("walk of a cut buffer visited %v before failing", got)
	}

	// fn's error stops it and is returned.
	stop := errors.New("stop")
	n := 0
	err := walk(bytes.Join([][]byte{a, b, c}, nil), func(Record) error {
		n++
		return stop
	})
	if !errors.Is(err, stop) || n != 1 {
		t.Errorf("walk = %v after %d records, want stop after 1", err, n)
	}

	// Records of an unknown version, whatever their number, are passed over
	// one by one: the walk ends.
	var many []byte
	for range 1000 {
		many = append(many, skipped...)
	}
	n = 0
	if err := walk(many, func(Record) error { n++; return nil }); err != nil || n != 0 {
		t.Errorf("walk of skipped records = %v, %d records", err, n)
	}
}

func TestRequests(t *testing.T) {
	enum := enumRequest(0x0001_0000_0000_0123)
	if len(enum) != 24 {
		t.Fatalf("enum request is %d bytes, want MFT_ENUM_DATA_V0's 24", len(enum))
	}
	if got := binary.LittleEndian.Uint64(enum[0:]); got != 0x0001_0000_0000_0123 {
		t.Errorf("StartFileReferenceNumber = %#x", got)
	}
	if got := binary.LittleEndian.Uint64(enum[8:]); got != 0 {
		t.Errorf("LowUsn = %d, want 0", got)
	}
	if got := binary.LittleEndian.Uint64(enum[16:]); got != math.MaxInt64 {
		t.Errorf("HighUsn = %d, want the largest", got)
	}

	tests := []struct {
		wait        time.Duration
		timeout, by uint64
	}{
		{0, 0, 0},
		{time.Millisecond, 1, 1},
		{time.Second, 1, 1},
		{1500 * time.Millisecond, 2, 1},
		{5 * time.Second, 5, 1},
	}
	for _, tt := range tests {
		r := readRequest(0x1000, 0xABCD, tt.wait)
		if len(r) != 40 {
			t.Fatalf("read request is %d bytes, want READ_USN_JOURNAL_DATA_V0's 40", len(r))
		}
		if got := binary.LittleEndian.Uint64(r[0:]); got != 0x1000 {
			t.Errorf("StartUsn = %#x", got)
		}
		if got := binary.LittleEndian.Uint32(r[8:]); got != Structural {
			t.Errorf("ReasonMask = %#x, want %#x", got, Structural)
		}
		if got := binary.LittleEndian.Uint32(r[12:]); got != 0 {
			t.Errorf("ReturnOnlyOnClose = %d, want 0", got)
		}
		if got := binary.LittleEndian.Uint64(r[16:]); got != tt.timeout {
			t.Errorf("wait %v: Timeout = %d, want %d", tt.wait, got, tt.timeout)
		}
		if got := binary.LittleEndian.Uint64(r[24:]); got != tt.by {
			t.Errorf("wait %v: BytesToWaitFor = %d, want %d", tt.wait, got, tt.by)
		}
		if got := binary.LittleEndian.Uint64(r[32:]); got != 0xABCD {
			t.Errorf("UsnJournalID = %#x", got)
		}
	}
}

// TestStructuralLeavesDataOut checks the reasons the index asks for are
// those of structure, and neither a write of data nor a close.
func TestStructuralLeavesDataOut(t *testing.T) {
	const dataOverwrite, dataExtend, dataTruncation = 0x1, 0x2, 0x4
	for _, r := range []uint32{dataOverwrite, dataExtend, dataTruncation, reasonClose} {
		if Structural&r != 0 {
			t.Errorf("Structural has %#x, which is not a change of structure", r)
		}
	}
	for _, r := range []uint32{ReasonCreate, ReasonDelete, ReasonRenameNew, ReasonBasicInfo, ReasonSecurity, ReasonHardLink} {
		if Structural&r == 0 {
			t.Errorf("Structural lacks %#x", r)
		}
	}
}

func TestDecoders(t *testing.T) {
	rec := func(frn uint64, name string) []byte {
		return rawRecord{major: 2, frn: frn, parent: 0x0005_0000_0000_0005, usn: int64(frn) * 100, reason: ReasonCreate, sec: 7, att: AttrDirectory, name: units(name)}.bytes()
	}
	out := binary.LittleEndian.AppendUint64(nil, 0x0001_0000_0000_0099) // where the next call starts
	out = append(out, rec(0x0001_0000_0000_0040, "alpha")...)
	out = append(out, rec(0x0002_0000_0000_0099, "beta")...)

	t.Run("enum", func(t *testing.T) {
		var d decoder
		var names []string
		var frns []uint64
		next, err := d.enum(out, func(e Entry) error {
			names = append(names, string(e.Name))
			frns = append(frns, e.FRN)
			if e.Parent != 0x0005_0000_0000_0005 || e.SecurityID != 7 || e.Attr != AttrDirectory {
				t.Errorf("entry %+v", e)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if next != 0x0001_0000_0000_0099 {
			t.Errorf("next = %#x", next)
		}
		if len(names) != 2 || names[0] != "alpha" || names[1] != "beta" || frns[1] != 0x0002_0000_0000_0099 {
			t.Errorf("entries = %q %x", names, frns)
		}
		if _, err := d.enum(out[:4], func(Entry) error { return nil }); !errors.Is(err, errBadRecord) {
			t.Errorf("enum of 4 bytes = %v", err)
		}
		if _, err := d.enum(out[:len(out)-8], func(Entry) error { return nil }); !errors.Is(err, errBadRecord) {
			t.Errorf("enum of a cut buffer = %v", err)
		}
	})

	t.Run("read keeps its names", func(t *testing.T) {
		var d decoder
		buf := bytes.Clone(out)
		b, err := d.read(buf)
		if err != nil {
			t.Fatal(err)
		}
		clear(buf) // the changes own their names
		if b.Next != 0x0001_0000_0000_0099 || len(b.Changes) != 2 {
			t.Fatalf("batch = %+v", b)
		}
		if string(b.Changes[0].Name) != "alpha" || string(b.Changes[1].Name) != "beta" {
			t.Errorf("names = %q, %q", b.Changes[0].Name, b.Changes[1].Name)
		}
		c := b.Changes[1]
		if c.Reason != ReasonCreate || c.USN != 0x0002_0000_0000_0099*100 || c.FRN != 0x0002_0000_0000_0099 {
			t.Errorf("change = %+v", c)
		}
	})

	t.Run("read of nothing", func(t *testing.T) {
		var d decoder
		b, err := d.read(binary.LittleEndian.AppendUint64(nil, 77))
		if err != nil || b.Next != 77 || len(b.Changes) != 0 {
			t.Errorf("read = %+v, %v", b, err)
		}
		if _, err := d.read([]byte{1}); !errors.Is(err, errBadRecord) {
			t.Errorf("read of 1 byte = %v", err)
		}
	})
}

func TestDecodeJournal(t *testing.T) {
	out := make([]byte, 56)
	binary.LittleEndian.PutUint64(out[0:], 0xAA)
	binary.LittleEndian.PutUint64(out[8:], 100)
	binary.LittleEndian.PutUint64(out[16:], 900)
	j, err := decodeJournal(out, 0xBB)
	if err != nil || j != (Journal{ID: 0xAA, First: 100, Next: 900, Serial: 0xBB}) {
		t.Errorf("journal = %+v, %v", j, err)
	}
	if _, err := decodeJournal(out[:55], 0); !errors.Is(err, errBadRecord) {
		t.Errorf("a short journal = %v", err)
	}
	if _, err := decodeSerial(out[:7]); !errors.Is(err, errBadRecord) {
		t.Errorf("a short volume buffer = %v", err)
	}
	if s, err := decodeSerial(out); err != nil || s != 0xAA {
		t.Errorf("serial = %#x, %v", s, err)
	}
}

func TestRecordNumber(t *testing.T) {
	if got := RecordNumber(0x0005_0000_0000_0005); got != RootRecord {
		t.Errorf("RecordNumber(root) = %d", got)
	}
	if got := RecordNumber(0xFFFF_FFFF_FFFF_FFFF); got != 1<<48-1 {
		t.Errorf("RecordNumber(all ones) = %#x", got)
	}
}

// FuzzWalk checks that no buffer makes the parser panic, read past what it
// was given, or fail to end, and that what it returns is a name of whole
// UTF-16 units.
func FuzzWalk(f *testing.F) {
	a := rawRecord{major: 2, frn: 1, parent: 5, usn: 3, reason: ReasonCreate, name: units("a")}.bytes()
	b := rawRecord{major: 3, frn: 2, parent: 5, usn: 9, reason: ReasonDelete, name: units("😀b")}.bytes()
	f.Add(a)
	f.Add(b)
	f.Add(append(bytes.Clone(a), b...))
	f.Add(a[:len(a)-1])
	f.Add(rawRecord{major: 2, length: 8}.bytes())
	f.Add(rawRecord{major: 4, name: units("zz")}.bytes())
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		steps := 0
		err := walk(data, func(r Record) error {
			steps++
			if steps > len(data) {
				t.Fatalf("%d records out of %d bytes", steps, len(data))
			}
			if len(r.Name)%2 != 0 || len(r.Name) > len(data) {
				t.Fatalf("a name of %d bytes in a buffer of %d", len(r.Name), len(data))
			}
			appendName(nil, r.Name)
			return nil
		})
		if err != nil && !errors.Is(err, errBadRecord) {
			t.Fatalf("walk failed with %v, which is not errBadRecord", err)
		}
		var d decoder
		_, _ = d.enum(data, func(Entry) error { return nil })
		_, _ = d.read(data)
	})
}
