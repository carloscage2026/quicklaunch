package index

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/carloscage2026/quicklaunch/internal/ntfs"
)

const (
	// tailQuiet is how long the changes read from a volume's journal wait
	// for more, so a burst, as a build or an unpacked archive writes, is
	// applied together; tailMax is the longest the first of them waits, as
	// the burst may not end; and tailMaxApply is how many are applied at
	// once: more are applied in turn, each shown as it is, and searches go
	// on between.
	tailQuiet    = 250 * time.Millisecond
	tailMax      = time.Second
	tailMaxApply = 10_000
	// rescanEvery is the least time between two listings of a volume
	// that the journal asked for, as it kept failing, or was deleted.
	rescanEvery = time.Minute
)

// Clock is the time the index batches the journal's changes by, and waits
// for a root to be listed again by. A test gives it a clock that moves when
// it says.
type Clock interface {
	Now() time.Time
	// After returns a channel that gets the time once d has passed.
	After(d time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// clock returns the index's clock.
func (x *Index) clock() Clock {
	if x.cfg.Clock != nil {
		return x.cfg.Clock
	}
	return realClock{}
}

// batcher decides when the changes read from the journal are applied: once
// no more have come for tailQuiet, or tailMax after the first, or when
// there are enough for a batch.
type batcher struct {
	first, last time.Time // when the first and the last of the changes held came
	n           int       // how many are held
}

func (b *batcher) add(now time.Time, n int) {
	if n == 0 {
		return
	}
	if b.n == 0 {
		b.first = now
	}
	b.last = now
	b.n += n
}

// due says whether what is held is to be applied at now, and if not, how
// long it waits, at most.
func (b *batcher) due(now time.Time) (bool, time.Duration) {
	if b.n == 0 {
		return false, 0
	}
	if b.n >= tailMaxApply {
		return true, 0
	}
	wait := min(b.last.Add(tailQuiet).Sub(now), b.first.Add(tailMax).Sub(now))
	return wait <= 0, wait
}

// tailer follows the journal of the volume of a root listed from its file
// table, and keeps the root's overlay as the journal says. It reads on one
// goroutine, which waits for the journal and does nothing else, and applies
// on another, which times the batches by the clock.
type tailer struct {
	x      *Index
	r      *root
	src    ntfs.Source
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	// busy is set from the start to the end of the first catch up, and while
	// changes read are not in the snapshot yet; received is the journal's
	// position as far as it has been read. x.mu guards them.
	busy     bool
	received int64
	// id is the journal the root's segment was listed with.
	id uint64
}

// newTailer returns the tailer of root r, whose volume is read through src,
// and sets it as the root's. x.mu is held. run is to be started once it is
// released.
func (x *Index) newTailer(r *root, src ntfs.Source, seg *segment) *tailer {
	ctx, cancel := context.WithCancel(context.Background())
	t := &tailer{x: x, r: r, src: src, ctx: ctx, cancel: cancel, done: make(chan struct{}), busy: true, id: seg.ntfs.journalID}
	r.tail = t
	r.cursor, t.received = seg.ntfs.cursor, seg.ntfs.cursor
	return t
}

// detachTailLocked takes the tailer from root r, which the caller stops
// once it has let go of x.mu. It is nil for a root with none.
func (x *Index) detachTailLocked(r *root) *tailer {
	t := r.tail
	r.tail = nil
	return t
}

// stop ends the tail, waits for its goroutines, and closes the volume.
// x.mu must not be held: they take it.
func (t *tailer) stop() {
	if t == nil {
		return
	}
	t.cancel()
	<-t.done
	t.src.Close() // nothing to do with a failure to close it
}

// run catches up with the journal from the position the root's segment is
// as of, and follows it.
func (t *tailer) run(seg *segment) {
	defer close(t.done)
	cursor := seg.ntfs.cursor
	var changes []ntfs.Change
	for {
		b, err := t.src.Read(t.ctx, cursor, t.id, false)
		if err != nil {
			t.fail(err)
			return
		}
		changes, cursor = append(changes, b.Changes...), b.Next
		t.noteRead(cursor, true) // busy: until the first catch up is done
		if len(changes) >= tailMaxApply || len(b.Changes) == 0 {
			if !t.flush(changes, cursor) {
				return
			}
			changes = changes[:0]
		}
		if len(b.Changes) == 0 {
			break
		}
	}
	t.x.mu.Lock()
	t.busy = false
	t.x.tailGen++
	t.x.wake.Broadcast()
	t.x.mu.Unlock()
	t.follow(cursor)
}

type read struct {
	b   ntfs.Batch
	err error
}

// follow applies the changes of the journal as they come, from the
// position cursor, until the tail is stopped or the journal fails.
func (t *tailer) follow(cursor int64) {
	// The reads wait for the journal and nothing else, on a goroutine of
	// their own: the applying below times its batches, which a read that
	// has not returned would hold up.
	ctx, stop := context.WithCancel(t.ctx)
	reads := make(chan read)
	var reader sync.WaitGroup
	reader.Add(1)
	go func(from int64) {
		defer reader.Done()
		for {
			b, err := t.src.Read(ctx, from, t.id, true)
			select {
			case reads <- read{b, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
			from = b.Next
		}
	}(cursor)
	defer func() {
		stop() // ends the read that waits
		reader.Wait()
	}()

	clock := t.x.clock()
	var (
		held  batcher
		pend  []ntfs.Change
		next  = cursor // where pend ends
		timer <-chan time.Time
	)
	flush := func() bool {
		ok := t.flush(pend, next)
		pend = pend[:0]
		held = batcher{}
		timer = nil
		t.setBusy(false)
		return ok
	}
	for {
		select {
		case <-ctx.Done():
			return
		case rd := <-reads:
			if rd.err != nil {
				t.fail(rd.err)
				return
			}
			now := clock.Now()
			pend, next = append(pend, rd.b.Changes...), rd.b.Next
			t.noteRead(next, len(pend) > 0)
			held.add(now, len(rd.b.Changes))
			if len(pend) == 0 { // the journal moved on without a change that matters
				if !t.flush(nil, next) {
					return
				}
				continue
			}
			if due, wait := held.due(now); due {
				if !flush() {
					return
				}
			} else if timer == nil {
				timer = clock.After(wait)
			}
		case <-timer:
			timer = nil
			due, wait := held.due(clock.Now())
			if due {
				if !flush() {
					return
				}
			} else if held.n > 0 {
				timer = clock.After(wait)
			}
		}
	}
}

// noteRead records that the journal was read up to next, and whether what
// has been read and is not applied yet is more than nothing, in one step: a
// wait for the index to be idle must not see one without the other.
func (t *tailer) noteRead(next int64, pending bool) {
	t.x.mu.Lock()
	t.received = next
	t.busy = t.busy || pending
	t.x.wake.Broadcast()
	t.x.mu.Unlock()
}

func (t *tailer) setBusy(busy bool) {
	t.x.mu.Lock()
	t.busy = busy
	if !busy {
		t.x.tailGen++
		t.x.wake.Broadcast()
	}
	t.x.mu.Unlock()
}

// flush applies changes, read up to the position next, to the root, and
// makes the result what searches see. It returns false when the tail was
// stopped, or the root went to another's.
func (t *tailer) flush(changes []ntfs.Change, next int64) bool {
	x, r := t.x, t.r
	for {
		x.mu.Lock()
		if x.closed || r.tail != t {
			x.mu.Unlock()
			return false
		}
		cur, f, vis := layer{r.seg, r.ov}, x.filter, r.vis
		if len(changes) == 0 {
			r.cursor = next
			x.mu.Unlock()
			return true
		}
		x.mu.Unlock()

		ov, rescan := applyChanges(cur, f, vis, changes)

		x.mu.Lock()
		if x.closed || r.tail != t {
			x.mu.Unlock()
			return false
		}
		if r.seg != cur.seg || r.ov != cur.ov {
			x.mu.Unlock() // changed meanwhile, as by a compaction: apply to what it made
			continue
		}
		r.cursor = next
		changed := ov != cur.ov
		if changed {
			r.ov = ov
			x.storeLocked()
			x.dirty = true
		}
		if rescan {
			x.requestScanLocked(r)
		}
		x.tailGen++
		x.wake.Broadcast()
		x.mu.Unlock()
		if changed {
			x.cfg.OnChange()
		}
		return true
	}
}

// fail ends the tail as the journal failed: a position it no longer holds,
// a journal made again, a volume gone. The root is listed again, which keeps
// what it has searchable meanwhile.
func (t *tailer) fail(err error) {
	if t.ctx.Err() != nil || errors.Is(err, ntfs.ErrClosed) {
		return // stopped on purpose
	}
	slog.Warn("following a volume's journal failed, listing it again", "lost", errors.Is(err, ntfs.ErrCursorLost), "err", err)
	x := t.x
	x.mu.Lock()
	if !x.closed && t.r.tail == t {
		x.requestScanLocked(t.r)
	}
	t.busy = false
	x.tailGen++
	x.wake.Broadcast()
	x.mu.Unlock()
}

// requestScanLocked has root r listed again, not sooner than rescanEvery
// after its last listing: a journal that fails as soon as it is read must
// not make a listing of the volume each time. x.mu is held.
func (x *Index) requestScanLocked(r *root) {
	r.needScan = true
	if at := r.lastScan.Add(rescanEvery); at.After(x.clock().Now()) {
		r.scanNotBefore = at
	}
	x.wake.Broadcast()
}

// unseen reports whether the journal holds changes the tail has not read:
// what a wait for the index to be idle must not return before.
func (t *tailer) unseen(ctx context.Context, from int64) bool {
	b, err := t.src.Read(ctx, from, t.id, false)
	return err == nil && len(b.Changes) > 0
}
