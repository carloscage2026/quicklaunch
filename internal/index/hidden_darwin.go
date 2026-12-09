package index

import (
	"os"
	"syscall"
)

// isHidden reports whether Finder hides a file or a folder: those with
// the hidden flag (chflags hidden), as macOS gives folders of its own. A
// name starting with a dot is hidden on every system, which the scanner
// checks first.
func isHidden(_ string, de os.DirEntry) bool {
	if !de.IsDir() {
		return false // only folders: a stat for every file would double a scan
	}
	info, err := de.Info()
	if err != nil {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Flags&0x8000 != 0 // UF_HIDDEN
}

// isFileLike reports whether an entry Go calls irregular is a file to the
// user: macOS has none, and the scanner leaves them out.
func isFileLike(os.DirEntry) bool { return false }
