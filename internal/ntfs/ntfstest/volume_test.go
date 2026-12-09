package ntfstest

import (
	"encoding/binary"
	"slices"
	"testing"
	"unicode/utf16"

	"github.com/carloscage2026/quicklaunch/internal/ntfs"
)

func TestRecordsAreReusedWithANewSequence(t *testing.T) {
	v := New()
	a := v.Create("a")
	v.Create("b")
	v.Remove("a")
	c := v.Create("c")
	if ntfs.RecordNumber(c) != ntfs.RecordNumber(a) {
		t.Errorf("the record of a removed file was not used again: %d, then %d", ntfs.RecordNumber(a), ntfs.RecordNumber(c))
	}
	if c>>48 != a>>48+1 {
		t.Errorf("sequence number %d after %d, want the next", c>>48, a>>48)
	}

	v = New()
	v.NoReuse = true
	a = v.Create("a")
	v.Remove("a")
	if c = v.Create("c"); ntfs.RecordNumber(c) == ntfs.RecordNumber(a) {
		t.Errorf("NoReuse used record %d again", ntfs.RecordNumber(a))
	}
}

func TestWalkIsOrdered(t *testing.T) {
	v := New()
	v.Create("b/z")
	v.Create("b/a")
	v.Create("a/x")
	var user []string
	for _, e := range v.Walk() {
		if e.Path[0] != '$' && e.Path != "." { // NTFS's own files
			user = append(user, e.Path)
		}
	}
	want := []string{"a", "a/x", "b", "b/a", "b/z"}
	if !slices.Equal(user, want) {
		t.Errorf("Walk = %q, want %q", user, want)
	}
}

func TestRenameMovesAndKeepsTheRecord(t *testing.T) {
	v := New()
	v.Create("a/x/file")
	frn := v.FRN("a/x")
	v.Mkdir("b")
	v.Rename("a/x", "b/y")
	if v.Exists("a/x") || !v.Exists("b/y/file") {
		t.Error("the folder did not move with what is in it")
	}
	if v.FRN("b/y") != frn {
		t.Error("a rename changed the folder's reference number")
	}
	mustPanic(t, "a folder moved into itself", func() { v.Rename("b", "b/y/inside") })
	mustPanic(t, "a name that is taken", func() { v.Create("b/z"); v.Rename("b/z", "b/y") })
	mustPanic(t, "a folder that is not empty", func() { v.Remove("b/y") })
	v.RemoveAll("b/y")
	if v.Exists("b/y") {
		t.Error("RemoveAll left the folder")
	}
}

func mustPanic(t *testing.T, what string, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Errorf("%s did not panic", what)
		}
	}()
	fn()
}

func TestNamesCompareWithoutCase(t *testing.T) {
	v := New()
	v.Create("Docs/Report.TXT")
	if !v.Exists("docs/report.txt") {
		t.Error("the volume compares names with case")
	}
	mustPanic(t, "a name that differs by case", func() { v.Create("DOCS/REPORT.txt") })
}

func TestSilentWritesNoJournal(t *testing.T) {
	v := New()
	_, before, _ := v.Position()
	v.Silent(func() { v.Create("quiet/file") })
	if _, after, _ := v.Position(); after != before {
		t.Errorf("the journal moved from %d to %d while silent", before, after)
	}
	v.Create("loud")
	if _, after, _ := v.Position(); after == before {
		t.Error("the journal did not move for a change")
	}
}

func TestJournalManagement(t *testing.T) {
	v := New()
	v.Create("a")
	first, next, id := v.Position()
	v.DeleteJournal()
	v.Create("b") // no journal: nothing is written
	v.CreateJournal()
	first2, next2, id2 := v.Position()
	if id2 == id || first2 != next || next2 != next {
		t.Errorf("a journal made again: id %#x to %#x, first %d, next %d, was %d to %d", id, id2, first2, next2, first, next)
	}
	v.Create("c")
	_, mid, _ := v.Position()
	v.Create("d")
	v.Truncate(mid)
	if f, _, _ := v.Position(); f != mid {
		t.Errorf("first = %d after Truncate(%d)", f, mid)
	}
	mustPanic(t, "a cut in the middle of a record", func() { v.Truncate(mid + 1) })
}

// TestRecordLayout checks the bytes of the records against winioctl.h by
// reading the fields where the header says they are, with no help of the
// parser.
func TestRecordLayout(t *testing.T) {
	name := "项目😀.txt"
	units := utf16.Encode([]rune(name))
	for _, v3 := range []bool{false, true} {
		b := appendRecord(nil, v3, 0x0007_0000_0000_0123, 0x0005_0000_0000_0005, 0x4000, 0x80000100, 0x9, 0x12, name)
		hdr, nameOff := 60, 58
		if v3 {
			hdr, nameOff = 76, 74
		}
		if got := int(binary.LittleEndian.Uint32(b)); got != len(b) || len(b)%8 != 0 {
			t.Errorf("v3 %v: RecordLength = %d for %d bytes", v3, got, len(b))
		}
		if got := int(binary.LittleEndian.Uint16(b[nameOff:])); got != hdr {
			t.Errorf("v3 %v: FileNameOffset = %d, want %d", v3, got, hdr)
		}
		if got := int(binary.LittleEndian.Uint16(b[nameOff-2:])); got != 2*len(units) {
			t.Errorf("v3 %v: FileNameLength = %d, want %d", v3, got, 2*len(units))
		}
		for i, u := range units {
			if got := binary.LittleEndian.Uint16(b[hdr+2*i:]); got != u {
				t.Fatalf("v3 %v: unit %d = %#x, want %#x", v3, i, got, u)
			}
		}
		if want := (hdr + 2*len(units) + 7) &^ 7; len(b) != want {
			t.Errorf("v3 %v: %d bytes, want %d", v3, len(b), want)
		}
	}
}
