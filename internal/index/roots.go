package index

import (
	"path/filepath"
	"slices"
	"strings"
)

// volume is a mounted volume of macOS, as statfs describes it.
type volume struct {
	path string
	// local is set for a volume of a disk of the computer, not of the
	// network; readOnly for one that can't be written, as a disk image;
	// hidden for one Finder does not show (MNT_DONTBROWSE); boot for the
	// startup disk, whose files are under the home folder and the system.
	local, readOnly, hidden, boot bool
	// backup is set for a Time Machine volume.
	backup bool
}

// volumeRoots returns the volumes worth indexing: local, writable, shown
// by Finder, other than the startup disk and Time Machine's.
func volumeRoots(vols []volume) []string {
	var out []string
	for _, v := range vols {
		name := filepath.Base(v.path)
		if !v.local || v.readOnly || v.hidden || v.boot || v.backup || strings.HasPrefix(name, "com.apple.") {
			continue
		}
		out = append(out, v.path)
	}
	return out
}

// driveFixed is GetDriveType's DRIVE_FIXED: a hard disk or an SSD.
const driveFixed = 3

// fixedDrives returns the roots of the fixed drives among the letters of
// mask, GetLogicalDrives' bits from A, as driveType tells them.
func fixedDrives(mask uint32, driveType func(root string) uint32) []string {
	var out []string
	for i := range 26 {
		if mask&(1<<i) == 0 {
			continue
		}
		root := string(rune('A'+i)) + `:\`
		if driveType(root) == driveFixed {
			out = append(out, root)
		}
	}
	return out
}

// cleanRoots returns roots cleaned, without duplicates and without those
// inside another, which the other covers, in their order.
func cleanRoots(roots []string, fold bool) []string {
	var cleaned []string
	for _, r := range roots {
		if r == "" {
			continue
		}
		r = filepath.Clean(r)
		if !slices.ContainsFunc(cleaned, func(c string) bool { return samePath(c, r, fold) }) {
			cleaned = append(cleaned, r)
		}
	}
	var out []string
	for _, r := range cleaned {
		inside := slices.ContainsFunc(cleaned, func(o string) bool { return !samePath(o, r, fold) && within(r, o, fold) })
		if !inside {
			out = append(out, r)
		}
	}
	return out
}
