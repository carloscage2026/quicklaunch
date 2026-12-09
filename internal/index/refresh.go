package index

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// children calls fn with the index of each child of folder i, in order,
// until fn returns false.
func (s *segment) children(i int32, fn func(c int32) bool) {
	for c := i + 1; c < s.entries[i].end; c = s.entries[c].end {
		if !fn(c) {
			return
		}
	}
}

// lookup returns the index of the entry at rel, a slash-separated path
// relative to the root ("" or "." for the root), -1 when the index has
// none. fold compares names without case, as macOS and Windows do.
func (s *segment) lookup(rel string, fold bool) int32 {
	if len(s.entries) == 0 {
		return -1
	}
	i := int32(0)
	for part := range strings.SplitSeq(filepath.ToSlash(rel), "/") {
		if part == "" || part == "." {
			continue
		}
		found := int32(-1)
		s.children(i, func(c int32) bool {
			if name := s.name(c); name == part || fold && strings.EqualFold(name, part) {
				found = c
				return false
			}
			return true
		})
		if found < 0 {
			return -1
		}
		i = found
	}
	return i
}

// copyEntry adds entry i of old, already normalized, under parent, and
// returns its index: an entry unchanged since the segment before.
func (p *packer) copyEntry(old *segment, i, parent int32) int32 {
	s := p.seg
	oe := old.entries[i]
	ni := int32(len(s.entries))
	e := entry{parent: parent, end: ni + 1, mtime: oe.mtime, flags: oe.flags}
	e.nameOff, e.nameLen = uint32(len(s.text)), oe.nameLen
	s.text = append(s.text, old.text[oe.nameOff:oe.nameOff+uint32(oe.nameLen)]...)
	if oe.normOff == oe.nameOff && oe.normLen == oe.nameLen {
		e.normOff, e.normLen = e.nameOff, e.nameLen
	} else {
		e.normOff, e.normLen = uint32(len(s.text)), oe.normLen
		s.text = append(s.text, old.text[oe.normOff:oe.normOff+uint32(oe.normLen)]...)
	}
	if oe.flags&flagHan != 0 {
		s.pinyin[ni] = old.pinyin[i]
	}
	s.entries = append(s.entries, e)
	return ni
}

// listing is what a folder holds now, as listed again.
type listing struct {
	mtime    int64
	children []childRef
}

// childRef is a child of a listing: an entry of the segment before (old,
// whose own changes apply) or one new since (n, scanned whole).
type childRef struct {
	old int32
	n   *node
}

// refresher finds what changed under folders of a segment.
type refresher struct {
	seg     *segment
	sc      *scanner
	fold    bool
	changes map[int32]*listing
	visited map[int32]bool
}

// refresh returns seg with what changed in the folders at dirs, slash
// separated paths relative to its root, and under them, or under the whole
// root with deep. A hinted folder is listed again; the folders under it
// are listed again when their modification time changed, as entries came
// or went in them. It returns seg itself when nothing changed.
//
// A system's hint names the folder where something changed, or one above
// it, as a watch reports one hint for changes in a folder and under it:
// the folders between keep their modification times, so each folder under
// a hinted one is looked at.
func refresh(ctx context.Context, seg *segment, sc *scanner, fold bool, dirs []string, deep bool) (*segment, error) {
	r := &refresher{seg: seg, sc: sc, fold: fold, changes: map[int32]*listing{}, visited: map[int32]bool{}}
	if deep {
		dirs = []string{"."}
	}
	for _, d := range dirs {
		i := seg.lookup(d, fold)
		for i < 0 && d != "." && d != "" {
			// A folder new since the scan: list again the nearest one the
			// index has, which finds it.
			d = filepathDirSlash(d)
			i = seg.lookup(d, fold)
		}
		if i < 0 {
			i = 0
		}
		if err := r.visit(ctx, i, !deep); err != nil {
			return nil, err
		}
	}
	if len(r.changes) == 0 {
		return seg, nil
	}
	return r.rebuild(), nil
}

// filepathDirSlash returns the parent of a slash-separated relative path,
// "." for one at the top.
func filepathDirSlash(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return "."
}

// visit looks at folder i and every folder under it: it lists a folder
// again when force is set for it or its modification time changed.
func (r *refresher) visit(ctx context.Context, i int32, force bool) error {
	if _, listed := r.changes[i]; listed || r.visited[i] && !force {
		return nil
	}
	r.visited[i] = true
	if err := ctx.Err(); err != nil {
		return err
	}
	seg := r.seg
	path := seg.path(i)
	if r.sc.filter.isClosed(path) {
		return nil
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		// Gone, or replaced by a file or a link: its folder's listing
		// says what is there now.
		if i > 0 {
			return r.visit(ctx, seg.entries[i].parent, true)
		}
		return nil // the root itself: it stays as indexed until it comes back
	}
	if !force && info.ModTime().UnixNano() == seg.entries[i].mtime {
		return r.visitSubdirs(ctx, i)
	}
	return r.relist(ctx, i, path)
}

// visitSubdirs visits the folders in folder i.
func (r *refresher) visitSubdirs(ctx context.Context, i int32) error {
	var err error
	r.seg.children(i, func(c int32) bool {
		if r.seg.isDir(c) {
			err = r.visit(ctx, c, false)
		}
		return err == nil
	})
	return err
}

// relist lists folder i again, at path, and records what it holds now.
func (r *refresher) relist(ctx context.Context, i int32, path string) error {
	seg := r.seg
	d, err := list(path)
	if err != nil && len(d.entries) == 0 {
		return nil // unreadable for now: it keeps what was indexed
	}
	old := map[string]int32{}
	seg.children(i, func(c int32) bool {
		old[nameKey(seg.name(c), r.fold)] = c
		return true
	})
	l := &listing{mtime: d.mtime}
	var keptDirs []int32
	for _, de := range d.entries {
		child := r.sc.child(path, de, i == 0)
		if child == nil {
			continue
		}
		if c, ok := old[nameKey(child.name, r.fold)]; ok && seg.isDir(c) == child.dir && seg.name(c) == child.name {
			l.children = append(l.children, childRef{old: c})
			if child.dir {
				keptDirs = append(keptDirs, c)
			}
			continue
		}
		if child.dir {
			childPath := filepath.Join(path, child.name)
			if !r.sc.filter.isClosed(childPath) {
				n, err := r.sc.scan(ctx, childPath, child.name)
				if err != nil {
					return err
				}
				child = n
			}
		}
		l.children = append(l.children, childRef{old: -1, n: child})
	}
	slices.SortFunc(l.children, func(a, b childRef) int { return strings.Compare(r.refName(a), r.refName(b)) })
	if !r.same(i, l) {
		r.changes[i] = l
	}
	for _, c := range keptDirs {
		if err := r.visit(ctx, c, false); err != nil {
			return err
		}
	}
	return nil
}

// same reports whether listing l of folder i holds what the segment does,
// as a hint for a change that was undone or that a folder above had.
func (r *refresher) same(i int32, l *listing) bool {
	if l.mtime != r.seg.entries[i].mtime {
		return false
	}
	k := 0
	same := true
	r.seg.children(i, func(c int32) bool {
		same = k < len(l.children) && l.children[k].old == c
		k++
		return same
	})
	return same && k == len(l.children)
}

func (r *refresher) refName(c childRef) string {
	if c.old >= 0 {
		return r.seg.name(c.old)
	}
	return c.n.name
}

// nameKey is how names compare in a folder: without case where the file
// system does.
func nameKey(name string, fold bool) string {
	if fold {
		return strings.ToLower(name)
	}
	return name
}

// rebuild packs the segment with the changes: what did not change is
// copied as it is, without normalizing its names again.
func (r *refresher) rebuild() *segment {
	old := r.seg
	p := newPacker(old.root, old.hash, len(old.entries)+len(old.entries)/64)
	var copyDir func(i, parent int32)
	copyDir = func(i, parent int32) {
		ni := p.copyEntry(old, i, parent)
		if l, ok := r.changes[i]; ok {
			p.seg.entries[ni].mtime = l.mtime
			for _, c := range l.children {
				if c.old >= 0 {
					copyDir(c.old, ni)
				} else {
					p.addNode(c.n, ni)
				}
			}
		} else {
			old.children(i, func(c int32) bool {
				copyDir(c, ni)
				return true
			})
		}
		p.seg.entries[ni].end = int32(len(p.seg.entries))
	}
	copyDir(0, -1)
	return p.seg
}
