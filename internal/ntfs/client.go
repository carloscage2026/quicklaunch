package ntfs

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"
)

// Dialer connects to a helper: one new connection each time, which is one call.
type Dialer func(ctx context.Context) (net.Conn, error)

// remote is the Source of a drive's volume that a helper reads, over
// connections it makes with dial. Closing it ends the calls in progress, and
// closes no volume: the helper has them, and goes with the app.
type remote struct {
	dial   Dialer
	secret []byte
	drive  byte

	ctx  context.Context
	stop context.CancelFunc
	mu   sync.Mutex
	conn map[net.Conn]struct{} // the connections of the calls in progress
	done bool
	wg   sync.WaitGroup
}

// NewRemote returns the Source of the volume of a drive, `C` for `C:\`, that
// the helper behind dial reads.
func NewRemote(dial Dialer, secret []byte, drive byte) Source {
	ctx, stop := context.WithCancel(context.Background())
	return &remote{dial: dial, secret: secret, drive: drive, ctx: ctx, stop: stop, conn: map[net.Conn]struct{}{}}
}

// call connects, shows the secret, sends the request, and hands the
// connection to fn, which reads the answer. It ends the call when ctx is
// done, as Close is, by closing the connection.
func (r *remote) call(ctx context.Context, typ byte, req []byte, fn func(c net.Conn) error) error {
	r.mu.Lock()
	if r.done {
		r.mu.Unlock()
		return ErrClosed
	}
	r.wg.Add(1)
	r.mu.Unlock()
	defer r.wg.Done()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(r.ctx, cancel)()
	c, err := r.dial(ctx)
	if err != nil {
		return r.ended(ctx, fmt.Errorf("%w: connecting to the helper: %w", ErrUnavailable, err))
	}
	r.mu.Lock()
	r.conn[c] = struct{}{}
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.conn, c)
		r.mu.Unlock()
		c.Close()
	}()
	// A call that is cancelled has its connection closed, which ends the
	// reads and writes it is in.
	defer context.AfterFunc(ctx, func() { c.Close() })()

	err = clientHandshake(c, r.secret, handshakeTimeout)
	if err == nil {
		c.SetWriteDeadline(time.Now().Add(writeTimeout))
		err = writeFrame(c, typ, append([]byte{r.drive}, req...))
		c.SetWriteDeadline(time.Time{})
	}
	if err == nil {
		err = fn(c)
	}
	return r.ended(ctx, err)
}

// ended says what a call that failed was ended by: a context that is done
// is the reason, and not the closed connection it caused.
func (r *remote) ended(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if r.ctx.Err() != nil {
		return ErrClosed
	}
	if cerr := ctx.Err(); cerr != nil {
		return cerr
	}
	return err
}

// answer reads a frame, and turns an error frame into an error.
func answer(c net.Conn) (typ byte, payload []byte, err error) {
	typ, payload, err = readFrame(c)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: reading from the helper: %w", ErrUnavailable, err)
	}
	if typ == msgError {
		return 0, nil, decodeError(payload)
	}
	return typ, payload, nil
}

func (r *remote) Journal(ctx context.Context) (Journal, error) {
	var j Journal
	err := r.call(ctx, msgJournal, nil, func(c net.Conn) error {
		typ, payload, err := answer(c)
		if err != nil {
			return err
		}
		if typ != msgJournal2 {
			return errFrame
		}
		j, err = decodeJournalFrame(payload)
		return err
	})
	return j, err
}

func (r *remote) Enumerate(ctx context.Context, fn func(Entry) error) error {
	return r.call(ctx, msgEnumerate, nil, func(c net.Conn) error {
		for {
			typ, payload, err := answer(c)
			if err != nil {
				return err
			}
			switch typ {
			case msgDone:
				return nil
			case msgEntries:
				if err := decodeEntries(payload, fn); err != nil {
					return err
				}
			default:
				return errFrame
			}
		}
	})
}

func (r *remote) Read(ctx context.Context, from int64, id uint64, wait bool) (Batch, error) {
	var b Batch
	err := r.call(ctx, msgRead, encodeReadRequest(0, from, id, wait)[1:], func(c net.Conn) error {
		typ, payload, err := answer(c)
		if err != nil {
			return err
		}
		if typ != msgBatch {
			return errFrame
		}
		b, err = decodeBatch(payload)
		return err
	})
	if err != nil {
		return Batch{}, err
	}
	return b, nil
}

// Restricted says the helper reads with rights the user has not.
func (r *remote) Restricted() bool { return true }

func (r *remote) Close() error {
	r.mu.Lock()
	if r.done {
		r.mu.Unlock()
		return nil
	}
	r.done = true
	r.mu.Unlock()
	r.stop()
	r.wg.Wait()
	return nil
}
