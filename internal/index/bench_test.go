package index

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/carloscage2026/quicklaunch/internal/match"
)

// syntheticTree makes a tree of about n entries, with names of the kinds a
// disk holds: documents, code, photos and Chinese names.
func syntheticTree(n int) *node {
	root := &node{name: "root", dir: true}
	made := 1
	for d := 0; made < n; d++ {
		dir := &node{name: fmt.Sprintf("Folder %d", d), dir: true}
		root.children = append(root.children, dir)
		made++
		for s := 0; s < 10 && made < n; s++ {
			sub := &node{name: fmt.Sprintf("sub_%d_%d", d, s), dir: true}
			dir.children = append(dir.children, sub)
			made++
			for f := 0; f < 40 && made < n; f++ {
				var name string
				switch f % 5 {
				case 0:
					name = fmt.Sprintf("Project Report %d-%d.docx", d, f)
				case 1:
					name = fmt.Sprintf("TableViewController%d.swift", f)
				case 2:
					name = fmt.Sprintf("项目计划书-%d.xlsx", f)
				case 3:
					name = fmt.Sprintf("IMG_%04d.JPG", (d*400+s*40+f)%10000)
				default:
					name = fmt.Sprintf("notes-%d.md", f)
				}
				sub.children = append(sub.children, &node{name: name})
				made++
			}
		}
	}
	return root
}

func BenchmarkSearch1M(b *testing.B) {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	seg := pack("/root", [32]byte{}, syntheticTree(1_000_000))
	snap := &snapshot{layers: []layer{{seg: seg}}}
	runtime.GC()
	runtime.ReadMemStats(&after)
	b.ReportMetric(float64(after.HeapAlloc-before.HeapAlloc)/float64(len(seg.entries)), "B/entry")
	b.Logf("%d entries, %.0f MB of heap", len(seg.entries), float64(after.HeapAlloc-before.HeapAlloc)/(1<<20))

	for _, query := range []string{"report", "tvc", "xmjh", "img 12", "notes-3", "zzzz"} {
		b.Run(query, func(b *testing.B) {
			q := match.NewQuery(query)
			b.ReportAllocs()
			for b.Loop() {
				if _, err := snap.search(context.Background(), &q, 50); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	runtime.KeepAlive(snap)
}

func BenchmarkPack1M(b *testing.B) {
	tree := syntheticTree(1_000_000)
	b.ReportAllocs()
	for b.Loop() {
		pack("/root", [32]byte{}, tree)
	}
}

// BenchmarkScan scans a tree of 20,000 files in 2,000 folders on disk.
func BenchmarkScan(b *testing.B) {
	root := b.TempDir()
	for d := range 200 {
		for s := range 10 {
			dir := filepath.Join(root, fmt.Sprintf("d%d", d), fmt.Sprintf("s%d", s))
			if err := os.MkdirAll(dir, 0o755); err != nil {
				b.Fatal(err)
			}
			for f := range 10 {
				if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("file%d.txt", f)), nil, 0o644); err != nil {
					b.Fatal(err)
				}
			}
		}
	}
	f := newFilter(Options{ExcludeNames: DefaultExcludeNames}, runtime.GOOS)
	for b.Loop() {
		var seen atomic.Int64
		if _, err := newScanner(f, runtime.GOOS, 4, &seen).scan(context.Background(), root, "root"); err != nil {
			b.Fatal(err)
		}
	}
}
