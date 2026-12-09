package index

import (
	"context"
	"log/slog"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/carloscage2026/quicklaunch/internal/match"
)

// progressEvery is how many entries a scan finds between progress
// reports.
const progressEvery = 5000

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
}

// Index is the searchable list of the files and folders under the roots.
// Its methods are safe for concurrent use: searches read the current
// snapshot without locks while scans build the next one.
type Index struct {
	goos string
	// onChange is called, from the index's goroutines, when the snapshot
	// or the status changed: the app searches again and shows the status.
	onChange func()

	snap  atomic.Pointer[snapshot]
	gen   atomic.Uint64 // bumped with each snapshot stored
	found atomic.Int64

	mu sync.Mutex // guards what follows
	// opts are the options of the running scan; cancel stops it, and
	// done is closed once it ends.
	opts     Options
	cancel   context.CancelFunc
	done     chan struct{}
	scanning bool
}

// New returns an empty index of a system goos ("darwin", "windows"…),
// which calls onChange as it changes. Configure gives it its roots.
func New(goos string, onChange func()) *Index {
	if onChange == nil {
		onChange = func() {}
	}
	x := &Index{goos: goos, onChange: onChange}
	x.snap.Store(&snapshot{})
	return x
}

// fold reports whether paths compare without case on the index's system.
func (x *Index) fold() bool { return x.goos == "darwin" || x.goos == "windows" }

// Configure sets what the index covers and scans it again on a goroutine,
// stopping the scan under way. The entries indexed before stay searchable
// until the scan of their root replaces them; roots no longer covered go
// at once.
func (x *Index) Configure(opts Options) {
	opts.Roots = cleanRoots(opts.Roots, x.fold())
	x.mu.Lock()
	defer x.mu.Unlock()
	x.stopLocked()
	x.opts = opts

	// Drop the segments of roots that went.
	old := x.snap.Load()
	keep := &snapshot{}
	for _, seg := range old.segments {
		if slices.ContainsFunc(opts.Roots, func(r string) bool { return samePath(r, seg.root, x.fold()) }) {
			keep.segments = append(keep.segments, seg)
		}
	}
	x.store(keep)

	ctx, cancel := context.WithCancel(context.Background())
	x.cancel, x.done, x.scanning = cancel, make(chan struct{}), true
	x.found.Store(0)
	go x.scanAll(ctx, opts, x.done)
	go x.onChange()
}

// stopLocked stops the scan under way and waits for it to end. x.mu is
// held.
func (x *Index) stopLocked() {
	if x.cancel == nil {
		return
	}
	x.cancel()
	done := x.done
	x.mu.Unlock()
	<-done
	x.mu.Lock()
	x.cancel, x.done = nil, nil
}

// Close stops the scan under way and waits for it to end.
func (x *Index) Close() {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.stopLocked()
}

// scanAll scans each root in turn, replacing its segment as it is done, so
// the first roots are searchable before the last are scanned.
func (x *Index) scanAll(ctx context.Context, opts Options, done chan struct{}) {
	defer close(done)
	f := newFilter(opts, x.goos)
	sc := newScanner(f, x.goos, opts.workers(), &x.found)
	sc.progress = func() { x.onChange() }
	start := time.Now()
	for _, root := range opts.Roots {
		if f.excludedRoot(root) || f.isClosed(root) {
			continue
		}
		tree, err := sc.scan(ctx, root, filepath.Base(root))
		if err != nil {
			return // stopped: Configure or Close started anew
		}
		x.replace(pack(root, tree))
		x.onChange()
	}
	x.mu.Lock()
	if x.done == done {
		x.scanning = false
	}
	x.mu.Unlock()
	// The scan's trees are garbage once packed, and as big as the index:
	// give their memory back to the system now, rather than as the
	// runtime gets to it, so an idle launcher stays small.
	debug.FreeOSMemory()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	slog.Info("index scanned", "roots", len(opts.Roots), "entries", x.snap.Load().len(),
		"took", time.Since(start).Round(time.Millisecond), "heapMB", mem.HeapInuse>>20)
	x.onChange()
}

// replace puts seg in the snapshot in place of the segment of its root, in
// the order of the roots.
func (x *Index) replace(seg *segment) {
	x.mu.Lock()
	defer x.mu.Unlock()
	old := x.snap.Load()
	next := &snapshot{}
	for _, r := range x.opts.Roots {
		if samePath(r, seg.root, x.fold()) {
			next.segments = append(next.segments, seg)
			continue
		}
		if i := slices.IndexFunc(old.segments, func(s *segment) bool { return samePath(s.root, r, x.fold()) }); i >= 0 {
			next.segments = append(next.segments, old.segments[i])
		}
	}
	x.store(next)
}

// store makes s the snapshot searches read.
func (x *Index) store(s *snapshot) {
	x.snap.Store(s)
	x.gen.Add(1)
}

// Search returns the best limit files and folders matching q, best first.
// It stops with ctx's error once ctx is done.
func (x *Index) Search(ctx context.Context, q *match.Query, limit int) ([]Hit, error) {
	return x.snap.Load().search(ctx, q, limit)
}

// Status returns what the index is doing.
func (x *Index) Status() Status {
	x.mu.Lock()
	scanning := x.scanning
	x.mu.Unlock()
	return Status{Scanning: scanning, Found: x.found.Load(), Entries: x.snap.Load().len(), Gen: x.gen.Load()}
}

// Wait waits for the scan under way to end, or ctx to be done.
func (x *Index) Wait(ctx context.Context) error {
	x.mu.Lock()
	done := x.done
	x.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
