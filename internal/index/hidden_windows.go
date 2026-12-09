package index

import (
	"os"
	"syscall"
)

// isHidden reports whether Explorer hides a file or a folder by default:
// those with the hidden or the system attribute.
func isHidden(_ string, de os.DirEntry) bool {
	return attributes(de)&(syscall.FILE_ATTRIBUTE_HIDDEN|syscall.FILE_ATTRIBUTE_SYSTEM) != 0
}

// isFileLike reports whether an entry Go calls irregular is a file to the
// user, which is indexed: a reparse point that is no folder, as OneDrive's
// files kept online. Junctions and mount points, which Go calls irregular
// too, have the directory attribute: they are left out, as links are,
// since what they point to is indexed where it is and following them can
// loop.
func isFileLike(de os.DirEntry) bool {
	return attributes(de)&syscall.FILE_ATTRIBUTE_DIRECTORY == 0
}

// attributes returns an entry's file attributes, which ReadDir read with
// the listing, 0 when unknown.
func attributes(de os.DirEntry) uint32 {
	info, err := de.Info()
	if err != nil {
		return 0
	}
	if d, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		return d.FileAttributes
	}
	return 0
}
