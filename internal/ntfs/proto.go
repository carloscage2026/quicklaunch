package ntfs

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

// The elevated helper answers the three calls of a Source, over a pipe, to
// the app, which has no rights to open a volume. Each call is a connection of
// its own: it begins with a handshake in which each side shows it has the
// secret the helper was started with, then the client sends one request, and
// the helper answers with one frame, or with frames up to a last, and the
// connection ends. A call is cancelled by closing its connection, and one
// call that waits for the journal does not hold up another.
//
// The requests are only those three, for a drive's volume: the helper never
// opens a file, and runs no other control code than those that read the file
// table and the journal.

const (
	// frameMax is the most a frame may hold: a peer that says more is
	// cut off before anything is allocated for it.
	frameMax = 4 << 20
	// pageSize is about how many bytes of entries a page of an enumeration
	// holds: a million entries are a few hundred pages.
	pageSize = 128 << 10

	secretLen = 32
	nonceLen  = 16
	// handshakeTimeout is how long each side has to answer in the handshake.
	handshakeTimeout = 5 * time.Second
	// requestTimeout is how long a connection that passed the handshake has to
	// say what it wants.
	requestTimeout = 10 * time.Second
	// writeTimeout is how long a frame has to be taken by the other end.
	writeTimeout = 30 * time.Second
)

// The types of the frames: a request from the client, or an answer.
const (
	msgJournal   byte = 1 // drive
	msgEnumerate byte = 2 // drive
	msgRead      byte = 3 // drive, from, journal id, wait

	msgError    byte = 16 // class, text
	msgJournal2 byte = 17 // the journal
	msgEntries  byte = 18 // a page of the entries of an enumeration, which goes on
	msgDone     byte = 19 // the end of an enumeration
	msgBatch    byte = 20 // what a read of the journal returned
)

// The classes of the errors a helper answers with, which the client turns
// back into the errors of this package, so that what it does with them does
// not depend on where the volume is read.
const (
	classOther byte = iota
	classUnavailable
	classNotNTFS
	classNoJournal
	classNeedsElevation
	classCursorLost
	classClosed
)

var (
	errFrame = errors.New("ntfs: malformed frame")
	errAuth  = errors.New("ntfs: the other end does not have the secret")
)

// writeFrame writes a frame: its type, the length of its payload, the payload.
func writeFrame(w io.Writer, typ byte, payload []byte) error {
	if len(payload) > frameMax {
		return fmt.Errorf("%w: %d bytes", errFrame, len(payload))
	}
	b := make([]byte, 0, 5+len(payload))
	b = append(b, typ)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(payload)))
	b = append(b, payload...)
	_, err := w.Write(b)
	return err
}

// readFrame reads a frame. A length above frameMax is refused as soon as
// it is read.
func readFrame(r io.Reader) (typ byte, payload []byte, err error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := binary.LittleEndian.Uint32(hdr[1:])
	if n > frameMax {
		return 0, nil, fmt.Errorf("%w: %d bytes", errFrame, n)
	}
	payload = make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return hdr[0], payload, nil
}

// cursor reads what a frame holds, field by field, and fails on a field that
// runs past its end, so a short or lying frame is an error and not a panic.
type cursor struct {
	b   []byte
	err error
}

func (c *cursor) take(n int) []byte {
	if c.err != nil || n < 0 || n > len(c.b) {
		c.err = errFrame
		return nil
	}
	out := c.b[:n:n]
	c.b = c.b[n:]
	return out
}

func (c *cursor) u8() byte {
	if b := c.take(1); b != nil {
		return b[0]
	}
	return 0
}

func (c *cursor) u16() uint16 {
	if b := c.take(2); b != nil {
		return binary.LittleEndian.Uint16(b)
	}
	return 0
}

func (c *cursor) u32() uint32 {
	if b := c.take(4); b != nil {
		return binary.LittleEndian.Uint32(b)
	}
	return 0
}

func (c *cursor) u64() uint64 {
	if b := c.take(8); b != nil {
		return binary.LittleEndian.Uint64(b)
	}
	return 0
}

// done reports an error for a frame with bytes left over.
func (c *cursor) done() error {
	if c.err == nil && len(c.b) != 0 {
		c.err = errFrame
	}
	return c.err
}

// appendEntry appends the fields of an entry: its names are cut at what a
// field of two bytes holds, which no name of a file system comes near.
func appendEntry(b []byte, e Entry) []byte {
	name := e.Name[:min(len(e.Name), 1<<16-1)]
	b = binary.LittleEndian.AppendUint64(b, e.FRN)
	b = binary.LittleEndian.AppendUint64(b, e.Parent)
	b = binary.LittleEndian.AppendUint32(b, e.Attr)
	b = binary.LittleEndian.AppendUint32(b, e.SecurityID)
	b = binary.LittleEndian.AppendUint16(b, uint16(len(name)))
	return append(b, name...)
}

// entry reads an entry: its name is a view of the frame.
func (c *cursor) entry() Entry {
	e := Entry{FRN: c.u64(), Parent: c.u64(), Attr: c.u32(), SecurityID: c.u32()}
	e.Name = c.take(int(c.u16()))
	return e
}

// The least bytes of an entry and of a change, which bound how many a frame
// can claim to hold.
const (
	entryMin  = 8 + 8 + 4 + 4 + 2
	changeMin = entryMin + 4 + 8
)

func appendChange(b []byte, ch Change) []byte {
	b = appendEntry(b, ch.Entry)
	b = binary.LittleEndian.AppendUint32(b, ch.Reason)
	return binary.LittleEndian.AppendUint64(b, uint64(ch.USN))
}

func (c *cursor) change() Change {
	ch := Change{Entry: c.entry()}
	ch.Reason, ch.USN = c.u32(), int64(c.u64())
	return ch
}

// appendError writes the answer for an error: its class, and its text.
func appendError(err error) []byte {
	class := classOther
	switch {
	case errors.Is(err, ErrNotNTFS):
		class = classNotNTFS
	case errors.Is(err, ErrNoJournal):
		class = classNoJournal
	case errors.Is(err, ErrNeedsElevation):
		class = classNeedsElevation
	case errors.Is(err, ErrCursorLost):
		class = classCursorLost
	case errors.Is(err, ErrClosed):
		class = classClosed
	case errors.Is(err, ErrUnavailable):
		class = classUnavailable
	}
	msg := []byte(err.Error())
	msg = msg[:min(len(msg), 1<<10)]
	b := append([]byte{class}, binary.LittleEndian.AppendUint16(nil, uint16(len(msg)))...)
	return append(b, msg...)
}

// remoteError is an error a helper answered with: it is the error of its
// class, whatever its text, and says what the helper said.
type remoteError struct {
	class error
	text  string
}

func (e *remoteError) Error() string { return e.text }
func (e *remoteError) Unwrap() error { return e.class }

// decodeError turns the payload of an error frame into an error.
func decodeError(payload []byte) error {
	c := cursor{b: payload}
	class, text := c.u8(), string(c.take(int(c.u16())))
	if err := c.done(); err != nil {
		return err
	}
	e := &remoteError{text: "ntfs: the helper: " + text}
	switch class {
	case classUnavailable:
		e.class = ErrUnavailable
	case classNotNTFS:
		e.class = ErrNotNTFS
	case classNoJournal:
		e.class = ErrNoJournal
	case classNeedsElevation:
		e.class = ErrNeedsElevation
	case classCursorLost:
		e.class = ErrCursorLost
	case classClosed:
		e.class = ErrClosed
	}
	return e
}

// The payloads of the answers.

func encodeJournal(j Journal) []byte {
	b := binary.LittleEndian.AppendUint64(nil, j.ID)
	b = binary.LittleEndian.AppendUint64(b, uint64(j.First))
	b = binary.LittleEndian.AppendUint64(b, uint64(j.Next))
	return binary.LittleEndian.AppendUint64(b, j.Serial)
}

func decodeJournalFrame(payload []byte) (Journal, error) {
	c := cursor{b: payload}
	j := Journal{ID: c.u64(), First: int64(c.u64()), Next: int64(c.u64()), Serial: c.u64()}
	return j, c.done()
}

// pageBuilder collects the entries of a page of an enumeration.
type pageBuilder struct {
	b []byte
	n uint32
}

func (p *pageBuilder) add(e Entry) {
	p.b = appendEntry(p.b, e)
	p.n++
}

// full says the page is as big as a page goes.
func (p *pageBuilder) full() bool { return len(p.b) >= pageSize }

// payload returns the page as a frame's payload, and starts another.
func (p *pageBuilder) payload() []byte {
	out := append(binary.LittleEndian.AppendUint32(nil, p.n), p.b...)
	p.b, p.n = p.b[:0], 0
	return out
}

// decodeEntries calls fn for each entry of a page. Names are views of the
// payload.
func decodeEntries(payload []byte, fn func(Entry) error) error {
	c := cursor{b: payload}
	n := c.u32()
	if int64(n)*entryMin > int64(len(payload)) {
		return errFrame // more entries than the payload has bytes for
	}
	for range n {
		e := c.entry()
		if c.err != nil {
			return c.err
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return c.done()
}

func encodeBatch(b Batch) []byte {
	out := binary.LittleEndian.AppendUint64(nil, uint64(b.Next))
	out = binary.LittleEndian.AppendUint32(out, uint32(len(b.Changes)))
	for _, ch := range b.Changes {
		out = appendChange(out, ch)
	}
	return out
}

// decodeBatch decodes what a read of the journal answered: the changes own
// their names.
func decodeBatch(payload []byte) (Batch, error) {
	c := cursor{b: payload}
	b := Batch{Next: int64(c.u64())}
	n := c.u32()
	if int64(n)*changeMin > int64(len(payload)) {
		return Batch{}, errFrame
	}
	b.Changes = make([]Change, 0, n)
	for range n {
		ch := c.change()
		if c.err != nil {
			return Batch{}, c.err
		}
		ch.Name = append([]byte(nil), ch.Name...)
		b.Changes = append(b.Changes, ch)
	}
	return b, c.done()
}

// A request: the drive's letter, then what the kind of request has.

func encodeReadRequest(drive byte, from int64, id uint64, wait bool) []byte {
	b := binary.LittleEndian.AppendUint64([]byte{drive}, uint64(from))
	b = binary.LittleEndian.AppendUint64(b, id)
	if wait {
		return append(b, 1)
	}
	return append(b, 0)
}

type request struct {
	drive byte
	from  int64
	id    uint64
	wait  bool
}

// decodeRequest reads a request of the type given, checking that it is all
// there is, and that the drive is a letter.
func decodeRequest(typ byte, payload []byte) (request, error) {
	c := cursor{b: payload}
	r := request{drive: c.u8()}
	switch typ {
	case msgJournal, msgEnumerate:
	case msgRead:
		r.from, r.id, r.wait = int64(c.u64()), c.u64(), c.u8() != 0
	default:
		return request{}, errors.New("ntfs: a request of a kind the helper does not answer")
	}
	if err := c.done(); err != nil {
		return request{}, err
	}
	if r.drive < 'A' || r.drive > 'Z' {
		return request{}, errors.New("ntfs: a drive is a letter")
	}
	return r, nil
}

func mac(secret []byte, who string, ns, nc []byte) []byte {
	h := hmac.New(sha256.New, secret)
	h.Write([]byte(who))
	h.Write(ns)
	h.Write(nc)
	return h.Sum(nil)
}

// serverHandshake has the other end show it has the secret, and shows it has
// it too, with a nonce from each side so no answer can be played again: the
// server sends a nonce, the client answers with one of its own and the
// HMAC-SHA-256 of both, and the server answers with the HMAC of both, for the
// other side.
func serverHandshake(c net.Conn, secret []byte, timeout time.Duration) error {
	c.SetDeadline(time.Now().Add(timeout))
	defer c.SetDeadline(time.Time{})
	ns := make([]byte, nonceLen)
	if _, err := rand.Read(ns); err != nil {
		return err
	}
	if _, err := c.Write(ns); err != nil {
		return err
	}
	reply := make([]byte, nonceLen+sha256.Size)
	if _, err := io.ReadFull(c, reply); err != nil {
		return err
	}
	nc := reply[:nonceLen]
	if !hmac.Equal(reply[nonceLen:], mac(secret, "client", ns, nc)) {
		return errAuth
	}
	_, err := c.Write(mac(secret, "server", ns, nc))
	return err
}

// clientHandshake is the client's part of it.
func clientHandshake(c net.Conn, secret []byte, timeout time.Duration) error {
	c.SetDeadline(time.Now().Add(timeout))
	defer c.SetDeadline(time.Time{})
	ns := make([]byte, nonceLen)
	if _, err := io.ReadFull(c, ns); err != nil {
		return err
	}
	nc := make([]byte, nonceLen)
	if _, err := rand.Read(nc); err != nil {
		return err
	}
	if _, err := c.Write(append(nc, mac(secret, "client", ns, nc)...)); err != nil {
		return err
	}
	got := make([]byte, sha256.Size)
	if _, err := io.ReadFull(c, got); err != nil {
		return err
	}
	if !hmac.Equal(got, mac(secret, "server", ns, nc)) {
		return errAuth
	}
	return nil
}
