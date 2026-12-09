package ntfstest

import (
	"math"
	"sync"
	"time"

	"github.com/carloscage2026/quicklaunch/internal/ntfs"
)

// Windows errors the system answers with that ntfs does not name.
const (
	errorInvalidHandle      ntfs.WinError = 6
	errorInsufficientBuffer ntfs.WinError = 122
	errorOperationAborted   ntfs.WinError = 995
)

// Device returns the volume as the system's DeviceIoControl answers for
// it: a handle each call of which is bytes in and bytes out. A volume can
// have any number of them, as it can have any number of handles open.
func (v *Volume) Device() ntfs.Device {
	return &device{v: v, cancel: make(chan struct{})}
}

// Source returns a Source that reads the volume through a Device of it.
func (v *Volume) Source() (ntfs.Source, error) {
	return ntfs.NewSource(v.Device())
}

// device is a handle to a volume.
type device struct {
	v *Volume

	mu     sync.Mutex
	cancel chan struct{} // closed, and replaced, by Cancel
	closed bool
}

func (d *device) Control(code uint32, in, out []byte) (int, error) {
	d.mu.Lock()
	closed := d.closed
	d.mu.Unlock()
	if closed {
		return 0, errorInvalidHandle
	}
	if fn := d.v.Inject; fn != nil {
		if err := fn(code); err != nil {
			return 0, err
		}
	}
	switch code {
	case ntfs.CtlGetNTFSVolumeData:
		return d.volumeData(out)
	case ntfs.CtlQueryUSNJournal:
		return d.query(out)
	case ntfs.CtlEnumUSNData:
		return d.enum(in, out)
	case ntfs.CtlReadUSNJournal:
		return d.read(in, out)
	}
	return 0, ntfs.ErrorInvalidFunction
}

// Cancel ends the calls waiting now, and not those made after: as
// CancelIoEx does.
func (d *device) Cancel() {
	d.mu.Lock()
	defer d.mu.Unlock()
	close(d.cancel)
	d.cancel = make(chan struct{})
}

func (d *device) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	return nil
}

// cancelled returns the channel Cancel closes next.
func (d *device) cancelled() chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cancel
}

// volumeData answers FSCTL_GET_NTFS_VOLUME_DATA with an
// NTFS_VOLUME_DATA_BUFFER, 96 bytes, of which the serial number is first.
func (d *device) volumeData(out []byte) (int, error) {
	if len(out) < 96 {
		return 0, errorInsufficientBuffer
	}
	clear(out[:96])
	le.PutUint64(out[0:], d.v.serial)
	le.PutUint32(out[40:], 512)  // BytesPerSector
	le.PutUint32(out[44:], 4096) // BytesPerCluster
	le.PutUint32(out[48:], 1024) // BytesPerFileRecordSegment
	return 96, nil
}

// query answers FSCTL_QUERY_USN_JOURNAL with a USN_JOURNAL_DATA_V0, 56
// bytes.
func (d *device) query(out []byte) (int, error) {
	v := d.v
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.active {
		return 0, ntfs.ErrorJournalNotActive
	}
	if len(out) < 56 {
		return 0, errorInsufficientBuffer
	}
	clear(out[:56])
	le.PutUint64(out[0:], v.journalID)
	le.PutUint64(out[8:], uint64(v.first))
	le.PutUint64(out[16:], uint64(v.next))
	le.PutUint64(out[24:], uint64(v.first)) // LowestValidUsn
	le.PutUint64(out[32:], math.MaxInt64)   // MaxUsn
	le.PutUint64(out[40:], 32<<20)          // MaximumSize
	le.PutUint64(out[48:], 4<<20)           // AllocationDelta
	return 56, nil
}

// enum answers FSCTL_ENUM_USN_DATA: the number of the last record in the
// page, as where the next call starts, then the records of the files after
// the one the call starts from, in the order of their records, as many as
// fit. The end is an error, as it is on the system.
func (d *device) enum(in, out []byte) (int, error) {
	if len(in) < 24 {
		return 0, ntfs.ErrorInvalidParameter // MFT_ENUM_DATA_V0
	}
	start := le.Uint64(in)
	low, high := int64(le.Uint64(in[8:])), int64(le.Uint64(in[16:]))
	if len(out) < 8 {
		return 0, errorInsufficientBuffer
	}
	v := d.v
	v.mu.Lock()
	defer v.mu.Unlock()
	n, count, last := 8, 0, uint64(0)
	from := uint64(0)
	if start != 0 {
		from = ntfs.RecordNumber(start) + 1 // the call starts after the file it is given
	}
	for num := from; num < uint64(len(v.recs)); num++ {
		r := v.recs[num]
		if r == nil || r.usn < low || r.usn > high {
			continue
		}
		rec := appendRecord(nil, v.V3, r.frn(), r.parent, r.usn, 0, r.secID, r.attr, r.name)
		if n+len(rec) > len(out) {
			if count == 0 {
				return 0, errorInsufficientBuffer
			}
			break
		}
		n += copy(out[n:], rec)
		count++
		last = r.frn()
	}
	if count == 0 {
		return 0, ntfs.ErrorHandleEOF
	}
	le.PutUint64(out, last)
	return n, nil
}

// read answers FSCTL_READ_USN_JOURNAL. Records that match the reasons it
// asks for are returned, and, when there are none yet and it is given a
// time to wait, it waits for the first, until that time is over.
func (d *device) read(in, out []byte) (int, error) {
	if len(in) < 40 {
		return 0, ntfs.ErrorInvalidParameter // READ_USN_JOURNAL_DATA_V0
	}
	start := int64(le.Uint64(in))
	mask, onlyClose := le.Uint32(in[8:]), le.Uint32(in[12:]) != 0
	timeout, wantBytes := time.Duration(le.Uint64(in[16:]))*time.Second, le.Uint64(in[24:])
	id := le.Uint64(in[32:])

	v := d.v
	var expire <-chan time.Time // nil until it is needed, and never when waiting for ever
	for {
		v.mu.Lock()
		switch {
		case !v.active:
			v.mu.Unlock()
			return 0, ntfs.ErrorJournalNotActive
		case id != v.journalID:
			v.mu.Unlock()
			return 0, ntfs.ErrorInvalidParameter
		case start < v.first:
			v.mu.Unlock()
			return 0, ntfs.ErrorJournalEntryDeleted
		case start > v.next || !v.boundary(start):
			v.mu.Unlock()
			return 0, ntfs.ErrorInvalidParameter
		}
		n, count, err := v.collect(out, start, mask, onlyClose)
		changed := v.changed
		v.mu.Unlock()
		if err != nil || count > 0 || wantBytes == 0 {
			return n, err
		}
		if expire == nil && timeout > 0 {
			expire = v.after(timeout)
		}
		if fn := v.OnWait; fn != nil {
			fn()
		}
		select {
		case <-changed: // look again: the record may be of no interest
		case <-expire:
			return n, nil // what collect found: nothing, and where the journal ends
		case <-d.cancelled():
			return 0, errorOperationAborted
		}
	}
}

// after returns a channel that gets a value once d has passed, by the
// volume's clock.
func (v *Volume) after(d time.Duration) <-chan time.Time {
	if v.Clock != nil {
		return v.Clock.After(d)
	}
	return time.After(d)
}
