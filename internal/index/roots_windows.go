package index

import "golang.org/x/sys/windows"

// DefaultRoots returns the folders indexed by default on Windows: every
// fixed drive, the home folder among them.
func DefaultRoots(home string) []string {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return []string{home}
	}
	roots := fixedDrives(mask, func(root string) uint32 {
		p, err := windows.UTF16PtrFromString(root)
		if err != nil {
			return 0
		}
		return windows.GetDriveType(p)
	})
	if len(roots) == 0 {
		return []string{home}
	}
	return roots
}
