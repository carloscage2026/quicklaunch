package index

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"sync"
)

// visibility says whether the user may list a folder, for the index of a
// volume that is read with more rights than the user has: the file table
// has every folder of the drive, the other accounts' included, and a walk of
// the folders by the user finds only those they may open. The files of a
// folder that is not listable are not found either, as in a walk.
//
// Whether a folder may be listed is a matter of its security descriptor and
// the user alone, and the volume gives each folder the number of its
// descriptor: the folders of a drive share a few thousand, so probing one
// folder of each number says it for all of them. A nil visibility lists all.
type visibility struct {
	// probe tries to list the folder at path: nil when it may be, an error
	// that is fs.ErrPermission when it may not, and any other when what
	// stood in the way may be gone in a moment, which says nothing of the
	// folder's descriptor.
	probe func(path string) error

	mu   sync.Mutex
	memo map[uint32]bool
}

// newVisibility returns a visibility that asks the file system whether the
// user may open a folder, or, when probe is not nil, asks it.
func newVisibility(probe func(path string) error) *visibility {
	if probe == nil {
		probe = openFolder
	}
	return &visibility{probe: probe, memo: map[uint32]bool{}}
}

// openFolder opens a folder and reads a name of it: what listing it takes.
func openFolder(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Readdirnames(1); err != nil && err != io.EOF {
		return err
	}
	return nil
}

// listable reports whether the user may list the folder at path, whose
// security descriptor has the number sec. What is said for one folder of a
// number is said for the others, when it is that the user may not or may: a
// folder that could not be probed for another reason is not listable for
// now, and says nothing of the number. A number of 0, which the volume gives
// to a folder it has not told the descriptor of, is probed folder by folder.
func (v *visibility) listable(path string, sec uint32) bool {
	if v == nil {
		return true
	}
	if sec != 0 {
		v.mu.Lock()
		ok, known := v.memo[sec]
		v.mu.Unlock()
		if known {
			return ok
		}
	}
	err := v.probe(path)
	ok := err == nil
	definite := ok || errors.Is(err, fs.ErrPermission)
	if sec != 0 && definite {
		v.mu.Lock()
		v.memo[sec] = ok
		v.mu.Unlock()
	}
	return ok
}
