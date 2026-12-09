//go:build !darwin && !windows

package index

// DefaultRoots returns the folders indexed by default on Linux: the home
// folder.
func DefaultRoots(home string) []string {
	return []string{home}
}
