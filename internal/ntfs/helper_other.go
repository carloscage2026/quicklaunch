//go:build !windows

package ntfs

import (
	"fmt"
	"os"
)

// RunHelper is the elevated helper, which only exists on Windows: it is
// started with HelperFlag by an app that wants to read a volume it has no
// rights to. It returns the exit code of the process.
func RunHelper([]string) int {
	fmt.Fprintln(os.Stderr, "the NTFS helper only runs on Windows")
	return 2
}
