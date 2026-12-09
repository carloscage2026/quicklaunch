package index

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// DefaultRoots returns the folders indexed by default on macOS: the home
// folder, and the local volumes Finder shows other than the startup disk,
// as external drives.
func DefaultRoots(home string) []string {
	roots := []string{home}
	return append(roots, volumeRoots(mountedVolumes())...)
}

// mountedVolumes describes the volumes mounted in /Volumes.
func mountedVolumes() []volume {
	entries, err := os.ReadDir("/Volumes")
	if err != nil {
		return nil
	}
	var out []volume
	for _, de := range entries {
		if de.Type()&os.ModeSymlink != 0 {
			continue // the startup disk's link to /
		}
		path := filepath.Join("/Volumes", de.Name())
		var st unix.Statfs_t
		if err := unix.Statfs(path, &st); err != nil {
			continue
		}
		mountedOn := unix.ByteSliceToString(st.Mntonname[:])
		_, tmErr := os.Stat(filepath.Join(path, "Backups.backupdb"))
		out = append(out, volume{
			path:     path,
			local:    st.Flags&unix.MNT_LOCAL != 0,
			readOnly: st.Flags&unix.MNT_RDONLY != 0,
			hidden:   st.Flags&unix.MNT_DONTBROWSE != 0,
			boot:     mountedOn == "/" || mountedOn != path, // not a mount point of its own
			backup:   tmErr == nil,
		})
	}
	return out
}
