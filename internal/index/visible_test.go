package index

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/carloscage2026/quicklaunch/internal/ntfs/ntfstest"
)

func TestVisibilityMemoisesBySecurityID(t *testing.T) {
	var probes atomic.Int64
	denied := map[string]bool{"/vol/other": true}
	v := newVisibility(func(path string) error {
		probes.Add(1)
		if denied[path] {
			return fs.ErrPermission
		}
		return nil
	})
	// One probe says it for every folder of the descriptor.
	for _, p := range []string{"/vol/a", "/vol/b", "/vol/c/d"} {
		if !v.listable(p, 0x101) {
			t.Errorf("%s: not listable", p)
		}
	}
	if probes.Load() != 1 {
		t.Errorf("%d probes for three folders of one descriptor", probes.Load())
	}
	if v.listable("/vol/other", 0x205) || v.listable("/vol/other/inner", 0x205) {
		t.Error("a folder the user may not list is listable")
	}
	if probes.Load() != 2 {
		t.Errorf("%d probes after a second descriptor, want 2", probes.Load())
	}
	// Descriptor 0 is the volume's way of saying it does not know: folder by folder.
	v.listable("/vol/a", 0)
	v.listable("/vol/a", 0)
	if probes.Load() != 4 {
		t.Errorf("%d probes for two folders with no descriptor, want 4 in all", probes.Load())
	}
	// A nil visibility lists everything, as a source that reads no more than the user may.
	var none *visibility
	if !none.listable("/anywhere", 5) {
		t.Error("a nil visibility hides a folder")
	}
}

// TestVisibilityRemembersOnlyAnswers checks that a probe that fails for a
// reason that may pass says nothing of the descriptor: a folder removed as it
// was looked at must not hide the others of its descriptor.
func TestVisibilityRemembersOnlyAnswers(t *testing.T) {
	fail := true
	v := newVisibility(func(string) error {
		if fail {
			return fs.ErrNotExist
		}
		return nil
	})
	if v.listable("/vol/gone", 0x300) {
		t.Error("a folder that is gone is listable")
	}
	fail = false
	if !v.listable("/vol/there", 0x300) {
		t.Error("a folder of the descriptor is hidden by a probe of another that failed for another reason")
	}
}

func TestOpenFolder(t *testing.T) {
	dir := t.TempDir()
	if err := openFolder(dir); err != nil {
		t.Errorf("an empty folder: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "f"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := openFolder(dir); err != nil {
		t.Errorf("a folder with a file: %v", err)
	}
	if err := openFolder(filepath.Join(dir, "nope")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a folder that is not there: %v", err)
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		locked := filepath.Join(dir, "locked")
		if err := os.Mkdir(locked, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(locked, 0o755) })
		if err := openFolder(locked); !errors.Is(err, fs.ErrPermission) {
			t.Errorf("a folder that may not be read: %v", err)
		}
	}
}

func TestRestrictedSourceHidesFoldersTheUserCannotList(t *testing.T) {
	root := t.TempDir()
	vol := ntfstest.New()
	vol.Create("Users/me/Documents/mine.txt")
	vol.Create("Users/other/Documents/theirs.txt")
	vol.Create("Users/other/Public/shared.txt")
	vol.Create("Shared/everyone.txt")
	vol.SetSecurity("Users/other", 0x777)
	vol.SetSecurity("Users/other/Documents", 0x777)
	prov := ntfstest.NewProvider()
	prov.Add(root, vol)
	prov.Restrict(root)

	var probed []string
	x := New(Config{GOOS: runtime.GOOS, Volumes: prov, Probe: func(path string) error {
		rel, _ := filepath.Rel(root, path)
		probed = append(probed, filepath.ToSlash(rel))
		if strings.Contains(filepath.ToSlash(rel), "Users/other") {
			return fs.ErrPermission
		}
		return nil
	}})
	t.Cleanup(x.Close)
	x.Configure(Options{Roots: []string{root}})
	settleBy(t, x)

	got := allPaths(t, x)
	var rels []string
	for _, p := range got {
		r, _ := filepath.Rel(root, p)
		rels = append(rels, filepath.ToSlash(r))
	}
	for _, want := range []string{"Users/me/Documents/mine.txt", "Shared/everyone.txt", "Users/other"} {
		if want == "Users/other" {
			continue
		}
		if !slices.Contains(rels, want) {
			t.Errorf("%q is not found", want)
		}
	}
	for _, hidden := range []string{"Users/other", "Users/other/Documents", "Users/other/Documents/theirs.txt", "Users/other/Public/shared.txt"} {
		if slices.Contains(rels, hidden) {
			t.Errorf("%q is found, and the user may not list its folder", hidden)
		}
	}
	if len(probed) == 0 {
		t.Error("no folder was probed")
	}
}
