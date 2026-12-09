package index

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/carloscage2026/quicklaunch/internal/fsutil"
	"github.com/carloscage2026/quicklaunch/internal/match"
	"github.com/carloscage2026/quicklaunch/internal/ntfs"
)

// progressEvery is how many entries a scan finds between progress
// reports.
const progressEvery = 5000

// Watcher reports where files change under a folder, as mygo.WatchFiles
// does with HintsOnly. Watch calls hint with folders relative to dir,
// slash separated, in or under which something changed ("." for anywhere),
// until ctx is done, when it returns nil; it returns an error when the
// watch cannot start or ends on its own. It never looks into a folder that
// ignore, given its relative path, reports.
type Watcher interface {
	Watch(ctx context.Context, dir string, recursive bool, ignore func(rel string) bool, hint func(dirs []string)) error
}

// Config sets up an index.
type Config struct {
	// GOOS is the system whose paths the index keeps: "darwin",
	// "windows"…
	GOOS string
	// OnChange is called, on the index's goroutines, when what can be
	// searched or the status changed: the app searches again and shows
	// the status.
	OnChange func()
	// Watcher watches the roots for changes; without one, changes are
	// found only by Reconcile.
	Watcher Watcher
	// SnapshotPath is where the index keeps its snapshot, so the next
	// launch searches at once; "" keeps none.
	SnapshotPath string
	// Debounce is how long the index lets hints gather before it looks at
	// them. A root also waits between two refreshes a second for each
	// 100,000 of its entries: a refresh copies its segment.
	Debounce time.Duration
	// DeepEvery is how long a root waits between two looks at all its
	// folders after its watch lost changes, as a busy disk overflows
	// Windows' buffers.
	DeepEvery time.Duration
	// SaveEvery is how often the snapshot is written while the index
	// changes. It is written as scans finish and on Close too.
	SaveEvery time.Duration
	// Reconcile is how often a root whose watch failed is compared with
	// the disk, never when zero.
	Reconcile time.Duration
	// Volumes opens the NTFS volumes of drive roots, which are listed from
	// their file tables, in seconds, rather than by walking their folders,
	// and whose changes are read from their journals. nil keeps every root
	// on the walk, and so does a root that Volumes cannot open.
	Volumes ntfs.Provider
	// Clock times the batching of a journal's changes and the listing
	// again of a root whose journal failed. nil is the system's.
	Clock Clock
	// Probe tries to list a folder, for a root read with more rights than the
	// user has, whose folders the user may not list are left out: nil when it
	// may be listed, an error that is fs.ErrPermission when it may not. nil is
	// opening the folder.
	Probe func(path string) error
}

// Status is what the index is doing, for the panel to show.
type Status struct {
	// Scanning is set while roots are being listed, and Found counts the
	// entries the scan has found so far.
	Scanning bool
	Found    int64
	// Entries is how many files and folders can be searched now, and Gen
	// counts the changes to them: the panel searches again as it moves.
	Entries int
	Gen     uint64
	// NTFS says how the roots are read: from their volumes' file tables and
	// journals, or by walking their folders.
	NTFS NTFSState
}

// NTFSState says how the index reads the drives, and when it does not read
// them from their file tables, the reason there is to tell the user.
type NTFSState uint8

const (
	// NTFSOff is the state when no root is read from a volume's file table,
	// and nothing is to be said of it: the setting is off, or the drives are
	// not NTFS.
	NTFSOff NTFSState = iota
	// NTFSOn is the state when a root is, and its changes come from the
	// volume's journal.
	NTFSOn
	// NTFSDeclined is the state when the user said no to the prompt for
	// administrator rights, and the drives are walked.
	NTFSDeclined
	// NTFSStandardUser is the state when the account cannot give itself
	// administrator rights.
	NTFSStandardUser
	// NTFSNoJournal is the state when a drive has no change journal, and is
	// walked.
	NTFSNoJournal
	// NTFSLost is the state when the helper that reads the drives did not
	// start, or ended.
	NTFSLost
)

// root is the index's state of a root folder. x.mu guards it.
type root struct {
	path string
	seg  *segment // nil until scanned or loaded
	// hash identifies the options of the root (rootHash); needScan says
	// the root is to be scanned whole, and closed that it is not to be
	// read at all.
	hash             [32]byte
	needScan, closed bool
	// pending are the folders hinted at since the last refresh, and deep
	// asks a look at all the folders. urgent has the next refresh run at
	// once, for a change the app made itself.
	pending      map[string]bool
	deep, urgent bool
	// firstHint and lastHint are when the pending hints came, and
	// lastRefresh and lastDeep when the root was last refreshed: they time
	// the debouncing.
	firstHint, lastHint, lastRefresh, lastDeep time.Time
	// stopWatch stops the root's watch; watchFailed says it ended on its
	// own, and lastReconcile when the root was last compared since.
	stopWatch     context.CancelFunc
	watchFailed   bool
	lastReconcile time.Time
	// ov is what the journal changed since seg was listed, for a root read
	// from a volume, and tail the goroutines that follow the journal, nil
	// for a root that is not. cursor is the journal's position seg and ov
	// are as of.
	ov     *overlay
	tail   *tailer
	cursor int64
	// vis says which folders of a root read with more rights than the user
	// has the user may list: nil for the others.
	vis *visibility
	// resume says the root's segment is one a snapshot gave, of a volume,
	// which the volume's journal can bring up to date if it still holds the
	// position the segment is as of: the root is not listed again unless
	// it does not.
	resume bool
	// volumeErr is why the root was last not read from its volume, nil when it
	// was, or the volume was not tried.
	volumeErr error
	// lastScan is when the root was last listed, and scanNotBefore, when
	// set, the time before which it is not listed again, as a journal that
	// fails must not make a listing each time.
	lastScan, scanNotBefore time.Time
}

// Index is the searchable list of the files and folders under the roots.
// Its methods are safe for concurrent use: searches read the current
// snapshot without locks while a goroutine of the index builds the next.
type Index struct {
	cfg Config

	snap  atomic.Pointer[snapshot]
	gen   atomic.Uint64 // bumped with each snapshot stored
	found atomic.Int64

	configMu sync.Mutex // serializes Configure

	mu   sync.Mutex // guards what follows
	wake *sync.Cond // the loop waits on it, and Settle
	// opts are what the index covers, and filter decides what scans
	// take.
	opts       Options
	filter     *filter
	configured bool
	roots      []*root
	// ctx is canceled as the options change or the index closes: it stops
	// the scan or refresh under way, whose root is looked at again.
	ctx    context.Context
	cancel context.CancelFunc
	// busy is set while the loop works; dirty while the snapshot file is
	// older than the segments, and saveSoon asks for it to be written
	// once scans are done. scanning is set from a scan's start to the end
	// of the last root's, so found counts what all of them found.
	busy, dirty, saveSoon, scanning bool
	lastSave                        time.Time
	// ntfsWhy is why a root was last not read from its volume, when there is
	// something to tell the user. x.mu guards it.
	ntfsWhy NTFSState
	// tailGen counts the changes of what the tails are doing, for Settle.
	tailGen uint64
	// hook, when set by a test, is called at points of the work of a
	// compaction that tests need to make something happen at.
	hook     func(stage string)
	closed   bool
	loopDone chan struct{}
	timer    *time.Timer
}

// New returns an empty index, which Configure gives its roots.
func New(cfg Config) *Index {
	if cfg.OnChange == nil {
		cfg.OnChange = func() {}
	}
	x := &Index{cfg: cfg, loopDone: make(chan struct{})}
	x.wake = sync.NewCond(&x.mu)
	x.ctx, x.cancel = context.WithCancel(context.Background())
	x.snap.Store(&snapshot{})
	go x.loop()
	return x
}

// now returns the time by the index's clock.
func (x *Index) now() time.Time { return x.clock().Now() }

// fold reports whether paths compare without case on the index's system.
func (x *Index) fold() bool { return x.cfg.GOOS == "darwin" || x.cfg.GOOS == "windows" }

// Configure sets what the index covers. The first time, it loads the
// snapshot that a launch before kept, if it was made with the same
// options, and the index searches it at once while it compares it with the
// disk. Roots new since are scanned; those no longer covered go at once.
// Other options than the roots scan every root again, the entries indexed
// before staying searchable until the scans replace them.
func (x *Index) Configure(opts Options) {
	x.configMu.Lock()
	defer x.configMu.Unlock()
	opts.Roots = cleanRoots(opts.Roots, x.fold())

	var stops []*tailer // of roots that went, stopped once x.mu is let go
	defer func() {
		for _, t := range stops {
			t.stop()
		}
	}()
	x.mu.Lock()
	first := !x.configured
	x.mu.Unlock()
	var loaded map[string]*segment
	if first {
		loaded = x.load() // reading a big file: outside the lock
	}

	x.mu.Lock()
	defer x.mu.Unlock()
	if x.closed {
		return
	}
	x.configured = true
	hashes := map[string][32]byte{}
	changed := false
	for _, path := range opts.Roots {
		h := rootHash(opts, x.cfg.GOOS, path)
		hashes[path] = h
		if i := slices.IndexFunc(x.roots, func(r *root) bool { return samePath(r.path, path, x.fold()) }); i >= 0 && x.roots[i].hash != h {
			changed = true
		}
	}
	removed := slices.ContainsFunc(x.roots, func(r *root) bool {
		return !slices.ContainsFunc(opts.Roots, func(p string) bool { return samePath(p, r.path, x.fold()) })
	})
	allowed := !first && opts.NTFS != x.opts.NTFS
	if !first && !changed && !removed && !allowed && len(opts.Roots) == len(x.roots) && opts.workers() == x.opts.workers() {
		return // the same roots, taking the same
	}
	f := newFilter(opts, x.cfg.GOOS)
	x.opts, x.filter = opts, f
	if allowed {
		x.ntfsWhy = NTFSOff // what was said of the setting as it was is not said of it as it is
		if r, ok := x.cfg.Volumes.(ntfs.Resetter); ok && opts.NTFS {
			r.Reset() // a No before is not held against the user who turns it on again
		}
	}
	if changed || removed {
		// What is under way was looked at with the old options, or under a
		// root that went: it starts again.
		x.cancel()
		x.ctx, x.cancel = context.WithCancel(context.Background())
	}

	var next []*root
	for _, path := range opts.Roots {
		i := slices.IndexFunc(x.roots, func(r *root) bool { return samePath(r.path, path, x.fold()) })
		h := hashes[path]
		var r *root
		if i >= 0 {
			r = x.roots[i]
			x.roots = slices.Delete(x.roots, i, i+1)
			if r.hash != h {
				r.needScan = true // what it takes changed: its segment stays searchable until the scan
			}
		} else {
			r = &root{path: path, pending: map[string]bool{}, needScan: true}
			if seg := loaded[strings.ToLower(path)]; seg != nil && seg.root == path && seg.hash == h {
				r.seg, r.needScan, r.deep = seg, false, true // compared with the disk once
				if seg.ntfs != nil && x.cfg.Volumes != nil {
					// What was listed from a volume is not compared with the
					// disk, which has no folder times to compare with: the
					// volume's journal says what changed since, if it still can.
					r.resume, r.deep = true, false
				}
			}
		}
		r.hash = h
		if allowed && i >= 0 {
			stops = append(stops, x.ntfsAllowedChanged(r, opts.NTFS))
		}
		r.closed = f.excludedRoot(path) || f.isClosed(path)
		if r.closed {
			r.seg, r.ov, r.needScan = nil, nil, false
			r.stopWatching()
			stops = append(stops, x.detachTailLocked(r))
		} else if r.stopWatch == nil && r.tail == nil && !r.resume && x.cfg.Watcher != nil {
			x.watch(r)
		}
		next = append(next, r)
	}
	for _, gone := range x.roots {
		gone.stopWatching()
		stops = append(stops, x.detachTailLocked(gone))
	}
	x.roots = next
	x.storeLocked()
	x.dirty = x.dirty || removed
	x.wake.Broadcast()
	go x.cfg.OnChange()
}

func (r *root) stopWatching() {
	if r.stopWatch != nil {
		r.stopWatch()
		r.stopWatch = nil
	}
}

// ntfsAllowedChanged applies the user's turning the setting that allows the
// prompt for administrator rights on or off to a root that was there. On, the
// drives that are walked are listed again, so the helper is tried. Off, a root
// that is read through the helper is no longer: its overlay is folded into its
// segment, which the folders' times are then compared with, as for any root
// that is walked. A root read directly, by a process that has the rights
// itself, is left as it is. It returns the tail to stop, once x.mu is let go.
// x.mu is held.
func (x *Index) ntfsAllowedChanged(r *root, on bool) *tailer {
	if on {
		if r.tail == nil && !r.needScan && !r.closed && x.cfg.Volumes != nil && lackedRights(r.volumeErr) {
			r.needScan = true
		}
		return nil
	}
	if r.tail == nil || r.vis == nil {
		return nil
	}
	t := x.detachTailLocked(r)
	if r.ov != nil {
		r.seg, r.ov = compact(layer{r.seg, r.ov}), nil
	}
	r.vis, r.deep = nil, true
	if x.cfg.Watcher != nil && r.stopWatch == nil && !r.closed {
		x.watch(r)
	}
	return t
}

// lackedRights reports whether a volume was not read for want of the rights
// to, which the user's turning the setting on may give, and not because it is
// not a drive that can be.
func lackedRights(err error) bool {
	return errors.Is(err, ntfs.ErrNeedsElevation) || errors.Is(err, ntfs.ErrDeclined) ||
		errors.Is(err, ntfs.ErrHelperLost) || errors.Is(err, ntfs.ErrStandardUser)
}

// load reads the snapshot file, by root in lower case, nil when there is
// none or it is unusable.
func (x *Index) load() map[string]*segment {
	if x.cfg.SnapshotPath == "" {
		return nil
	}
	data, err := os.ReadFile(x.cfg.SnapshotPath)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("reading the index snapshot failed", "err", err)
		}
		return nil
	}
	segs, err := decode(data)
	if err != nil {
		if !errors.Is(err, errOtherVersion) {
			slog.Warn("the index snapshot is unusable, scanning again", "err", err)
		}
		return nil
	}
	out := map[string]*segment{}
	entries := 0
	for _, s := range segs {
		out[strings.ToLower(s.root)] = s
		entries += len(s.entries)
	}
	slog.Info("index snapshot loaded", "roots", len(segs), "entries", entries)
	return out
}

// watch starts the watch of r. x.mu is held.
func (x *Index) watch(r *root) {
	ctx, cancel := context.WithCancel(context.Background())
	r.stopWatch = cancel
	r.watchFailed = false
	path, f := r.path, x.filter
	ignore := func(rel string) bool {
		abs := filepath.Join(path, filepath.FromSlash(rel))
		return f.ignored(abs, filepath.Base(abs), !strings.Contains(rel, "/"))
	}
	go func() {
		err := x.cfg.Watcher.Watch(ctx, path, true, ignore, func(dirs []string) { x.hint(r, dirs) })
		if ctx.Err() != nil {
			return // stopped
		}
		slog.Warn("watching a root failed, comparing it with the disk now and then", "err", err)
		x.mu.Lock()
		r.watchFailed = true
		r.deep = true // what changed meanwhile
		x.wake.Broadcast()
		x.mu.Unlock()
	}()
}

// hint records folders of r in or under which something changed.
func (x *Index) hint(r *root, dirs []string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, d := range dirs {
		d = strings.Trim(filepath.ToSlash(d), "/")
		if d == "" || d == "." {
			r.deep = true // the watch lost changes: look at everything
			continue
		}
		r.pending[d] = true
	}
	now := x.now()
	if r.firstHint.IsZero() {
		r.firstHint = now
	}
	r.lastHint = now
	x.wake.Broadcast()
}

// Hint tells the index that what is in the folder at path changed, as the
// app moved a file of it to the trash: it looks at it again at once,
// whether a watch tells it or not.
func (x *Index) Hint(path string) {
	x.mu.Lock()
	var target *root
	var rel string
	for _, r := range x.roots {
		if !r.closed && r.tail == nil && within(path, r.path, x.fold()) {
			if p, err := filepath.Rel(r.path, path); err == nil && (target == nil || len(r.path) > len(target.path)) {
				target, rel = r, p
			}
		}
	}
	x.mu.Unlock()
	if target != nil {
		x.hint(target, []string{filepath.ToSlash(rel)})
		x.mu.Lock()
		target.urgent = true
		x.wake.Broadcast()
		x.mu.Unlock()
	}
}

// Rebuild scans every root again, as the user asks when the index seems
// wrong. What is indexed stays searchable until each root's scan replaces
// it.
func (x *Index) Rebuild() {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, r := range x.roots {
		if !r.closed {
			r.needScan = true
		}
	}
	x.wake.Broadcast()
}

// Reconcile has the index compare every root with the disk, finding what
// changed that no watch told.
func (x *Index) Reconcile() {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, r := range x.roots {
		switch {
		case r.tail != nil:
			r.needScan = true // listed from its volume again
		case r.seg != nil && !r.resume:
			r.deep = true
			r.lastDeep = time.Time{} // now, whatever DeepEvery says
		}
	}
	x.wake.Broadcast()
}

// storeLocked makes the roots' segments the snapshot searches read. x.mu
// is held.
func (x *Index) storeLocked() {
	next := &snapshot{}
	for _, r := range x.roots {
		if r.seg != nil {
			next.layers = append(next.layers, layer{r.seg, r.ov})
		}
	}
	x.snap.Store(next)
	x.gen.Add(1)
}

// work is a piece of work of the loop.
type work struct {
	kind int // jobScan, jobRefresh, jobSave, jobCompact or jobResume
	r    *root
	seg  *segment // the segment refreshed, or resumed
	hash [32]byte // the options of the root scanned
	dirs []string
	deep bool
	ctx  context.Context
	opts Options
}

const (
	jobScan = iota + 1
	jobRefresh
	jobSave
	jobCompact
	jobResume
)

// loop does the index's work, one job at a time, until Close.
func (x *Index) loop() {
	defer close(x.loopDone)
	x.mu.Lock()
	defer x.mu.Unlock()
	for {
		j, wait := x.nextJob(x.now())
		if j == nil {
			if x.closed {
				x.saveOnClose()
				return
			}
			x.busy = false
			x.wake.Broadcast() // Settle
			if wait > 0 {
				x.armTimer(wait)
			}
			x.wake.Wait()
			continue
		}
		x.busy = true
		x.mu.Unlock()
		x.run(j)
		x.mu.Lock()
	}
}

// armTimer wakes the loop after d. x.mu is held.
func (x *Index) armTimer(d time.Duration) {
	wake := func() {
		x.mu.Lock()
		x.wake.Broadcast()
		x.mu.Unlock()
	}
	if x.timer == nil {
		x.timer = time.AfterFunc(d, wake)
		return
	}
	x.timer.Reset(d)
}

// nextJob returns the next job, or how long until one is due (0 for none).
// x.mu is held.
func (x *Index) nextJob(now time.Time) (*work, time.Duration) {
	if x.closed {
		return nil, 0
	}
	var wait time.Duration
	due := func(at time.Time) bool {
		if d := at.Sub(now); d > 0 {
			if wait == 0 || d < wait {
				wait = d
			}
			return false
		}
		return true
	}
	// A root read from a volume is listed again now and then, as the journal
	// does not tell of everything: a link a folder is made into, the several
	// names of a file.
	if x.cfg.Reconcile > 0 {
		for _, r := range x.roots {
			if r.tail != nil && !r.needScan && !r.closed && due(r.lastScan.Add(x.cfg.Reconcile)) {
				r.needScan = true
			}
		}
	}
	// Scans first: what the user has not got yet.
	for _, r := range x.roots {
		if r.needScan && !r.closed && due(r.scanNotBefore) {
			if !x.scanning {
				x.scanning = true
				x.found.Store(0)
			}
			return &work{kind: jobScan, r: r, hash: r.hash, ctx: x.ctx, opts: x.opts}, 0
		}
	}
	x.scanning = false
	for _, r := range x.roots {
		if r.resume && !r.closed && !r.needScan {
			return &work{kind: jobResume, r: r, seg: r.seg, ctx: x.ctx, opts: x.opts}, 0
		}
	}
	for _, r := range x.roots {
		if r.tail != nil && !r.closed && !r.needScan && compactDue(layer{r.seg, r.ov}) {
			return &work{kind: jobCompact, r: r}, 0
		}
	}
	for _, r := range x.roots {
		if r.seg == nil || r.closed || r.tail != nil || r.resume {
			continue // a root read from a volume has its changes from the journal
		}
		if x.cfg.Reconcile > 0 && r.watchFailed && due(r.lastReconcile.Add(x.cfg.Reconcile)) {
			r.deep, r.lastReconcile = true, now
		}
		deep := r.deep && due(r.lastDeep.Add(x.cfg.DeepEvery))
		if len(r.pending) == 0 && !deep {
			continue
		}
		// Hints wait for the changes to stop, but not more than ten times
		// as long, so a folder a build writes to all along is still
		// looked at.
		quiet := r.lastHint.Add(x.cfg.Debounce)
		if limit := r.firstHint.Add(10 * x.cfg.Debounce); len(r.pending) > 0 && limit.Before(quiet) {
			quiet = limit
		}
		gap := max(x.cfg.Debounce, time.Duration(len(r.seg.entries)/100_000)*time.Second)
		if !r.urgent && (!due(quiet) || !due(r.lastRefresh.Add(gap))) {
			continue
		}
		r.urgent = false
		j := &work{kind: jobRefresh, r: r, seg: r.seg, ctx: x.ctx, opts: x.opts, deep: deep}
		for d := range r.pending {
			j.dirs = append(j.dirs, d)
		}
		slices.Sort(j.dirs)
		clear(r.pending)
		r.firstHint = time.Time{}
		if deep {
			r.deep, r.lastDeep = false, now
		}
		r.lastRefresh = now
		return j, 0
	}
	if x.dirty && x.cfg.SnapshotPath != "" && (x.saveSoon || due(x.lastSave.Add(x.cfg.SaveEvery))) {
		x.dirty, x.saveSoon, x.lastSave = false, false, now
		return &work{kind: jobSave}, 0
	}
	return nil, wait
}

// run does a job, without x.mu, and records what it found.
func (x *Index) run(j *work) {
	switch j.kind {
	case jobScan:
		x.runScan(j)
	case jobRefresh:
		x.runRefresh(j)
	case jobSave:
		x.persist(false)
	case jobCompact:
		x.compactRoot(j.r)
	case jobResume:
		x.runResume(j)
	}
}

func (x *Index) scanner(opts Options) *scanner {
	sc := newScanner(newFilter(opts, x.cfg.GOOS), x.cfg.GOOS, opts.workers(), &x.found)
	sc.progress = x.cfg.OnChange
	return sc
}

func (x *Index) runScan(j *work) {
	start := time.Now()
	x.cfg.OnChange()
	seg, src, vis, err := x.scanVolume(j)
	if err == nil && seg == nil {
		var tree *node
		if tree, err = x.scanner(j.opts).scan(j.ctx, j.r.path, filepath.Base(j.r.path)); err == nil {
			seg = pack(j.r.path, j.hash, tree)
		}
	}
	x.mu.Lock()
	if err != nil || x.closed || j.ctx != x.ctx || !slices.Contains(x.roots, j.r) || j.r.hash != j.hash {
		x.mu.Unlock()
		if src != nil {
			src.Close()
		}
		return // stopped: the root is scanned again with the new options, or gone
	}
	r := j.r
	old := x.detachTailLocked(r) // of the listing before, which this one replaces
	r.seg, r.ov, r.needScan, r.resume = seg, nil, false, false
	r.lastScan, r.scanNotBefore = x.now(), time.Time{}
	var t *tailer
	if src != nil {
		// What changes comes from the volume's journal: no watch, and no
		// comparing folders with the disk.
		r.stopWatching()
		clear(r.pending)
		r.deep, r.watchFailed = false, false
		r.vis, r.volumeErr = vis, nil
		t = x.newTailer(r, src, seg)
	} else if x.cfg.Watcher != nil && r.stopWatch == nil && !r.closed {
		x.watch(r)
	}
	x.storeLocked()
	x.dirty, x.saveSoon = true, true
	scanning := slices.ContainsFunc(x.roots, func(r *root) bool { return r.needScan && !r.closed })
	x.mu.Unlock()

	old.stop()
	if t != nil {
		go t.run(seg)
	}
	if !scanning {
		// The scan's trees are garbage once packed, and as big as the
		// index: give their memory back now rather than as the runtime
		// gets to it, so an idle launcher stays small.
		debug.FreeOSMemory()
	}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	slog.Info("index root scanned", "entries", len(seg.entries), "ntfs", seg.ntfs != nil, "took", time.Since(start).Round(time.Millisecond), "heapMB", mem.HeapInuse>>20)
	x.cfg.OnChange()
}

func (x *Index) runRefresh(j *work) {
	seg, err := refresh(j.ctx, j.seg, x.scanner(j.opts), x.fold(), j.dirs, j.deep)
	x.mu.Lock()
	if err != nil || j.ctx != x.ctx || j.r.seg != j.seg {
		// Stopped, or the root was scanned again meanwhile: look again,
		// unless the scan replaced what was looked at.
		if j.r.seg == j.seg && slices.Contains(x.roots, j.r) {
			for _, d := range j.dirs {
				j.r.pending[d] = true
			}
			j.r.deep = j.r.deep || j.deep
		}
		x.mu.Unlock()
		return
	}
	changed := seg != j.seg
	if changed {
		j.r.seg = seg
		x.storeLocked()
		x.dirty = true
	}
	x.mu.Unlock()
	if changed {
		slog.Debug("index refreshed", "folders", len(j.dirs), "deep", j.deep, "entries", len(seg.entries))
		x.cfg.OnChange()
	}
}

// save writes the snapshot file.
func (x *Index) save(segs []*segment) {
	if x.cfg.SnapshotPath == "" {
		return
	}
	if err := fsutil.WriteFile(x.cfg.SnapshotPath, encode(segs), 0o600); err != nil {
		slog.Warn("saving the index snapshot failed", "err", err)
	}
}

// saveOnClose writes the snapshot as the index closes, if it changed.
// x.mu is held.
func (x *Index) saveOnClose() {
	if !x.dirty || x.cfg.SnapshotPath == "" || !x.configured {
		return
	}
	x.dirty = false
	x.mu.Unlock()
	x.persist(true)
	x.mu.Lock()
}

// Close stops the index's work and watches, writes its snapshot if it
// changed since, and waits for all of it.
func (x *Index) Close() {
	var tails []*tailer
	x.mu.Lock()
	if !x.closed {
		x.closed = true
		x.cancel()
		for _, r := range x.roots {
			r.stopWatching()
			tails = append(tails, x.detachTailLocked(r))
		}
		if x.timer != nil {
			x.timer.Stop()
		}
		x.wake.Broadcast()
	}
	x.mu.Unlock()
	for _, t := range tails {
		t.stop()
	}
	<-x.loopDone
}

// Search returns the best limit files and folders matching q, best first.
// It stops with ctx's error once ctx is done.
func (x *Index) Search(ctx context.Context, q *match.Query, limit int) ([]Hit, error) {
	return x.snap.Load().search(ctx, q, limit)
}

// Status returns what the index is doing.
func (x *Index) Status() Status {
	x.mu.Lock()
	now := x.now()
	// A listing that waits, as the journal that asked for it failed a short
	// while ago, is not a scan under way.
	scanning := slices.ContainsFunc(x.roots, func(r *root) bool { return r.needScan && !r.closed && !now.Before(r.scanNotBefore) })
	state := x.ntfsWhy
	if slices.ContainsFunc(x.roots, func(r *root) bool { return r.tail != nil }) {
		state = NTFSOn
	}
	x.mu.Unlock()
	return Status{Scanning: scanning, Found: x.found.Load(), Entries: x.snap.Load().len(), Gen: x.gen.Load(), NTFS: state}
}

// Settle waits until the index has nothing left to do (no scan under way,
// no hint waiting, and the journal of each volume followed to its end, its
// changes applied) or ctx is done, for tests and for the app to tell the
// user that the index is ready. Changes read from a journal are applied
// after the quiet time of the clock: a test with a clock of its own moves it
// first.
func (x *Index) Settle(ctx context.Context) error {
	stop := context.AfterFunc(ctx, func() {
		x.mu.Lock()
		x.wake.Broadcast()
		x.mu.Unlock()
	})
	defer stop()
	x.mu.Lock()
	defer x.mu.Unlock()
	for {
		for !x.idleLocked() {
			if err := ctx.Err(); err != nil {
				return err
			}
			x.wake.Wait()
		}
		// The loop is idle, and the tails have applied what they read. The
		// journal may hold more they have not: ask each of them, which
		// takes the volume's calls, not x.mu.
		gen := x.tailGen
		type pos struct {
			t    *tailer
			from int64
		}
		var tails []pos
		for _, r := range x.roots {
			if r.tail != nil {
				tails = append(tails, pos{r.tail, r.tail.received})
			}
		}
		x.mu.Unlock()
		unseen := false
		for _, p := range tails {
			unseen = unseen || p.t.unseen(ctx, p.from)
		}
		x.mu.Lock()
		if !unseen {
			return nil
		}
		for x.tailGen == gen {
			if err := ctx.Err(); err != nil {
				return err
			}
			x.wake.Wait()
		}
	}
}

// idleLocked reports whether the loop has nothing to do. x.mu is held.
func (x *Index) idleLocked() bool {
	if x.closed {
		return true
	}
	if x.busy {
		return false
	}
	for _, r := range x.roots {
		if r.closed {
			continue
		}
		if r.resume || r.tail != nil && compactDue(layer{r.seg, r.ov}) {
			return false
		}
		if r.tail != nil && x.cfg.Reconcile > 0 && !x.now().Before(r.lastScan.Add(x.cfg.Reconcile)) {
			return false // listed again, as is due
		}
		if r.tail != nil {
			if r.tail.busy || r.needScan {
				return false
			}
			continue
		}
		if r.needScan || len(r.pending) > 0 || r.deep && r.seg != nil && x.now().Sub(r.lastDeep) >= x.cfg.DeepEvery {
			return false
		}
	}
	return !(x.dirty && x.cfg.SnapshotPath != "" && x.saveSoon)
}
