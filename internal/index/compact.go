package index

import (
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/carloscage2026/quicklaunch/internal/ntfs"
)

const (
	// compactMin and compactShare say when the overlay of a root is folded
	// into a new segment: when what it holds, the entries added and those of
	// the segment gone, is more than this many, or this share of the
	// segment, whichever is more. Searches read both, so a big overlay
	// slows them, and each batch copies it.
	compactMin   = 5000
	compactShare = 50 // one in this many of the segment's entries
)

// compactDue reports whether the overlay of l is big enough to fold in.
func compactDue(l layer) bool {
	if l.ov == nil {
		return false
	}
	return l.ov.weight() > max(compactMin, len(l.seg.entries)/compactShare)
}

// weight says how much the overlay holds that a compaction would fold into
// the segment, or drop: the entries added, which count those flagged gone
// too, and the entries of the segment that are dead.
func (o *overlay) weight() int {
	return len(o.add.entries) + o.nDead
}

// compact returns the segment that holds what layer l holds, with no overlay:
// the entries of the segment that are not dead, and those added, in the order
// a listing of the volume gives them, depth first, the names of a folder in
// order. It is done in one pass over both, copying names as they are, with
// nothing normalized again. Its position in the journal is the one of the
// segment it began from: the caller says it is as of another.
func compact(l layer) *segment {
	base, ov := l.seg, l.ov
	n := l.len()
	p := newPacker(base.root, base.hash, n)
	meta := &ntfsMeta{
		frn:       make([]uint64, 0, n),
		journalID: base.ntfs.journalID,
		serial:    base.ntfs.serial,
		cursor:    base.ntfs.cursor,
	}
	newOfBase := make([]int32, len(base.entries)) // the new index of each entry of the segment that is alive
	newOfAdd := make([]int32, len(ov.add.entries))

	// What was added, by the folder it is in, in the order of the names.
	kids := map[loc][]int32{}
	for j := range ov.add.entries {
		if e := &ov.add.entries[j]; e.flags&flagGone == 0 {
			kids[loc(e.parent)] = append(kids[loc(e.parent)], int32(j))
		}
	}
	for _, list := range kids {
		if len(list) > 1 {
			slices.SortFunc(list, func(a, b int32) int { return strings.Compare(ov.add.name(a), ov.add.name(b)) })
		}
	}
	isDead := func(i int32) bool { return ov.dead[i>>6]>>(uint(i)&63)&1 != 0 }

	type child struct {
		src *segment
		idx int32
	}
	emit := func(c child, parent int32) int32 {
		ni := p.copyEntry(c.src, c.idx, parent)
		meta.frn = append(meta.frn, c.src.ntfs.frn[c.idx])
		if c.src == base {
			newOfBase[c.idx] = ni
		} else {
			newOfAdd[c.idx] = ni
		}
		return ni
	}
	// children returns what is in a folder: its entries of the segment that
	// are alive and those added, with the names in order.
	children := func(folder child) []child {
		var added []int32
		var out []child
		if folder.src == base {
			added = kids[baseLoc(folder.idx)]
			for c := folder.idx + 1; c < base.entries[folder.idx].end; c = base.entries[c].end {
				if !isDead(c) {
					out = append(out, child{base, c})
				}
			}
		} else {
			added = kids[loc(folder.idx)]
		}
		if len(added) == 0 {
			return out
		}
		merged := make([]child, 0, len(out)+len(added))
		for len(out) > 0 || len(added) > 0 {
			switch {
			case len(added) == 0:
				merged, out = append(merged, out...), nil
			case len(out) == 0 || strings.Compare(ov.add.name(added[0]), base.name(out[0].idx)) < 0:
				merged, added = append(merged, child{ov.add, added[0]}), added[1:]
			default:
				merged, out = append(merged, out[0]), out[1:]
			}
		}
		return merged
	}

	type frame struct {
		ent  int32
		list []child
	}
	root := child{base, 0}
	stack := []frame{{emit(root, -1), children(root)}}
	for len(stack) > 0 {
		f := &stack[len(stack)-1]
		if len(f.list) == 0 { // the folder's entries are done: close its range
			p.seg.entries[f.ent].end = int32(len(p.seg.entries))
			stack = stack[:len(stack)-1]
			continue
		}
		c := f.list[0]
		f.list = f.list[1:]
		ent := emit(c, f.ent)
		if c.src.isDir(c.idx) {
			stack = append(stack, frame{ent, children(c)})
		}
	}

	// The entries in the order of their records: those of the segment in the
	// order it has them in, which is that, and those added in theirs, merged.
	added := make([]int32, 0, ov.live)
	for j := range ov.add.entries {
		if ov.add.entries[j].flags&flagGone == 0 {
			added = append(added, int32(j))
		}
	}
	slices.SortFunc(added, func(a, b int32) int { return recordOrder(ov.add.ntfs.frn[a], ov.add.ntfs.frn[b]) })
	meta.byRecord = make([]int32, 0, len(meta.frn))
	bi, ai := 0, 0
	for {
		for bi < len(base.ntfs.byRecord) && isDead(base.ntfs.byRecord[bi]) {
			bi++
		}
		switch {
		case bi == len(base.ntfs.byRecord) && ai == len(added):
			p.seg.ntfs = meta
			return p.seg
		case ai == len(added) || bi < len(base.ntfs.byRecord) &&
			recordOrder(base.ntfs.frn[base.ntfs.byRecord[bi]], ov.add.ntfs.frn[added[ai]]) < 0:
			meta.byRecord = append(meta.byRecord, newOfBase[base.ntfs.byRecord[bi]])
			bi++
		default:
			meta.byRecord = append(meta.byRecord, newOfAdd[added[ai]])
			ai++
		}
	}
}

// withCursor returns seg as of another position of the journal, sharing all
// else with it: how a segment that nothing changed in is saved with the
// position the tail has read to.
func withCursor(seg *segment, cursor int64) *segment {
	s := *seg
	m := *seg.ntfs
	m.cursor = cursor
	s.ntfs = &m
	return &s
}

// compactRoot folds the overlay of root r into a new segment and makes it
// the root's, with an overlay of what the journal said while that was done:
// the batches applied since are applied to the new segment, so none is lost
// or applied twice. It does nothing if the root was listed again meanwhile,
// whose segment is newer than anything made from the one before.
func (x *Index) compactRoot(r *root) {
	x.mu.Lock()
	if x.closed || r.seg == nil || r.ov == nil {
		x.mu.Unlock()
		return
	}
	cur, cursor, f, vis := layer{r.seg, r.ov}, r.cursor, x.filter, r.vis
	x.mu.Unlock()

	start := time.Now()
	seg := compact(cur)
	seg.ntfs.cursor = cursor // what the overlay held is in it: as of where the overlay is
	x.at("compacted")
	for {
		x.mu.Lock()
		if x.closed || r.seg != cur.seg {
			x.mu.Unlock()
			return
		}
		latest := r.ov
		if latest == cur.ov {
			r.seg, r.ov = seg, nil
			x.storeLocked()
			x.dirty = true
			x.tailGen++
			x.wake.Broadcast()
			x.mu.Unlock()
			slog.Debug("index root compacted", "entries", len(seg.entries), "took", time.Since(start).Round(time.Millisecond))
			return
		}
		since := latest.batches[len(cur.ov.batches):]
		x.mu.Unlock()

		ov, rescan := replay(layer{seg, nil}, f, vis, since)
		x.at("replayed")

		x.mu.Lock()
		if x.closed || r.seg != cur.seg {
			x.mu.Unlock()
			return
		}
		if r.ov != latest {
			x.mu.Unlock() // more came while that was done: again, with it
			continue
		}
		r.seg, r.ov = seg, ov
		if rescan {
			x.requestScanLocked(r)
		}
		x.storeLocked()
		x.dirty = true
		x.tailGen++
		x.wake.Broadcast()
		x.mu.Unlock()
		slog.Debug("index root compacted", "entries", len(seg.entries), "took", time.Since(start).Round(time.Millisecond))
		return
	}
}

// at calls the hook of a test, if it has one, at a stage of the work.
func (x *Index) at(stage string) {
	x.mu.Lock()
	hook := x.hook
	x.mu.Unlock()
	if hook != nil {
		hook(stage)
	}
}

// persist writes the snapshot file. The segments of the roots read from a
// volume are saved with their overlays folded in, as of the position the
// tail has read to, so that the next launch reads the journal from there and
// not from where the root was listed: the longer the way, the likelier the
// journal has gone past it. closing is set when the index closes, whose tails
// are stopped: nothing changes any more, and the folding is not stored.
func (x *Index) persist(closing bool) {
	if x.cfg.SnapshotPath == "" {
		return
	}
	if !closing {
		x.mu.Lock()
		var roots []*root
		for _, r := range x.roots {
			if r.ov != nil && r.tail != nil {
				roots = append(roots, r)
			}
		}
		x.mu.Unlock()
		for _, r := range roots {
			x.compactRoot(r)
		}
	}
	type saved struct {
		l      layer
		cursor int64
	}
	x.mu.Lock()
	var list []saved
	for _, r := range x.roots {
		if r.seg != nil {
			list = append(list, saved{layer{r.seg, r.ov}, r.cursor})
		}
	}
	x.mu.Unlock()
	segs := make([]*segment, 0, len(list))
	for _, s := range list {
		seg := s.l.seg
		switch {
		case seg.ntfs == nil:
		case s.l.ov == nil && s.cursor > seg.ntfs.cursor:
			seg = withCursor(seg, s.cursor)
		case s.l.ov != nil && closing:
			seg = compact(s.l)
			seg.ntfs.cursor = s.cursor
		}
		segs = append(segs, seg)
	}
	x.save(segs)
}

// errJournalMoved says the journal of a volume is not the one a snapshot was
// made with, or no longer holds its position.
var errJournalMoved = errors.New("index: the volume's journal does not hold the snapshot's position")

// runResume brings a root loaded from a snapshot of its volume up to date by
// reading the volume's journal from the position the snapshot is as of, if the
// volume and the journal are those it was made with and the journal still
// holds the position: otherwise the root is listed again, silently, with the
// snapshot found meanwhile. When the volume cannot be read at all, as by a
// process without the rights, the snapshot is compared with the disk by
// walking, as one of a walk is.
func (x *Index) runResume(j *work) {
	r, seg := j.r, j.seg
	src, err := x.openResumed(j)
	x.mu.Lock()
	if err == nil && (x.closed || j.ctx != x.ctx || r.seg != seg || !slices.Contains(x.roots, r)) {
		x.mu.Unlock()
		src.Close()
		return // changed meanwhile: what the root is now is not for this to say
	}
	if err != nil && (x.closed || r.seg != seg || j.ctx.Err() != nil) {
		x.mu.Unlock()
		return
	}
	r.resume = false
	var t *tailer
	switch {
	case err == nil:
		r.stopWatching()
		clear(r.pending)
		r.vis = x.visibilityOf(src)
		t = x.newTailer(r, src, seg)
	case errors.Is(err, errJournalMoved), errors.Is(err, ntfs.ErrCursorLost), errors.Is(err, ntfs.ErrNoJournal):
		slog.Info("the volume's journal does not hold the snapshot's position, listing it again")
		r.needScan = true
	default:
		if !errors.Is(err, ntfs.ErrUnavailable) {
			slog.Warn("reading a volume's journal failed, comparing the snapshot with the disk", "err", err)
		}
		r.volumeErr = err
		r.deep = true // as for a root that was walked
		if x.cfg.Watcher != nil && r.stopWatch == nil && !r.closed {
			x.watch(r)
		}
	}
	x.tailGen++
	x.wake.Broadcast()
	x.mu.Unlock()
	if t != nil {
		go t.run(seg)
	}
}

// openResumed opens the volume of the root of j and checks the journal is
// the snapshot's.
func (x *Index) openResumed(j *work) (ntfs.Source, error) {
	src, err := x.cfg.Volumes.Open(j.ctx, j.r.path, j.opts.NTFS)
	if err != nil {
		return nil, err
	}
	jr, err := src.Journal(j.ctx)
	if err != nil {
		src.Close()
		return nil, err
	}
	m := j.seg.ntfs
	if jr.ID != m.journalID || jr.Serial != m.serial || m.cursor < jr.First || m.cursor > jr.Next {
		src.Close()
		return nil, errJournalMoved
	}
	return src, nil
}
