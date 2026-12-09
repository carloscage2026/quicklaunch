package ntfs_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/carloscage2026/quicklaunch/internal/ntfs"
	"github.com/carloscage2026/quicklaunch/internal/ntfs/ntfstest"
)

const closeBit = 0x80000000

// guard turns a hang into a failure. It is never tuned: a test that
// passes does not wait for it.
const guard = time.Minute

func open(t *testing.T, v *ntfstest.Volume) ntfs.Source {
	t.Helper()
	src, err := v.Source()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { src.Close() })
	return src
}

// listed is an entry as Enumerate gave it, with its own name.
type listed struct {
	ntfs.Entry
	name string
}

// enumerate lists the volume, copying each name.
func enumerate(t *testing.T, src ntfs.Source) []listed {
	t.Helper()
	var out []listed
	err := src.Enumerate(context.Background(), func(e ntfs.Entry) error {
		out = append(out, listed{Entry: e, name: string(e.Name)})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// pathsOf returns the path of each listed entry, from the root, joined by
// slashes, by following the parents.
func pathsOf(t *testing.T, all []listed) map[uint64]string {
	t.Helper()
	by := map[uint64]listed{}
	for _, e := range all {
		by[e.FRN] = e
	}
	out := map[uint64]string{}
	for _, e := range all {
		var parts []string
		for cur, n := e, 0; ; n++ {
			if ntfs.RecordNumber(cur.FRN) == ntfs.RootRecord {
				break
			}
			if n > 100 {
				t.Fatalf("%q is in a loop of folders", e.name)
			}
			parts = append(parts, cur.name)
			p, ok := by[cur.Parent]
			if !ok {
				t.Fatalf("the parent of %q (%#x) was not listed", cur.name, cur.Parent)
			}
			cur = p
		}
		slices.Reverse(parts)
		out[e.FRN] = strings.Join(parts, "/")
	}
	return out
}

func TestEnumerateListsTheVolume(t *testing.T) {
	v := ntfstest.New()
	v.Create("Users/me/Documents/report.docx")
	v.Create("Users/me/Documents/报告.txt")
	v.Create("Users/me/emoji 😀.txt")
	v.MkdirAttr("Users/me/Secret", ntfs.AttrHidden)
	v.CreateAttr("Users/me/link.lnk", ntfs.AttrReparse)
	v.Create("a")
	// A record used again has the sequence number next to the one before.
	v.Create("tmp/one")
	v.Remove("tmp/one")
	v.Create("tmp/two")
	v.SetSecurity("a", 0x205)
	src := open(t, v)

	all := enumerate(t, src)
	paths := pathsOf(t, all)
	want := v.Walk()
	if len(all) != len(want)+1 { // the root is listed too
		t.Fatalf("listed %d entries, want %d and the root", len(all), len(want))
	}
	got := map[string]listed{}
	for _, e := range all {
		got[paths[e.FRN]] = e
	}
	for _, w := range want {
		e, ok := got[w.Path]
		if !ok {
			t.Errorf("%q was not listed", w.Path)
			continue
		}
		if e.FRN != w.FRN || e.Attr != w.Attr {
			t.Errorf("%q: frn %#x attr %#x, want frn %#x attr %#x", w.Path, e.FRN, e.Attr, w.FRN, w.Attr)
		}
	}
	if e := got["a"]; e.SecurityID != 0x205 {
		t.Errorf("security id of a = %#x, want the one it was given", e.SecurityID)
	}
	if e := got["Users/me/emoji 😀.txt"]; e.name != "emoji 😀.txt" {
		t.Errorf("a name with a surrogate pair came back as %q", e.name)
	}
	if e := got["tmp/two"]; e.FRN>>48 != 2 {
		t.Errorf("a record used again has sequence number %d, want 2", e.FRN>>48)
	}
	// The records come in the order of their numbers.
	for i := 1; i < len(all); i++ {
		if ntfs.RecordNumber(all[i].FRN) <= ntfs.RecordNumber(all[i-1].FRN) {
			t.Fatalf("record %d comes after %d", ntfs.RecordNumber(all[i].FRN), ntfs.RecordNumber(all[i-1].FRN))
		}
	}
}

// TestEnumerateInPages lists a volume that does not fit in a buffer, so
// the calls go on from where the one before ended.
func TestEnumerateInPages(t *testing.T) {
	v := ntfstest.New()
	const files = 30000
	v.Silent(func() {
		for i := range files {
			v.Create(fmt.Sprintf("d%d/file-%06d.txt", i%100, i))
		}
	})
	src := open(t, v)
	all := enumerate(t, src)
	if len(all) != v.Len() {
		t.Fatalf("listed %d entries of %d", len(all), v.Len())
	}
	seen := map[uint64]bool{}
	for _, e := range all {
		if seen[e.FRN] {
			t.Fatalf("%#x listed twice", e.FRN)
		}
		seen[e.FRN] = true
	}
	for i := 1; i < len(all); i++ {
		if ntfs.RecordNumber(all[i].FRN) <= ntfs.RecordNumber(all[i-1].FRN) {
			t.Fatalf("record %d comes after %d", ntfs.RecordNumber(all[i].FRN), ntfs.RecordNumber(all[i-1].FRN))
		}
	}
}

func TestEnumerateStops(t *testing.T) {
	v := ntfstest.New()
	v.Create("a")
	v.Create("b")
	src := open(t, v)

	stop := errors.New("stop")
	n := 0
	if err := src.Enumerate(context.Background(), func(ntfs.Entry) error { n++; return stop }); !errors.Is(err, stop) || n != 1 {
		t.Errorf("Enumerate = %v after %d entries, want stop after 1", err, n)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := src.Enumerate(ctx, func(ntfs.Entry) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("Enumerate with a done context = %v", err)
	}

	// A call that fails ends it, whatever came before.
	calls := 0
	v.Inject = func(code uint32) error {
		if code == ntfs.CtlEnumUSNData {
			calls++
			if calls == 1 {
				return ntfs.WinError(23)
			}
		}
		return nil
	}
	err := src.Enumerate(context.Background(), func(ntfs.Entry) error { return nil })
	var we ntfs.WinError
	if !errors.As(err, &we) || we != 23 {
		t.Errorf("Enumerate = %v, want the call's error", err)
	}
}

func TestJournal(t *testing.T) {
	v := ntfstest.New()
	src := open(t, v)
	ctx := context.Background()

	first, next, id := v.Position()
	j, err := src.Journal(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if j.ID != id || j.First != first || j.Next != next || j.Serial == 0 {
		t.Errorf("Journal = %+v, want id %#x, positions %d to %d and a serial", j, id, first, next)
	}

	v.Create("a")
	if j2, _ := src.Journal(ctx); j2.Next <= j.Next || j2.ID != j.ID || j2.Serial != j.Serial {
		t.Errorf("Journal after a change = %+v, was %+v", j2, j)
	}

	v.DeleteJournal()
	if _, err := src.Journal(ctx); !errors.Is(err, ntfs.ErrNoJournal) || !errors.Is(err, ntfs.ErrUnavailable) {
		t.Errorf("Journal of a volume without one = %v, want ErrNoJournal", err)
	}
	v.CreateJournal()
	j3, err := src.Journal(ctx)
	if err != nil || j3.ID == j.ID {
		t.Errorf("Journal made again = %+v, %v: the id must change", j3, err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := src.Journal(cancelled); !errors.Is(err, context.Canceled) {
		t.Errorf("Journal with a done context = %v", err)
	}
}

func TestNewSourceErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		is   []error
		not  []error
	}{
		{"another file system", ntfs.ErrorInvalidFunction, []error{ntfs.ErrNotNTFS, ntfs.ErrUnavailable}, nil},
		{"access denied", ntfs.ErrorAccessDenied, []error{ntfs.ErrNeedsElevation, ntfs.ErrUnavailable}, []error{ntfs.ErrNotNTFS}},
		{"another failure", ntfs.WinError(21), []error{ntfs.ErrUnavailable, ntfs.WinError(21)}, []error{ntfs.ErrNotNTFS, ntfs.ErrNeedsElevation}},
	}
	for _, tt := range tests {
		dev := &failingDevice{err: tt.err}
		src, err := ntfs.NewSource(dev)
		if src != nil {
			t.Errorf("%s: got a source", tt.name)
		}
		for _, want := range tt.is {
			if !errors.Is(err, want) {
				t.Errorf("%s: error %v is not %v", tt.name, err, want)
			}
		}
		for _, no := range tt.not {
			if errors.Is(err, no) {
				t.Errorf("%s: error %v is %v", tt.name, err, no)
			}
		}
		if !dev.closed {
			t.Errorf("%s: the device was not closed", tt.name)
		}
	}

	// A buffer too short to hold a serial number is no volume.
	dev := &shortDevice{}
	if _, err := ntfs.NewSource(dev); !errors.Is(err, ntfs.ErrUnavailable) || !dev.closed {
		t.Errorf("a short answer = %v, closed %v", err, dev.closed)
	}
}

type failingDevice struct {
	err    error
	closed bool
}

func (d *failingDevice) Control(context.Context, uint32, []byte, []byte) (int, error) {
	return 0, d.err
}
func (d *failingDevice) Close() error { d.closed = true; return nil }

type shortDevice struct{ failingDevice }

func (d *shortDevice) Control(context.Context, uint32, []byte, []byte) (int, error) { return 3, nil }

func TestJournalErrors(t *testing.T) {
	v := ntfstest.New()
	src := open(t, v)
	v.Inject = func(code uint32) error {
		if code == ntfs.CtlQueryUSNJournal {
			return ntfs.ErrorAccessDenied
		}
		return nil
	}
	if _, err := src.Journal(context.Background()); !errors.Is(err, ntfs.ErrNeedsElevation) {
		t.Errorf("Journal without rights = %v", err)
	}
	v.Inject = func(code uint32) error {
		if code == ntfs.CtlQueryUSNJournal {
			return ntfs.ErrorJournalDeleteInProgress
		}
		return nil
	}
	if _, err := src.Journal(context.Background()); !errors.Is(err, ntfs.ErrNoJournal) {
		t.Errorf("Journal being deleted = %v", err)
	}
}

func TestReadChanges(t *testing.T) {
	v := ntfstest.New()
	v.Mkdir("a")
	src := open(t, v)
	ctx := context.Background()
	j, err := src.Journal(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dir := v.FRN("a")

	frn := v.Create("a/new.txt")
	v.Rename("a/new.txt", "a/renamed 报告.txt")
	v.Touch("a/renamed 报告.txt") // a write of data: not asked for
	v.SetAttr("a/renamed 报告.txt", ntfs.AttrHidden, 0)
	v.SetSecurity("a/renamed 报告.txt", 0x300)
	v.Remove("a/renamed 报告.txt")

	b, err := src.Read(ctx, j.Next, j.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		reason uint32
		name   string
		attr   uint32
		sec    uint32
	}{
		{ntfs.ReasonCreate, "new.txt", 0, 0x101},
		{ntfs.ReasonCreate | closeBit, "new.txt", 0, 0x101},
		{ntfs.ReasonRenameOld, "new.txt", 0, 0x101},
		{ntfs.ReasonRenameNew | closeBit, "renamed 报告.txt", 0, 0x101},
		{ntfs.ReasonBasicInfo | closeBit, "renamed 报告.txt", ntfs.AttrHidden, 0x101},
		{ntfs.ReasonSecurity | closeBit, "renamed 报告.txt", ntfs.AttrHidden, 0x300},
		{ntfs.ReasonDelete | closeBit, "renamed 报告.txt", ntfs.AttrHidden, 0x300},
	}
	if len(b.Changes) != len(want) {
		t.Fatalf("read %d changes, want %d: %+v", len(b.Changes), len(want), b.Changes)
	}
	last := int64(0)
	for i, w := range want {
		c := b.Changes[i]
		if c.Reason != w.reason || string(c.Name) != w.name || c.Attr != w.attr || c.SecurityID != w.sec {
			t.Errorf("change %d = reason %#x %q attr %#x sec %#x, want reason %#x %q attr %#x sec %#x",
				i, c.Reason, c.Name, c.Attr, c.SecurityID, w.reason, w.name, w.attr, w.sec)
		}
		if c.FRN != frn || c.Parent != dir {
			t.Errorf("change %d is of %#x in %#x, want %#x in %#x", i, c.FRN, c.Parent, frn, dir)
		}
		if c.USN <= last || c.USN < j.Next {
			t.Errorf("change %d has USN %d after %d", i, c.USN, last)
		}
		last = c.USN
	}
	if _, next, _ := v.Position(); b.Next != next {
		t.Errorf("Next = %d, want the journal's end %d", b.Next, next)
	}

	// Nothing more: the same position, no change.
	again, err := src.Read(ctx, b.Next, j.ID, false)
	if err != nil || len(again.Changes) != 0 || again.Next != b.Next {
		t.Errorf("Read at the end = %+v, %v", again, err)
	}
}

// TestRenameKeepsTheOldNameApart checks that a rename comes as two records
// with the old name in the first, which the caller must tell from the one
// with the new, that of a volume that adds up the reasons as well.
func TestRenameRecords(t *testing.T) {
	for _, cumulative := range []bool{false, true} {
		v := ntfstest.New()
		v.Cumulative = cumulative
		v.Mkdir("a")
		v.Mkdir("b")
		v.Create("a/x")
		src := open(t, v)
		j, _ := src.Journal(context.Background())
		v.Rename("a/x", "b/y")
		batch, err := src.Read(context.Background(), j.Next, j.ID, false)
		if err != nil || len(batch.Changes) != 2 {
			t.Fatalf("cumulative %v: %+v, %v", cumulative, batch, err)
		}
		old, now := batch.Changes[0], batch.Changes[1]
		if old.Reason != ntfs.ReasonRenameOld || string(old.Name) != "x" || old.Parent != v.FRN("a") {
			t.Errorf("cumulative %v: old = %+v", cumulative, old)
		}
		wantNow := ntfs.ReasonRenameNew | closeBit
		if cumulative {
			wantNow |= ntfs.ReasonRenameOld
		}
		if now.Reason != wantNow || string(now.Name) != "y" || now.Parent != v.FRN("b") {
			t.Errorf("cumulative %v: new = %+v, want reason %#x", cumulative, now, wantNow)
		}
	}
}

// TestReadInPages reads more than a buffer holds, so each read goes on from
// the one before.
func TestReadInPages(t *testing.T) {
	v := ntfstest.New()
	v.Mkdir("a")
	src := open(t, v)
	ctx := context.Background()
	j, _ := src.Journal(ctx)
	const files = 3000
	for i := range files {
		v.Create(fmt.Sprintf("a/file-%05d.txt", i))
	}
	cursor, total, reads := j.Next, 0, 0
	last := int64(0)
	for {
		b, err := src.Read(ctx, cursor, j.ID, false)
		if err != nil {
			t.Fatal(err)
		}
		reads++
		for _, c := range b.Changes {
			if c.USN <= last {
				t.Fatalf("USN %d after %d", c.USN, last)
			}
			last = c.USN
		}
		total += len(b.Changes)
		if len(b.Changes) == 0 {
			break
		}
		if b.Next <= cursor {
			t.Fatalf("Next %d does not move on from %d", b.Next, cursor)
		}
		cursor = b.Next
	}
	if total != 2*files {
		t.Errorf("read %d changes, want %d", total, 2*files)
	}
	if reads < 3 {
		t.Errorf("read in %d calls: the changes fit one buffer, which was to be tested", reads)
	}
	if _, next, _ := v.Position(); cursor != next {
		t.Errorf("ended at %d, the journal ends at %d", cursor, next)
	}
}

func TestReadCursorLost(t *testing.T) {
	ctx := context.Background()
	t.Run("another journal id", func(t *testing.T) {
		v := ntfstest.New()
		src := open(t, v)
		j, _ := src.Journal(ctx)
		if _, err := src.Read(ctx, j.Next, j.ID+1, false); !errors.Is(err, ntfs.ErrCursorLost) {
			t.Errorf("Read = %v, want ErrCursorLost", err)
		}
	})
	t.Run("a journal that wrapped", func(t *testing.T) {
		v := ntfstest.New()
		src := open(t, v)
		j, _ := src.Journal(ctx)
		v.Create("a")
		_, mid, _ := v.Position()
		v.Create("b")
		v.Truncate(mid)
		_, err := src.Read(ctx, j.Next, j.ID, false)
		if !errors.Is(err, ntfs.ErrCursorLost) || !errors.Is(err, ntfs.ErrorJournalEntryDeleted) {
			t.Errorf("Read of a position the journal dropped = %v", err)
		}
		if b, err := src.Read(ctx, mid, j.ID, false); err != nil || len(b.Changes) != 2 {
			t.Errorf("Read of the first position kept = %+v, %v", b, err)
		}
	})
	t.Run("a journal deleted", func(t *testing.T) {
		v := ntfstest.New()
		src := open(t, v)
		j, _ := src.Journal(ctx)
		v.DeleteJournal()
		if _, err := src.Read(ctx, j.Next, j.ID, false); !errors.Is(err, ntfs.ErrCursorLost) {
			t.Errorf("Read of a deleted journal = %v", err)
		}
	})
	t.Run("a journal made again", func(t *testing.T) {
		v := ntfstest.New()
		src := open(t, v)
		j, _ := src.Journal(ctx)
		v.DeleteJournal()
		v.CreateJournal()
		if _, err := src.Read(ctx, j.Next, j.ID, false); !errors.Is(err, ntfs.ErrCursorLost) {
			t.Errorf("Read of the old journal's id = %v", err)
		}
		j2, _ := src.Journal(ctx)
		if _, err := src.Read(ctx, j2.Next, j2.ID, false); err != nil {
			t.Errorf("Read of the new journal = %v", err)
		}
	})
	t.Run("a position that is none", func(t *testing.T) {
		v := ntfstest.New()
		src := open(t, v)
		j, _ := src.Journal(ctx)
		if _, err := src.Read(ctx, j.Next+12345, j.ID, false); !errors.Is(err, ntfs.ErrCursorLost) {
			t.Errorf("Read past the end = %v", err)
		}
	})
	t.Run("an error that is none of these", func(t *testing.T) {
		v := ntfstest.New()
		src := open(t, v)
		j, _ := src.Journal(ctx)
		v.Inject = func(code uint32) error {
			if code == ntfs.CtlReadUSNJournal {
				return ntfs.WinError(21)
			}
			return nil
		}
		_, err := src.Read(ctx, j.Next, j.ID, false)
		if err == nil || errors.Is(err, ntfs.ErrCursorLost) {
			t.Errorf("Read = %v: a failure that says nothing of the cursor is not a lost one", err)
		}
	})
}

type readResult struct {
	b   ntfs.Batch
	err error
}

// startRead reads, waiting for a change, in the background, and returns the
// channel of its result and the function that ends it, once the read has
// begun to wait.
func startRead(t *testing.T, src ntfs.Source, from int64, id uint64, waiting <-chan struct{}) (<-chan readResult, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan readResult, 1)
	go func() {
		b, err := src.Read(ctx, from, id, true)
		done <- readResult{b, err}
	}()
	select {
	case <-waiting:
	case r := <-done:
		t.Fatalf("Read returned without waiting: %+v, %v", r.b, r.err)
	case <-time.After(guard):
		t.Fatal("Read never began to wait")
	}
	return done, cancel
}

func TestReadWaits(t *testing.T) {
	ctx := context.Background()
	newVolume := func() (*ntfstest.Volume, chan struct{}) {
		v := ntfstest.New()
		waiting := make(chan struct{}, 16)
		v.OnWait = func() { waiting <- struct{}{} }
		return v, waiting
	}
	receive := func(t *testing.T, done <-chan readResult) readResult {
		t.Helper()
		select {
		case r := <-done:
			return r
		case <-time.After(guard):
			t.Fatal("Read did not return")
			return readResult{}
		}
	}
	notYet := func(t *testing.T, done <-chan readResult) {
		t.Helper()
		select {
		case r := <-done:
			t.Fatalf("Read returned early: %+v, %v", r.b, r.err)
		default:
		}
	}

	t.Run("returns as a change is written", func(t *testing.T) {
		v, waiting := newVolume()
		src := open(t, v)
		j, _ := src.Journal(ctx)
		done, _ := startRead(t, src, j.Next, j.ID, waiting)
		notYet(t, done)
		v.Create("a")
		r := receive(t, done)
		if r.err != nil || len(r.b.Changes) == 0 || string(r.b.Changes[0].Name) != "a" {
			t.Errorf("Read = %+v, %v", r.b, r.err)
		}
	})
	t.Run("a write of data does not end it", func(t *testing.T) {
		v, waiting := newVolume()
		v.Create("a")
		src := open(t, v)
		j, _ := src.Journal(ctx)
		done, _ := startRead(t, src, j.Next, j.ID, waiting)
		v.Touch("a")
		<-waiting // it looked, found nothing it asked for, and waits again
		notYet(t, done)
		v.Create("b")
		r := receive(t, done)
		if r.err != nil || len(r.b.Changes) == 0 || string(r.b.Changes[0].Name) != "b" {
			t.Errorf("Read = %+v, %v", r.b, r.err)
		}
	})
	t.Run("ends with its context, and not another call", func(t *testing.T) {
		v, waiting := newVolume()
		src := open(t, v)
		j, _ := src.Journal(ctx)
		done, cancel := startRead(t, src, j.Next, j.ID, waiting)
		other, _ := startRead(t, src, j.Next, j.ID, waiting)
		cancel() // ends one of them: both were started with their own contexts
		first := receive(t, done)
		if !errors.Is(first.err, context.Canceled) || errors.Is(first.err, ntfs.ErrCursorLost) || errors.Is(first.err, ntfs.ErrClosed) {
			t.Errorf("Read = %+v, %v, want the context's error", first.b, first.err)
		}
		notYet(t, other)
		v.Create("a")
		if r := receive(t, other); r.err != nil || len(r.b.Changes) == 0 {
			t.Errorf("the other Read = %+v, %v", r.b, r.err)
		}
	})
	t.Run("does not wait when told not to", func(t *testing.T) {
		v, waiting := newVolume()
		src := open(t, v)
		j, _ := src.Journal(ctx)
		b, err := src.Read(ctx, j.Next, j.ID, false)
		if err != nil || len(b.Changes) != 0 || b.Next != j.Next {
			t.Errorf("Read = %+v, %v", b, err)
		}
		select {
		case <-waiting:
			t.Error("Read waited when told not to")
		default:
		}
	})
	t.Run("returns what is there without waiting", func(t *testing.T) {
		v, waiting := newVolume()
		src := open(t, v)
		j, _ := src.Journal(ctx)
		v.Create("a")
		b, err := src.Read(ctx, j.Next, j.ID, true)
		if err != nil || len(b.Changes) == 0 {
			t.Errorf("Read = %+v, %v", b, err)
		}
		select {
		case <-waiting:
			t.Error("Read waited though there were changes")
		default:
		}
	})
	t.Run("a journal deleted while waiting", func(t *testing.T) {
		v, waiting := newVolume()
		src := open(t, v)
		j, _ := src.Journal(ctx)
		done, _ := startRead(t, src, j.Next, j.ID, waiting)
		v.DeleteJournal()
		if r := receive(t, done); !errors.Is(r.err, ntfs.ErrCursorLost) {
			t.Errorf("Read = %+v, %v, want ErrCursorLost", r.b, r.err)
		}
	})
	t.Run("a done context is not waited for", func(t *testing.T) {
		v, waiting := newVolume()
		src := open(t, v)
		j, _ := src.Journal(ctx)
		done, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := src.Read(done, j.Next, j.ID, true); !errors.Is(err, context.Canceled) {
			t.Errorf("Read = %v", err)
		}
		select {
		case <-waiting:
			t.Error("Read began to wait with a done context")
		default:
		}
	})
}

func TestCloseEndsAWaitingRead(t *testing.T) {
	v := ntfstest.New()
	waiting := make(chan struct{}, 4)
	v.OnWait = func() { waiting <- struct{}{} }
	src, err := v.Source()
	if err != nil {
		t.Fatal(err)
	}
	j, _ := src.Journal(context.Background())
	done, _ := startRead(t, src, j.Next, j.ID, waiting)

	if err := src.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if !errors.Is(r.err, ntfs.ErrClosed) {
			t.Errorf("Read after Close = %+v, %v, want ErrClosed", r.b, r.err)
		}
	case <-time.After(guard):
		t.Fatal("Read is still waiting after Close")
	}

	ctx := context.Background()
	if _, err := src.Journal(ctx); !errors.Is(err, ntfs.ErrClosed) {
		t.Errorf("Journal after Close = %v, want ErrClosed", err)
	}
	if _, err := src.Read(ctx, j.Next, j.ID, false); !errors.Is(err, ntfs.ErrClosed) {
		t.Errorf("Read after Close = %v, want ErrClosed", err)
	}
	if err := src.Enumerate(ctx, func(ntfs.Entry) error { return nil }); !errors.Is(err, ntfs.ErrClosed) {
		t.Errorf("Enumerate after Close = %v, want ErrClosed", err)
	}
	if err := src.Close(); err != nil {
		t.Errorf("a second Close = %v", err)
	}
}

// TestCloseWhileCalling closes a source as goroutines call it, which the
// race detector checks, and every call returns.
func TestCloseWhileCalling(t *testing.T) {
	v := ntfstest.New()
	v.Silent(func() {
		for i := range 500 {
			v.Create(fmt.Sprintf("d/f%d", i))
		}
	})
	src, err := v.Source()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	j, _ := src.Journal(ctx)

	var wg sync.WaitGroup
	started := make(chan struct{}, 12)
	for i := range 12 {
		wg.Go(func() {
			started <- struct{}{}
			for {
				var err error
				switch i % 3 {
				case 0:
					_, err = src.Journal(ctx)
				case 1:
					_, err = src.Read(ctx, j.Next, j.ID, true) // waits until Close
				default:
					err = src.Enumerate(ctx, func(ntfs.Entry) error { return nil })
				}
				if err != nil {
					if !errors.Is(err, ntfs.ErrClosed) {
						t.Errorf("a call ended with %v, want ErrClosed", err)
					}
					return
				}
			}
		})
	}
	for range 12 {
		<-started
	}
	done := make(chan struct{})
	go func() { src.Close(); wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(guard):
		t.Fatal("Close did not end the calls")
	}
}

func TestRecordsOfVersion3(t *testing.T) {
	for _, v3 := range []bool{false, true} {
		v := ntfstest.New()
		v.V3 = v3
		v.Create("Users/me/文件 😀.txt")
		src := open(t, v)
		ctx := context.Background()
		j, _ := src.Journal(ctx)
		v.Rename("Users/me/文件 😀.txt", "Users/me/b.txt")

		paths := pathsOf(t, enumerate(t, src))
		found := false
		for _, p := range paths {
			found = found || p == "Users/me/b.txt"
		}
		if !found {
			t.Errorf("V3 %v: the renamed file is not listed: %v", v3, paths)
		}
		b, err := src.Read(ctx, j.Next, j.ID, false)
		if err != nil || len(b.Changes) != 2 || string(b.Changes[0].Name) != "文件 😀.txt" || string(b.Changes[1].Name) != "b.txt" {
			t.Errorf("V3 %v: Read = %+v, %v", v3, b, err)
		}
	}
}
