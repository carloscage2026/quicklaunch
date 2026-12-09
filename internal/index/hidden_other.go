//go:build !darwin && !windows

package index

import "os"

// isHidden reports whether the file manager hides a file: on Linux, names
// starting with a dot alone, which the scanner checks first.
func isHidden(string, os.DirEntry) bool { return false }

// isFileLike reports whether an entry Go calls irregular is a file to the
// user: Linux has none, and the scanner leaves them out.
func isFileLike(os.DirEntry) bool { return false }
