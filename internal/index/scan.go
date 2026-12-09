package index

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// scanner lists folders into trees of nodes.
type scanner struct {
	filter  *filter
	goos    string
	workers int
	// seen counts the entries found, for the progress the panel shows,
	// and progress, when set, is called each progressEvery of them.
	seen     *atomic.Int64
	progress func()
}

func newScanner(f *filter, goos string, workers int, seen *atomic.Int64) *scanner {
	return &scanner{filter: f, goos: goos, workers: max(1, workers), seen: seen}
}

// job is a folder to list into its node.
type job struct {
	path string
	n    *node
	top  bool
}

// scan lists the folder at path, named name, and everything under it, on
// the scanner's workers, and returns its tree, sorted by name. It stops
// with ctx's error once ctx is done.
//
// The workers take folders from one stack, depth first, so a scan holds
// the folders found but not yet listed, never a goroutine for each.
func (sc *scanner) scan(ctx context.Context, path, name string) (*node, error) {
	root := &node{name: name, dir: true}
	var (
		mu      sync.Mutex
		wake    = sync.NewCond(&mu)
		stack   = []job{{path: path, n: root, top: true}}
		pending = 1 // folders on the stack or being listed
	)
	stop := context.AfterFunc(ctx, func() {
		mu.Lock()
		wake.Broadcast()
		mu.Unlock()
	})
	defer stop()

	var wg sync.WaitGroup
	for range sc.workers {
		wg.Go(func() {
			mu.Lock()
			defer mu.Unlock()
			for {
				for len(stack) == 0 && pending > 0 && ctx.Err() == nil {
					wake.Wait()
				}
				if pending == 0 || ctx.Err() != nil {
					wake.Broadcast() // the others are done too
					return
				}
				j := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				mu.Unlock()
				subdirs := sc.fill(j)
				mu.Lock()
				stack = append(stack, subdirs...)
				pending += len(subdirs) - 1
				if len(subdirs) > 0 || pending == 0 {
					wake.Broadcast()
				}
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sortTree(root)
	return root, nil
}

// fill lists the folder of j into its node and returns the jobs of the
// folders in it. A folder that is gone or that the app may not read lists
// as empty: what can't be read is not indexed, and the scan goes on.
func (sc *scanner) fill(j job) []job {
	d, err := list(j.path)
	j.n.mtime = d.mtime
	if err != nil && len(d.entries) == 0 {
		return nil
	}
	var subdirs []job
	for _, de := range d.entries {
		child := sc.child(j.path, de, j.top)
		if child == nil {
			continue
		}
		j.n.children = append(j.n.children, child)
		if child.dir {
			path := filepath.Join(j.path, child.name)
			if !sc.filter.isClosed(path) {
				subdirs = append(subdirs, job{path: path, n: child})
			}
		}
	}
	n := int64(len(j.n.children))
	if total := sc.seen.Add(n); sc.progress != nil && total/progressEvery != (total-n)/progressEvery {
		sc.progress()
	}
	return subdirs
}

// dirInfo is a folder as a listing finds it.
type dirInfo struct {
	mtime   int64
	entries []os.DirEntry
}

// list reads a folder's entries and modification time.
func list(path string) (dirInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return dirInfo{}, err
	}
	defer f.Close()
	var d dirInfo
	if info, err := f.Stat(); err == nil {
		d.mtime = info.ModTime().UnixNano()
	}
	d.entries, err = f.ReadDir(-1)
	return d, err
}

// child returns the node of an entry of the folder at dir, nil when it is
// left out. A folder's node has no children yet. top says dir is a root.
func (sc *scanner) child(dir string, de os.DirEntry, top bool) *node {
	name := de.Name()
	if !sc.filter.hidden && strings.HasPrefix(name, ".") {
		return nil
	}
	t := de.Type()
	if t&(fs.ModeSymlink|fs.ModeNamedPipe|fs.ModeSocket|fs.ModeDevice|fs.ModeCharDevice) != 0 {
		// Links are not followed, nor indexed: what they point to is
		// indexed where it is, if under a root.
		return nil
	}
	path := filepath.Join(dir, name)
	if !sc.filter.hidden && isHidden(path, de) {
		return nil
	}
	if !de.IsDir() {
		if t&fs.ModeIrregular != 0 && !isFileLike(de) {
			return nil
		}
		return &node{name: name}
	}
	if sc.filter.skipDir(path, name, top) {
		return nil
	}
	if isPackage(sc.goos, name) {
		return &node{name: name} // a bundle shows as a file
	}
	return &node{name: name, dir: true}
}

// sortTree orders every folder's children by name, so packed segments and
// their snapshots always come out the same.
func sortTree(n *node) {
	slices.SortFunc(n.children, func(a, b *node) int { return strings.Compare(a.name, b.name) })
	for _, c := range n.children {
		if c.dir {
			sortTree(c)
		}
	}
}
