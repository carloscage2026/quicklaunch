package ntfs

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// maxConns is how many calls a helper has at once: the drives there are, as
// each volume has at most a read waiting for the journal and a listing.
const maxConns = 32

// Server answers the calls of a Source for drives, as the helper does, over
// the connections of a listener.
type Server struct {
	// Secret is what a client must show it has before the helper does what
	// it asks.
	Secret []byte
	// Open returns the Source of the volume of a drive, `C` for `C:\`, made
	// when it is first asked for. A Server never opens anything else.
	Open func(drive byte) (Source, error)
	// Verify, when set, is called with each connection before anything is read
	// from it: it says whether the process at its other end is the one the
	// helper serves, which a secret on a command line cannot, as any process
	// that can read the line has it. A connection it refuses is closed.
	Verify func(c net.Conn) error
	// Authenticated, when set, is called as a client has shown it has the
	// secret: the helper that waits for the app to speak knows it did.
	Authenticated func()
	// Idle, when set, is called when the last call under way has ended: the
	// helper that is of no use to anyone ends after a while.
	Idle func()

	active atomic.Int64
}

// Serve answers the calls of the clients that connect to l, until ctx is done
// or l fails, and returns when the calls under way have ended. It closes l.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	sem := make(chan struct{}, maxConns)
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		select {
		case sem <- struct{}{}:
		default:
			c.Close() // more calls than there are drives to ask about
			continue
		}
		wg.Go(func() {
			defer func() { <-sem }()
			s.serveConn(ctx, c)
		})
	}
}

// serveConn answers the one call of a connection.
func (s *Server) serveConn(ctx context.Context, c net.Conn) {
	defer c.Close()
	if s.Verify != nil {
		if err := s.Verify(c); err != nil {
			slog.Debug("a client of the helper was refused", "err", err)
			return
		}
	}
	if err := serverHandshake(c, s.Secret, handshakeTimeout); err != nil {
		slog.Debug("a client of the helper was refused", "err", err)
		return
	}
	s.active.Add(1)
	defer func() {
		if s.active.Add(-1) == 0 && s.Idle != nil {
			s.Idle()
		}
	}()
	if s.Authenticated != nil {
		s.Authenticated()
	}
	c.SetReadDeadline(time.Now().Add(requestTimeout))
	typ, payload, err := readFrame(c)
	c.SetReadDeadline(time.Time{})
	if err != nil {
		return
	}

	// The call ends as the client goes: it sends nothing after its request, so
	// what its end of the connection does is that it is closed.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		var b [1]byte
		c.Read(b[:])
		cancel()
	}()

	send := func(typ byte, payload []byte) error {
		c.SetWriteDeadline(time.Now().Add(writeTimeout))
		return writeFrame(c, typ, payload)
	}
	fail := func(err error) { send(msgError, appendError(err)) }

	// What the request says is read, and checked to be all there is, before
	// anything is opened.
	req, err := decodeRequest(typ, payload)
	if err != nil {
		fail(err)
		return
	}
	src, err := s.Open(req.drive)
	if err != nil {
		fail(err)
		return
	}

	switch typ {
	case msgJournal:
		j, err := src.Journal(ctx)
		if err != nil {
			fail(err)
			return
		}
		send(msgJournal2, encodeJournal(j))
	case msgEnumerate:
		var page pageBuilder
		flush := func() error {
			if page.n == 0 {
				return nil
			}
			return send(msgEntries, page.payload())
		}
		err := src.Enumerate(ctx, func(e Entry) error {
			page.add(e)
			if page.full() {
				return flush()
			}
			return nil
		})
		if err == nil {
			err = flush()
		}
		if err != nil {
			fail(err)
			return
		}
		send(msgDone, nil)
	case msgRead:
		b, err := src.Read(ctx, req.from, req.id, req.wait)
		if err != nil {
			fail(err)
			return
		}
		send(msgBatch, encodeBatch(b))
	}
}
