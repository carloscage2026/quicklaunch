package actions

import (
	"os/exec"
	"syscall"
)

// createNewConsole is CreateProcess's CREATE_NEW_CONSOLE: the console
// program gets a window of its own, as the app has none to share.
const createNewConsole = 0x00000010

// newConsole has cmd start in a console window of its own.
func newConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewConsole}
}
