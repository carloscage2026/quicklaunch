//go:build !windows

package actions

import "os/exec"

// newConsole does nothing where consoles are no windows of their own:
// TerminalCommand's commands for Windows are only built here, in tests.
func newConsole(*exec.Cmd) {}
