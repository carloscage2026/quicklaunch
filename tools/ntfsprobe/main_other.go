//go:build !windows

// Ntfsprobe asks what the NTFS control codes allow on a Windows machine.
// There is nothing to ask elsewhere.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "ntfsprobe reads NTFS volumes, and only runs on Windows")
	os.Exit(2)
}
