package index

import (
	"cmp"
	"context"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/carloscage2026/quicklaunch/internal/match"
)

// entry is a file or a folder of the index. A million of them are kept, so
// an entry holds offsets into its segment's text rather than strings of its
// own.
type entry struct {
	// mtime is a folder's modification time in nanoseconds, which changes
	// as entries come and go in it: what tells a folder to list again.
	mtime int64
	// name and norm are the entry's name and its normalized form, as
	// offsets into segment.text.
	nameOff, normOff uint32
	nameLen, normLen uint16
	// parent is the index of the folder the entry is in, -1 for the root.
	parent int32
	// end is the index after the entry's last descendant: entries are in
	// pre-order, so a folder's subtree is entries[i:end]. A file's is i+1.
	end   int32
	flags uint8
}

const (
	flagDir  uint8 = 1 << iota
	flagCase       // the name's case marks words: match it with Case
	flagHan        // the name has Chinese characters, read in pinyin
	// flagGone marks an entry of an overlay that the journal removed after
	// it was added: it is still in the arrays, and searches pass it by.
	flagGone
)

// segment holds the entries of one root folder. It is never changed once
// made, so searches read it without locks while a new one is built.
type segment struct {
	// root is the root folder's absolute path: entries[0] is the root.
	root string
	// hash identifies the options it was scanned with (rootHash).
	hash    [32]byte
	text    []byte
	entries []entry
	// pinyin holds the reading of the entries with flagHan, by index.
	pinyin map[int32]*match.Pinyin
	// ntfs is what a segment listed from an NTFS volume's file table knows
	// besides: the reference number of each entry, and where in the
	// volume's journal it is as of. Nil for one made by walking folders.
	ntfs *ntfsMeta
	// under is set for the entries an overlay adds to a root's segment,
	// which are not a tree of their own: an entry's parent is another
	// entry of the overlay, or a negative number that names one of under's
	// (see loc).
	under *segment
}

// snapshot is the index at one moment: a layer per root.
type snapshot struct {
	layers []layer
}

// segments returns the segment of each root: what a snapshot file holds.
func (s *snapshot) segments() []*segment {
	out := make([]*segment, len(s.layers))
	for i, l := range s.layers {
		out[i] = l.seg
	}
	return out
}

func (s *snapshot) len() int {
	n := 0
	for _, l := range s.layers {
		n += l.len()
	}
	return n
}

// str returns text[off:off+n] as a string without copying it: the text is
// never written once the segment is made, and it outlives every string cut
// from it.
func (s *segment) str(off uint32, n uint16) string {
	if n == 0 {
		return ""
	}
	return unsafeString(s.text[off : off+uint32(n)])
}

func (s *segment) name(i int32) string {
	e := &s.entries[i]
	return s.str(e.nameOff, e.nameLen)
}

func (s *segment) isDir(i int32) bool { return s.entries[i].flags&flagDir != 0 }

func (s *segment) matchName(i int32) match.Name {
	e := &s.entries[i]
	norm := s.str(e.normOff, e.normLen)
	var cased string
	if e.flags&flagCase != 0 {
		cased = s.str(e.nameOff, e.nameLen)
	}
	var py *match.Pinyin
	if e.flags&flagHan != 0 {
		py = s.pinyin[i]
	}
	return match.MakeName(norm, cased, py)
}

// path returns the absolute path of entry i.
func (s *segment) path(i int32) string {
	var parts []string
	if s.under != nil {
		// An entry of an overlay: up its own parents, then the segment
		// under it from the entry its last parent names.
		j := i
		for {
			parts = append(parts, s.name(j))
			p := s.entries[j].parent
			if p >= 0 {
				j = p
				continue
			}
			i, s = loc(p).base(), s.under
			break
		}
	}
	for j := i; j > 0; j = s.entries[j].parent {
		parts = append(parts, s.name(j))
	}
	parts = append(parts, s.root)
	slices.Reverse(parts)
	return filepath.Join(parts...)
}

// depth returns how many folders down from the root entry i is.
func (s *segment) depth(i int32) int {
	d := 0
	if s.under != nil {
		for j := i; ; {
			p := s.entries[j].parent
			if p >= 0 {
				d++
				j = p
				continue
			}
			i, s = loc(p).base(), s.under
			break
		}
		// The folder of the segment under it that the last parent names, if
		// it is not the root, and the folders above it.
		for j := i; j > 0; j = s.entries[j].parent {
			d++
		}
		return d
	}
	for j := s.entries[i].parent; j > 0; j = s.entries[j].parent {
		d++
	}
	return d
}

// node is an entry being built: the scanner's tree before it is packed
// into a segment.
type node struct {
	name     string
	dir      bool
	mtime    int64
	children []*node
}

// count returns how many entries n and what is under it make.
func (n *node) count() int {
	total := 1
	for _, c := range n.children {
		total += c.count()
	}
	return total
}

// packer writes entries into a new segment.
type packer struct {
	seg *segment
}

func newPacker(root string, hash [32]byte, sizeHint int) *packer {
	return &packer{seg: &segment{
		root:    root,
		hash:    hash,
		entries: make([]entry, 0, sizeHint),
		text:    make([]byte, 0, sizeHint*24),
		pinyin:  map[int32]*match.Pinyin{},
	}}
}

// addNode packs n and what is under it, with the given parent.
func (p *packer) addNode(n *node, parent int32) {
	i := p.addNew(n.name, n.dir, n.mtime, parent)
	for _, c := range n.children {
		p.addNode(c, i)
	}
	p.seg.entries[i].end = int32(len(p.seg.entries))
}

// addNew adds an entry, normalizing its name and reading its pinyin, and
// returns its index. Its end is set to the next index: a folder's is set
// again once its children are added.
func (p *packer) addNew(name string, dir bool, mtime int64, parent int32) int32 {
	s := p.seg
	i := int32(len(s.entries))
	e := entry{parent: parent, end: i + 1, mtime: mtime}
	if dir {
		e.flags |= flagDir
	}
	name = truncateName(name)
	e.nameOff, e.nameLen = uint32(len(s.text)), uint16(len(name))
	s.text = append(s.text, name...)
	norm := truncateName(match.Normalize(name))
	if norm == name {
		e.normOff, e.normLen = e.nameOff, e.nameLen // shared, as for most lower case names
	} else {
		e.normOff, e.normLen = uint32(len(s.text)), uint16(len(norm))
		s.text = append(s.text, norm...)
	}
	if match.HasCaseWords(name) && len(norm) == len(name) {
		e.flags |= flagCase
	}
	if py := match.ToPinyin(norm); py != nil {
		e.flags |= flagHan
		s.pinyin[i] = py
	}
	s.entries = append(s.entries, e)
	return i
}

// pack makes the segment of a root's tree, scanned with the options of
// hash.
func pack(root string, hash [32]byte, tree *node) *segment {
	p := newPacker(root, hash, tree.count())
	p.addNode(tree, -1)
	return p.seg
}

// truncateName keeps a name within what an entry records, cutting it at a
// rune boundary: no file system allows names this long, but a corrupt one
// should not break the index.
func truncateName(name string) string {
	const maxLen = 1<<16 - 1
	if len(name) <= maxLen {
		return name
	}
	cut := maxLen
	for cut > 0 && !utf8.RuneStart(name[cut]) {
		cut--
	}
	return name[:cut]
}

// Hit is a file or a folder a query matched.
type Hit struct {
	// Path is its absolute path, and Name its name.
	Path, Name string
	Dir        bool
	Level      match.Level
	// Depth is how many folders down from its root it is.
	Depth int
}

// hit is a match before its path is joined.
type hit struct {
	seg   *segment
	i     int32
	level match.Level
	// short is the name's length in runes and depth how many folders down
	// it is, for ties.
	short, depth int
	dir          bool
	// order breaks the last ties: segments in turn, entries in turn.
	order int64
}

// better reports whether a ranks before b: by the rank of its level, then
// folders before files, then shallower paths, as what the user keeps is
// nearer the top than what tools install, then shorter names, then by
// place in the index, so the order is always the same.
func better(a, b *hit) bool {
	return cmp.Or(
		cmp.Compare(a.level.Rank(), b.level.Rank()),
		-cmpBool(a.dir, b.dir),
		cmp.Compare(a.depth, b.depth),
		cmp.Compare(a.short, b.short),
		cmp.Compare(a.level, b.level),
		cmp.Compare(a.order, b.order),
	) < 0
}

func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

const (
	// checkEvery is how many entries a search grades between looks at its
	// context.
	checkEvery = 4096
	// chunkSize is how many entries a worker of a search takes at a time.
	chunkSize = 1 << 16
)

type chunk struct {
	seg    *segment
	lo, hi int32
	base   int64 // the order of the segment's first entry
	// dead is the overlay's bitmap of the segment's entries that are gone,
	// nil for a segment with no overlay and for the entries of an overlay.
	dead []uint64
}

// search returns the best limit entries matching q, best first. It grades
// chunks of entries on GOMAXPROCS goroutines, each keeping its best limit,
// and stops with ctx's error once ctx is done.
func (s *snapshot) search(ctx context.Context, q *match.Query, limit int) ([]Hit, error) {
	if q.Empty() || limit <= 0 {
		return nil, nil
	}
	var chunks []chunk
	var base int64
	for _, l := range s.layers {
		var dead []uint64
		if l.ov != nil {
			dead = l.ov.dead
		}
		for lo := 1; lo < len(l.seg.entries); lo += chunkSize { // the root itself is no result
			chunks = append(chunks, chunk{l.seg, int32(lo), int32(min(lo+chunkSize, len(l.seg.entries))), base, dead})
		}
		base += int64(len(l.seg.entries))
		if l.ov != nil {
			add := l.ov.add
			for lo := 0; lo < len(add.entries); lo += chunkSize { // an overlay has no root entry
				chunks = append(chunks, chunk{add, int32(lo), int32(min(lo+chunkSize, len(add.entries))), base, nil})
			}
			base += int64(len(add.entries))
		}
	}
	if len(chunks) == 0 {
		return nil, nil
	}
	workers := min(runtime.GOMAXPROCS(0), len(chunks))
	tops := make([]*top, workers)
	errs := make([]error, workers)
	var next atomic.Int64
	var wg sync.WaitGroup
	for w := range workers {
		tops[w] = newTop(limit)
		wg.Go(func() {
			for {
				c := int(next.Add(1) - 1)
				if c >= len(chunks) {
					return
				}
				if err := searchChunk(ctx, q, chunks[c], tops[w]); err != nil {
					errs[w] = err
					return
				}
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	all := newTop(limit)
	for _, t := range tops {
		for i := range t.hits {
			all.offer(t.hits[i])
		}
	}
	hits := all.sorted()
	out := make([]Hit, len(hits))
	for i, h := range hits {
		out[i] = Hit{Path: h.seg.path(h.i), Name: h.seg.name(h.i), Dir: h.dir, Level: h.level, Depth: h.depth}
	}
	return out, nil
}

func searchChunk(ctx context.Context, q *match.Query, c chunk, t *top) error {
	seg := c.seg
	for i := c.lo; i < c.hi; i++ {
		if (i-c.lo)%checkEvery == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		if seg.entries[i].flags&flagGone != 0 || c.dead != nil && c.dead[i>>6]>>(uint(i)&63)&1 != 0 {
			continue // removed since the segment was made, as the journal said
		}
		n := seg.matchName(i)
		level := q.Grade(&n)
		if level == match.None {
			continue
		}
		h := hit{seg: seg, i: i, level: level, dir: seg.isDir(i), order: c.base + int64(i)}
		// The depth costs a walk up the folders and the length a count of
		// runes. Zero is the least each can be, so a hit that can't beat
		// the worst kept with zeros can't beat it with its own.
		if t.full() && !better(&h, t.worst()) {
			continue
		}
		h.depth = seg.depth(i)
		h.short = utf8.RuneCountInString(n.Norm)
		t.offer(h)
	}
	return nil
}

// top keeps the best hits offered, at most limit, in a heap whose root is
// the worst of them.
type top struct {
	limit int
	hits  []hit
}

func newTop(limit int) *top { return &top{limit: limit, hits: make([]hit, 0, limit)} }

func (t *top) full() bool  { return len(t.hits) >= t.limit }
func (t *top) worst() *hit { return &t.hits[0] }

// less orders the heap: the worst hit at its root.
func (t *top) less(i, j int) bool { return better(&t.hits[j], &t.hits[i]) }

func (t *top) offer(h hit) {
	if !t.full() {
		t.hits = append(t.hits, h)
		t.up(len(t.hits) - 1)
		return
	}
	if better(&h, &t.hits[0]) {
		t.hits[0] = h
		t.down(0)
	}
}

func (t *top) up(i int) {
	for i > 0 {
		p := (i - 1) / 2
		if !t.less(i, p) {
			return
		}
		t.hits[i], t.hits[p] = t.hits[p], t.hits[i]
		i = p
	}
}

func (t *top) down(i int) {
	for {
		l, r, m := 2*i+1, 2*i+2, i
		if l < len(t.hits) && t.less(l, m) {
			m = l
		}
		if r < len(t.hits) && t.less(r, m) {
			m = r
		}
		if m == i {
			return
		}
		t.hits[i], t.hits[m] = t.hits[m], t.hits[i]
		i = m
	}
}

// sorted returns the hits best first.
func (t *top) sorted() []hit {
	out := slices.Clone(t.hits)
	slices.SortFunc(out, func(a, b hit) int {
		switch {
		case better(&a, &b):
			return -1
		case better(&b, &a):
			return 1
		}
		return 0
	})
	return out
}
