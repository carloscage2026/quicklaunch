// Ntfsprobe tells what the NTFS control codes of the master file table and
// the change journal allow on this machine, drive by drive, and how long
// they take. It is read-only: it opens each fixed drive, asks, and prints
// codes and counts. It never decodes or prints the name of a file.
//
// Run it twice, as the user and elevated, and keep both outputs:
//
//	go run ./tools/ntfsprobe
//	go run ./tools/ntfsprobe -full        # also times listing the whole file table
//
// Its requests are written here from winioctl.h, apart from the ones the
// ntfs package builds, so that a layout wrong in one shows as a different
// answer from the other.
package main

import (
	"context"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"github.com/carloscage2026/quicklaunch/internal/ntfs"
)

// The control code that reads the journal without administrator rights, of
// winioctl.h: CTL_CODE(FILE_DEVICE_FILE_SYSTEM, 234, METHOD_NEITHER,
// FILE_ANY_ACCESS).
const ctlReadUnprivilegedUSNJournal = 0x000903ab

func main() {
	drive := flag.String("drive", "", "probe this drive only, as C")
	full := flag.Bool("full", false, "time the listing of each drive's whole file table")
	flag.Parse()

	elevated := ntfs.IsElevated()
	kind := "unknown"
	if t, err := ntfs.ElevationType(); err == nil {
		kind = map[uint32]string{ntfs.ElevationDefault: "default", ntfs.ElevationFull: "full", ntfs.ElevationLimited: "limited"}[t]
	}
	fmt.Printf("process: elevated=%v token=%s\n", elevated, kind)

	found := false
	for _, root := range fixedDrives() {
		if *drive != "" && !strings.EqualFold(root[:1], strings.TrimSuffix(*drive, ":")) {
			continue
		}
		found = true
		probeDrive(root, *full)
	}
	if !found {
		fmt.Println("no fixed drive to probe")
		os.Exit(1)
	}
}

// fixedDrives returns the roots of the fixed drives, as the index lists them.
func fixedDrives() []string {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	var out []string
	for i := range 26 {
		if mask&(1<<i) == 0 {
			continue
		}
		root := string(rune('A'+i)) + `:\`
		p, err := windows.UTF16PtrFromString(root)
		if err == nil && windows.GetDriveType(p) == windows.DRIVE_FIXED {
			out = append(out, root)
		}
	}
	return out
}

// result says how a call ended: ok, or the Windows error code.
func result(err error) string {
	if err == nil {
		return "ok"
	}
	var we ntfs.WinError
	if errors.As(err, &we) {
		return fmt.Sprintf("error %d (%s)", uint32(we), syscall.Errno(we).Error())
	}
	if errors.Is(err, ntfs.ErrNeedsElevation) {
		return "error 5 (access denied)"
	}
	return err.Error()
}

func probeDrive(root string, full bool) {
	fmt.Printf("\ndrive %s\n", root[:2])
	for _, a := range []struct {
		name   string
		access uint32
	}{{"access 0", 0}, {"GENERIC_READ", windows.GENERIC_READ}} {
		dev, err := ntfs.OpenDevice(root, a.access)
		fmt.Printf("  open with %s: %s\n", a.name, result(err))
		if err != nil {
			continue
		}
		probeHandle(dev, a.name, full && a.access == windows.GENERIC_READ)
		dev.Close()
	}
}

func probeHandle(dev ntfs.Device, name string, full bool) {
	ctx := context.Background()
	say := func(format string, args ...any) { fmt.Printf("    ["+name+"] "+format+"\n", args...) }

	// The volume.
	vol := make([]byte, 96)
	n, err := dev.Control(ctx, ntfs.CtlGetNTFSVolumeData, nil, vol)
	say("volume data: %s, %d bytes", result(err), n)

	// The journal.
	out := make([]byte, 80)
	n, err = dev.Control(ctx, ntfs.CtlQueryUSNJournal, nil, out)
	say("query journal: %s, %d bytes", result(err), n)
	if err != nil || n < 24 {
		return
	}
	id := binary.LittleEndian.Uint64(out[0:])
	first, next := binary.LittleEndian.Uint64(out[8:]), binary.LittleEndian.Uint64(out[16:])
	say("journal holds %d bytes of changes", next-first)

	// Reads: nothing to wait for, from the end; and what the journal holds.
	buf := make([]byte, 64<<10)
	n, err = dev.Control(ctx, ntfs.CtlReadUSNJournal, readRequest(next, id, false), buf)
	say("read journal from its end, not waiting: %s, %d bytes (8 is nothing new)", result(err), n)
	n, err = dev.Control(ctx, ntfs.CtlReadUSNJournal, readRequest(first, id, false), buf)
	say("read journal from its start, not waiting: %s, %d bytes, %d records", result(err), n, countRecords(buf, n))
	_, err = dev.Control(ctx, ntfs.CtlReadUSNJournal, readRequest(next, id+1, false), buf)
	say("read journal with another id: %s", result(err))
	n, err = dev.Control(ctx, ntfs.CtlReadUSNJournal, readRequest(first+1, id, false), buf)
	say("read journal from a position that is no record: %s, %d bytes", result(err), n)

	waiting(dev, name, id, next)

	// The file table.
	enumBuf := make([]byte, 1<<20)
	n, err = dev.Control(ctx, ntfs.CtlEnumUSNData, enumRequest(0), enumBuf)
	say("enumerate, first page: %s, %d bytes", result(err), n)
	if err == nil && n >= 8 {
		st := pageStats(enumBuf[8:n])
		say("first page: %d records, %d folders, %d hidden or system, %d reparse points, %d with a security id, %d security ids",
			st.records, st.dirs, st.hidden, st.reparse, st.withSecurity, len(st.ids))
	}
	if full {
		listAll(dev, name)
	}

	// The unprivileged read of the journal.
	n, err = dev.Control(ctx, ctlReadUnprivilegedUSNJournal, readRequestV1(next, id, false), buf)
	say("read journal unprivileged, from its end: %s, %d bytes", result(err), n)
	n, err = dev.Control(ctx, ctlReadUnprivilegedUSNJournal, readRequestV1(first, id, false), buf)
	say("read journal unprivileged, from its start: %s, %d bytes, %d records", result(err), n, countRecords(buf, n))
}

// waiting tells how a read that waits for a change behaves: it must stay
// outstanding until a change comes or it is cancelled, whatever the
// time-out of its request says, and a cancel must end it quickly.
func waiting(dev ntfs.Device, name string, id, from uint64) {
	say := func(format string, args ...any) { fmt.Printf("    ["+name+"] "+format+"\n", args...) }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type outcome struct {
		n   int
		err error
		at  time.Time
	}
	done := make(chan outcome, 1)
	start := time.Now()
	go func() {
		buf := make([]byte, 64<<10)
		n, err := dev.Control(ctx, ntfs.CtlReadUSNJournal, readRequest(from, id, true), buf)
		done <- outcome{n, err, time.Now()}
	}()
	select {
	case o := <-done:
		say("read that waits: returned by itself after %v with %s, %d bytes (a busy volume has changes; 8 bytes would mean the time-out ended it)",
			o.at.Sub(start).Round(time.Millisecond), result(o.err), o.n)
		return
	case <-time.After(3 * time.Second):
		say("read that waits: still outstanding after 3 s, as documented")
	}
	cancelled := time.Now()
	cancel()
	select {
	case o := <-done:
		say("cancel: the read ended %v after it, with %s (the limit is 100 ms)", o.at.Sub(cancelled).Round(time.Millisecond), result(o.err))
	case <-time.After(10 * time.Second):
		say("cancel: the read did not end within 10 s")
	}
}

// listAll lists the whole file table and says how long it took.
func listAll(dev ntfs.Device, name string) {
	buf := make([]byte, 1<<20)
	in := enumRequest(0)
	start := time.Now()
	records, pages := 0, 0
	for {
		n, err := dev.Control(context.Background(), ntfs.CtlEnumUSNData, in, buf)
		if err != nil {
			if !errors.Is(err, ntfs.ErrorHandleEOF) {
				fmt.Printf("    [%s] listing stopped: %s\n", name, result(err))
			}
			break
		}
		if n < 8 {
			break
		}
		pages++
		records += countRecords(buf, n)
		copy(in[:8], buf[:8])
	}
	took := time.Since(start)
	fmt.Printf("    [%s] listed the whole file table: %d records in %d pages, %v (%.0f records/s)\n",
		name, records, pages, took.Round(time.Millisecond), float64(records)/took.Seconds())
}

// enumRequest returns an MFT_ENUM_DATA_V0 from a file reference number.
func enumRequest(start uint64) []byte {
	b := make([]byte, 24)
	binary.LittleEndian.PutUint64(b, start)
	binary.LittleEndian.PutUint64(b[16:], math.MaxInt64) // HighUsn
	return b
}

const structural = 0x100 | 0x200 | 0x800 | 0x1000 | 0x2000 | 0x8000 | 0x10000

// readRequest returns a READ_USN_JOURNAL_DATA_V0.
func readRequest(from, id uint64, wait bool) []byte {
	b := make([]byte, 40)
	binary.LittleEndian.PutUint64(b, from)
	binary.LittleEndian.PutUint32(b[8:], structural)
	if wait {
		binary.LittleEndian.PutUint64(b[16:], 1) // Timeout
		binary.LittleEndian.PutUint64(b[24:], 1) // BytesToWaitFor
	}
	binary.LittleEndian.PutUint64(b[32:], id)
	return b
}

// readRequestV1 returns a READ_USN_JOURNAL_DATA_V1: the V0 and the major
// versions of the records it accepts.
func readRequestV1(from, id uint64, wait bool) []byte {
	b := append(readRequest(from, id, wait), make([]byte, 8)...)
	binary.LittleEndian.PutUint16(b[40:], 2) // MinMajorVersion
	binary.LittleEndian.PutUint16(b[42:], 2) // MaxMajorVersion
	return b
}

// pageInfo counts what the records of a page say, and not their names.
type pageInfo struct {
	records, dirs, hidden, reparse, withSecurity int
	ids                                          map[uint32]bool
}

// pageStats reads the records after the 8 bytes that start what a call
// returned, USN_RECORD_V2 as an enumeration and a read of version 0 give
// them, and stops at one it does not understand.
func pageStats(b []byte) pageInfo {
	st := pageInfo{ids: map[uint32]bool{}}
	for len(b) >= 8 {
		n := int(binary.LittleEndian.Uint32(b))
		if n < 60 || n > len(b) || n%8 != 0 {
			break
		}
		if binary.LittleEndian.Uint16(b[4:]) == 2 {
			st.records++
			sec, attr := binary.LittleEndian.Uint32(b[48:]), binary.LittleEndian.Uint32(b[52:])
			if attr&0x10 != 0 {
				st.dirs++
			}
			if attr&0x6 != 0 {
				st.hidden++
			}
			if attr&0x400 != 0 {
				st.reparse++
			}
			if sec != 0 {
				st.withSecurity++
			}
			st.ids[sec] = true
		}
		b = b[n:]
	}
	return st
}

// countRecords counts the records of what a call returned in its first n
// bytes of buf, after the 8 that say where to go on.
func countRecords(buf []byte, n int) int {
	if n < 8 || n > len(buf) {
		return 0
	}
	return pageStats(buf[8:n]).records
}
