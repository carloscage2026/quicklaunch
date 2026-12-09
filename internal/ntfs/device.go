package ntfs

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// Device is a volume as DeviceIoControl sees it, all of the system that
// this package calls. Everything around the calls (the requests, the
// paging of an enumeration, the decoding, the mapping of errors, closing
// while a read waits) is the same whichever Device is below, so it is
// tested with ntfstest's, on every system.
type Device interface {
	// Control runs a control code on the volume, with in as its input
	// and out as its output buffer, and returns the number of bytes it
	// wrote to out. It fails with a WinError, or an error that wraps one.
	// A call that waits, as a read of the journal for a change, ends as
	// soon as it can when ctx is done, and returns ctx's error: each call
	// is ended by its own context, so one that stops does not stop others
	// on the same volume. On Windows that takes a handle opened for
	// overlapped I/O, and the cancel of one request.
	Control(ctx context.Context, code uint32, in, out []byte) (int, error)
	// Close releases the volume. No call is in progress when it is made.
	Close() error
}

const (
	// enumBuffer is the size of the output buffer of an enumeration: the
	// records come a megabyte at a time.
	enumBuffer = 1 << 20
	// readBuffer is the size of the output buffer of a read of the
	// journal, which holds a few hundred records. A read that fills it is
	// followed at once by another.
	readBuffer = 64 << 10
)

// NewSource returns a Source that reads the volume of dev. It takes
// dev: it closes it when it fails, and the Source's Close closes it. It
// returns ErrNotNTFS for a volume of another file system.
func NewSource(dev Device) (Source, error) {
	// NTFS_VOLUME_DATA_BUFFER, 96 bytes, starts with the serial number.
	// The call fails on other file systems. The buffers of the calls are
	// made on the heap: the system may write to them after the call that
	// made them has been scheduled out, and a stack can move.
	vol := make([]byte, 96)
	n, err := dev.Control(context.Background(), CtlGetNTFSVolumeData, nil, vol)
	if err == nil {
		var serial uint64
		if serial, err = decodeSerial(vol[:min(n, len(vol))]); err == nil {
			ctx, stop := context.WithCancel(context.Background())
			return &deviceSource{dev: dev, serial: serial, ctx: ctx, stop: stop}, nil
		}
	}
	dev.Close() // nothing to do with a failure to close a volume that is not read
	switch {
	case errors.Is(err, ErrorInvalidFunction):
		return nil, ErrNotNTFS
	case errors.Is(err, ErrorAccessDenied):
		return nil, ErrNeedsElevation
	}
	return nil, fmt.Errorf("%w: reading the volume's data: %w", ErrUnavailable, err)
}

// deviceSource is a Source over a Device.
type deviceSource struct {
	dev    Device
	serial uint64

	// ctx is done once Close has begun, which ends the calls in progress.
	ctx  context.Context
	stop context.CancelFunc

	mu     sync.Mutex // guards closed, and the adding to calls
	closed bool
	calls  sync.WaitGroup // the calls in progress
}

// call runs a control code unless Close has begun, and ends it as Close or
// ctx say.
func (s *deviceSource) call(ctx context.Context, code uint32, in, out []byte) (int, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, ErrClosed
	}
	s.calls.Add(1)
	s.mu.Unlock()
	defer s.calls.Done()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(s.ctx, cancel)() // a source closed ends its calls
	n, err := s.dev.Control(ctx, code, in, out)
	if err != nil && s.ctx.Err() != nil {
		err = ErrClosed // it ended because Close ended it, whatever it says
	}
	return n, err
}

func (s *deviceSource) Journal(ctx context.Context) (Journal, error) {
	if err := ctx.Err(); err != nil {
		return Journal{}, err
	}
	out := make([]byte, 80) // USN_JOURNAL_DATA_V0 is 56 bytes, V1 and V2 longer
	n, err := s.call(ctx, CtlQueryUSNJournal, nil, out)
	switch {
	case errors.Is(err, ErrorJournalNotActive), errors.Is(err, ErrorJournalDeleteInProgress):
		return Journal{}, ErrNoJournal
	case errors.Is(err, ErrorAccessDenied):
		return Journal{}, ErrNeedsElevation
	case err != nil:
		return Journal{}, fmt.Errorf("ntfs: querying the journal: %w", err)
	}
	return decodeJournal(out[:min(n, len(out))], s.serial)
}

func (s *deviceSource) Enumerate(ctx context.Context, fn func(Entry) error) error {
	var dec decoder
	in := enumRequest(0)
	buf := make([]byte, enumBuffer)
	var prev uint64 // the number of the record the last call ended at
	for pages := 0; ; pages++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := s.call(ctx, CtlEnumUSNData, in, buf)
		if errors.Is(err, ErrorHandleEOF) {
			return nil
		} else if err != nil {
			return fmt.Errorf("ntfs: listing the volume: %w", err)
		}
		if n < 8 || n > len(buf) {
			return errBadRecord
		}
		next, err := dec.enum(buf[:n], fn)
		if err != nil {
			return err
		}
		if n == 8 {
			return nil // no records: the end, said without the error
		}
		// The numbers of the records in a reference number are what move
		// on, not the whole of it: its sequence numbers do not. A call that
		// does not move on would repeat for ever.
		if RecordNumber(next) <= prev && pages > 0 {
			return fmt.Errorf("ntfs: listing the volume stopped at record %d", RecordNumber(next))
		}
		prev = RecordNumber(next)
		le.PutUint64(in, next) // the first 8 bytes say where the next call starts
	}
}

func (s *deviceSource) Read(ctx context.Context, from int64, id uint64, wait bool) (Batch, error) {
	if err := ctx.Err(); err != nil {
		return Batch{}, err
	}
	in := readRequest(from, id, wait)
	buf := make([]byte, readBuffer)
	n, err := s.call(ctx, CtlReadUSNJournal, in, buf)
	if err != nil {
		return Batch{}, mapJournalError(err)
	}
	if n < 8 || n > len(buf) {
		return Batch{}, errBadRecord
	}
	var dec decoder
	return dec.read(buf[:n])
}

// mapJournalError says that a position the journal no longer holds, and a
// journal that is not the one the position is of, are the same to the
// caller: the position is of no use. It lists the volume again, not more
// than once a minute, whatever the cause.
func mapJournalError(err error) error {
	switch {
	case errors.Is(err, ErrorJournalEntryDeleted), errors.Is(err, ErrorJournalNotActive),
		errors.Is(err, ErrorJournalDeleteInProgress), errors.Is(err, ErrorInvalidParameter):
		return fmt.Errorf("%w: %w", ErrCursorLost, err)
	}
	return err
}

func (s *deviceSource) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	s.stop()       // ends the calls in progress...
	s.calls.Wait() // ...and waits for them to return
	return s.dev.Close()
}
