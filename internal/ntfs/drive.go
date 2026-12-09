package ntfs

// IsDriveRoot reports whether root is the root of a drive, as `C:\`: the only
// roots that may be read from a volume's file table.
func IsDriveRoot(root string) bool { return isDriveRoot(root) }

// isDriveRoot reports whether root is the root of a drive, as `C:\`: the
// only roots whose volume is read from its file table. A folder of a
// drive, a network share or a path of another system is not, and the index
// walks it.
func isDriveRoot(root string) bool {
	if len(root) != 3 || root[1] != ':' || root[2] != '\\' {
		return false
	}
	c := root[0]
	return 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z'
}
