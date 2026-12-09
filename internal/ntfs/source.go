// Package ntfs reads what an NTFS volume knows about its files: the records
// of its master file table (MFT), which list every file and folder of the
// volume in one pass, and the change journal (USN journal), which says what
// changed since. The file index lists a drive from them in seconds and
// hears of changes within one, where walking the folders takes minutes.
//
// Everything here is plain Go, without cgo. The bytes the system returns
// are decoded with encoding/binary rather than cast to structs, so nothing
// depends on alignment, and a buffer that is cut short or lies about its
// lengths is an error, never a read past its end. Only the files ending in
// _windows.go call the system, and they are thin: the logic around the
// calls, in this package's other files, runs and is tested on every system,
// against ntfstest's volume.
package ntfs

import (
	"context"
	"errors"
	"fmt"
)

// Provider opens the NTFS volume of a drive root such as `C:\`.
type Provider interface {
	// Open returns a Source for the volume root is the root of. mayElevate
	// says the user turned the fast path on, so a prompt asking for
	// administrator rights may be shown: Open then waits for the answer,
	// which is why it takes a context and is never called on the main
	// thread. An error that is ErrUnavailable means the volume cannot be
	// read, and the caller keeps to the walk of the folders and the watch.
	Open(ctx context.Context, root string, mayElevate bool) (Source, error)
}

// Source reads one volume. These calls are all the elevated helper
// answers, over a pipe, so the index is the same whether it reads the
// volume itself or through the helper. A Source is safe for concurrent
// use.
type Source interface {
	// Journal returns what the volume's change journal holds now.
	Journal(ctx context.Context) (Journal, error)
	// Enumerate calls fn for each file record of the MFT, in the order of
	// the records, and returns when they are all read, fn fails (its error
	// is returned) or ctx is done. Entry.Name is valid until fn returns.
	Enumerate(ctx context.Context, fn func(Entry) error) error
	// Read returns the changes written to the journal from usn on: only
	// those of a folder's structure, a file's creation, removal, rename,
	// attributes and rights, not its data. Batch.Next is where to read
	// from next, which may be past the last change: the journal holds more
	// than what Read asks for. With wait set and no change yet, it waits
	// for the first, until ctx is done or the Source is closed, which end
	// it with an error; the system's own time-out is not relied on, for it
	// does not return a read that found nothing. It returns ErrCursorLost
	// when the journal no longer holds from, or has another id than the
	// one given.
	Read(ctx context.Context, from int64, id uint64, wait bool) (Batch, error)
	// Close ends the calls waiting in other goroutines, which return
	// ErrClosed, then releases the volume.
	Close() error
}

// Journal says what a volume's change journal holds.
type Journal struct {
	// ID changes when the journal is deleted and made again: a position in
	// one is of no use in the other.
	ID uint64
	// First is the oldest position the journal still holds, and Next where
	// the next change will be written.
	First, Next int64
	// Serial is the volume's serial number: a snapshot of another volume
	// is not used, as its positions mean nothing here.
	Serial uint64
}

// Entry is a file or a folder of a volume.
type Entry struct {
	// FRN is the file's reference number: 48 bits of the number of its MFT
	// record and 16 of a sequence number, which changes as the record is
	// used for another file. Parent is its folder's.
	FRN, Parent uint64
	// Attr is the file's attributes (FILE_ATTRIBUTE_*), and SecurityID the
	// number of its security descriptor, the same for the files that share
	// one.
	Attr, SecurityID uint32
	// Name is the file's name in UTF-8.
	Name []byte
}

// Change is a change the journal recorded to a file.
type Change struct {
	// Entry says what the file is after the change: its name, folder and
	// attributes. Name is a copy the Change owns.
	Entry
	// Reason says what happened (the Reason constants), and USN where in
	// the journal.
	Reason uint32
	USN    int64
}

// Batch is what Read returned.
type Batch struct {
	Changes []Change
	// Next is the position to keep once Changes are applied. It may be
	// beyond the last change: the journal holds more than what Read asks
	// for.
	Next int64
}

var (
	// ErrUnavailable is returned for a volume that cannot be read. The
	// errors below that say why wrap it, so a caller that does not care
	// tests for this one and the settings window tests for them.
	ErrUnavailable = errors.New("ntfs: the volume cannot be read")

	// ErrNotNTFS is returned for a volume of another file system.
	ErrNotNTFS = fmt.Errorf("%w: not NTFS", ErrUnavailable)
	// ErrNoJournal is returned for a volume whose change journal is not
	// active. Nothing here makes one: that changes the volume.
	ErrNoJournal = fmt.Errorf("%w: no active journal", ErrUnavailable)
	// ErrNeedsElevation is returned when reading the volume takes
	// administrator rights the process does not have.
	ErrNeedsElevation = fmt.Errorf("%w: needs administrator rights", ErrUnavailable)
	// ErrDeclined is returned when the user refused, or did not answer, the
	// prompt asking for administrator rights.
	ErrDeclined = fmt.Errorf("%w: the prompt was declined", ErrUnavailable)
	// ErrStandardUser is returned when the account cannot get
	// administrator rights, but by the credentials of another account, whose
	// files and rights are not the user's.
	ErrStandardUser = fmt.Errorf("%w: the account cannot elevate", ErrUnavailable)

	// ErrHelperLost is returned when the elevated helper did not start, or
	// ended: the volumes are not read through it again before the setting that
	// allows it is turned off and on.
	ErrHelperLost = fmt.Errorf("%w: the helper is not running", ErrUnavailable)

	// ErrCursorLost is returned by Read when the journal no longer holds
	// the position asked for, or is another journal. The caller lists the
	// volume again.
	ErrCursorLost = errors.New("ntfs: the journal no longer holds the cursor")

	// ErrClosed is returned by the calls of a Source that was closed.
	ErrClosed = errors.New("ntfs: the source is closed")
)

// Restricted is implemented by a Source that reads more of a volume than the
// user may see: the helper's has administrator rights, and lists the folders
// of the other accounts, which a walk of the folders by the user does not.
type Restricted interface {
	Restricted() bool
}

// IsRestricted reports whether src reads more than the user may see, so the
// index leaves out the folders the user cannot list.
func IsRestricted(src Source) bool {
	r, ok := src.(Restricted)
	return ok && r.Restricted()
}

// Resetter is implemented by a Provider that remembers answers it was given,
// as the user's No to the prompt: the index calls Reset when the user turns
// the setting that allows the prompt on, so a No before is not held against
// them.
type Resetter interface {
	Reset()
}
