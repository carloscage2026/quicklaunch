//go:build windows

package ntfs_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/carloscage2026/quicklaunch/internal/ntfs"
)

// These tests read the volume the temporary folder is on, with the system's
// calls. They skip when the process has not the rights to open a volume, so
// a plain `go test` passes anywhere; run them elevated to try them.

const winGuard = time.Minute // turns a hang into a failure, never tuned

var uniqueCount atomic.Int64

// uniqueName returns a name no other file of the volume has.
func uniqueName(suffix string) string {
	return fmt.Sprintf("ql-ntfs-test-%d-%d%s", os.Getpid(), uniqueCount.Add(1), suffix)
}

// openTempVolume opens the volume of the temporary folder, and skips the
// test when it cannot be read.
func openTempVolume(t *testing.T) (ntfs.Source, ntfs.Journal) {
	t.Helper()
	root := filepath.VolumeName(os.TempDir()) + `\`
	src, err := ntfs.NewProvider().Open(context.Background(), root, false)
	if errors.Is(err, ntfs.ErrUnavailable) {
		t.Skipf("the volume of the temporary folder cannot be read: %v", err)
	} else if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { src.Close() })
	j, err := src.Journal(context.Background())
	if errors.Is(err, ntfs.ErrNoJournal) {
		t.Skip("the volume has no change journal")
	} else if err != nil {
		t.Fatal(err)
	}
	return src, j
}

// fileID returns the reference number of the file at path.
func fileID(t *testing.T, path string) uint64 {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		t.Fatal(err)
	}
	return uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)
}

func TestNotElevatedCannotOpenAVolume(t *testing.T) {
	if ntfs.IsElevated() {
		t.Skip("the process has administrator rights")
	}
	root := filepath.VolumeName(os.TempDir()) + `\`
	if p, err := windows.UTF16PtrFromString(root); err != nil || windows.GetDriveType(p) != windows.DRIVE_FIXED {
		t.Skip("the temporary folder is not on a fixed drive")
	}
	src, err := ntfs.NewProvider().Open(context.Background(), root, false)
	if src != nil || !errors.Is(err, ntfs.ErrNeedsElevation) || !errors.Is(err, ntfs.ErrUnavailable) {
		t.Errorf("Open = %v, %v, want ErrNeedsElevation", src, err)
	}
}

func TestProviderOnlyOpensDriveRoots(t *testing.T) {
	for _, root := range []string{``, `C:`, `C:\Windows`, `\\server\share`, `/`} {
		if src, err := ntfs.NewProvider().Open(context.Background(), root, false); src != nil || !errors.Is(err, ntfs.ErrUnavailable) {
			t.Errorf("Open(%q) = %v, %v, want ErrUnavailable", root, src, err)
		}
	}
}

func TestVolumeJournalSeesFileChanges(t *testing.T) {
	src, j := openTempVolume(t)
	dir := t.TempDir()
	dirID := fileID(t, dir)

	name := uniqueName(".txt")
	renamed := uniqueName("-renamed.txt")
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	id := fileID(t, path)
	if err := os.Rename(path, filepath.Join(dir, renamed)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, renamed)); err != nil {
		t.Fatal(err)
	}

	// Read from where the journal was before, until what was done to the
	// file is all there.
	ctx, cancel := context.WithTimeout(context.Background(), winGuard)
	defer cancel()
	want := ntfs.ReasonCreate | ntfs.ReasonRenameNew | ntfs.ReasonDelete
	var seen uint32
	cursor := j.Next
	for seen&want != want {
		b, err := src.Read(ctx, cursor, j.ID, true)
		if err != nil {
			t.Fatalf("Read: %v (reasons seen: %#x of %#x)", err, seen, want)
		}
		cursor = b.Next
		for _, c := range b.Changes {
			if c.FRN != id {
				continue
			}
			if c.Parent != dirID {
				t.Errorf("a change of the file says its folder is %#x, want %#x", c.Parent, dirID)
			}
			if n := string(c.Name); n != name && n != renamed { // the name it had, or the one it has
				t.Errorf("a change of the file has the name %q", n)
			}
			seen |= c.Reason
		}
	}
}

func TestVolumeEnumerateFindsAFile(t *testing.T) {
	src, _ := openTempVolume(t)
	dir := t.TempDir()
	dirID := fileID(t, dir)
	name := uniqueName(".txt")
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	id := fileID(t, path)

	errFound := errors.New("found")
	var found ntfs.Entry
	ctx, cancel := context.WithTimeout(context.Background(), winGuard)
	defer cancel()
	err := src.Enumerate(ctx, func(e ntfs.Entry) error {
		if e.FRN == id {
			found = e
			found.Name = append([]byte(nil), e.Name...)
			return errFound
		}
		return nil
	})
	if !errors.Is(err, errFound) {
		t.Fatalf("Enumerate = %v: the file was not listed", err)
	}
	if string(found.Name) != name || found.Parent != dirID || found.Attr&ntfs.AttrDirectory != 0 {
		t.Errorf("listed as %q in %#x with attributes %#x, want %q in %#x as a file", found.Name, found.Parent, found.Attr, name, dirID)
	}
	if found.FRN>>48 == 0 {
		t.Errorf("the reference number %#x has no sequence number", found.FRN)
	}
}

func TestVolumeReadCursorLost(t *testing.T) {
	src, j := openTempVolume(t)
	ctx := context.Background()
	if _, err := src.Read(ctx, j.Next, j.ID+1, false); !errors.Is(err, ntfs.ErrCursorLost) {
		t.Errorf("Read with another journal id = %v, want ErrCursorLost", err)
	}
	if j.First > 1 {
		if _, err := src.Read(ctx, 1, j.ID, false); !errors.Is(err, ntfs.ErrCursorLost) {
			t.Errorf("Read from before the journal's start = %v, want ErrCursorLost", err)
		}
	}
	if _, err := src.Read(ctx, j.Next, j.ID, false); err != nil {
		t.Errorf("Read from the journal's end = %v", err)
	}
}

// TestVolumeReadEnds checks that a read that waits for a change ends with
// its context, and with Close: it is outstanding in the system until then,
// and a busy volume has changes to return now and then, so it reads on
// until told to stop. The context is cancelled a little further into the
// read each time, to meet the read in each of its states.
func TestVolumeReadEnds(t *testing.T) {
	src, j := openTempVolume(t)
	reading := func(ctx context.Context) (started <-chan struct{}, done <-chan error) {
		s, d := make(chan struct{}), make(chan error, 1)
		go func() {
			close(s)
			cursor := j.Next
			for {
				b, err := src.Read(ctx, cursor, j.ID, true)
				if err != nil {
					d <- err
					return
				}
				cursor = b.Next
			}
		}()
		return s, d
	}
	for i := range 20 {
		ctx, cancel := context.WithCancel(context.Background())
		started, done := reading(ctx)
		<-started
		for range i {
			runtime.Gosched()
		}
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("round %d: Read ended with %v, want the context's error", i, err)
			}
		case <-time.After(winGuard):
			t.Fatalf("round %d: Read did not end with its context", i)
		}
	}

	started, done := reading(context.Background())
	<-started
	if err := src.Close(); err != nil {
		t.Errorf("Close = %v", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ntfs.ErrClosed) {
			t.Errorf("Read ended with %v after Close, want ErrClosed", err)
		}
	case <-time.After(winGuard):
		t.Fatal("Read did not end with Close")
	}
}
