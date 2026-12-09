//go:build windows

package ntfs

import (
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ShellExecuteExW is not in x/sys: ShellExecute there says only that it failed,
// and for the prompt that is answered with No, the code that says so is what
// tells a refusal from a failure; and it gives no handle to the process it
// started, which the app needs to know it is the process it connects to.

var procShellExecuteEx = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

const (
	seeMaskNoCloseProcess = 0x00000040
	seeMaskNoAsync        = 0x00000100
	seeMaskFlagNoUI       = 0x00000400
)

// shellExecuteInfo is SHELLEXECUTEINFOW of shellapi.h. Go lays its fields out
// as C does, with the same padding, on both 32 and 64 bits.
type shellExecuteInfo struct {
	size          uint32
	mask          uint32
	hwnd          windows.Handle
	verb          *uint16
	file          *uint16
	parameters    *uint16
	directory     *uint16
	show          int32
	instApp       windows.Handle
	idList        uintptr
	class         *uint16
	keyClass      windows.Handle
	hotKey        uint32
	iconOrMonitor windows.Handle
	process       windows.Handle
}

// runAs starts the program file with the parameters, as an administrator, which
// has the system ask the user. It returns the process, which the caller closes,
// and its id. A prompt that is answered No fails with windows.ERROR_CANCELLED.
func runAs(file, parameters string) (process windows.Handle, pid uint32, err error) {
	// ShellExecuteEx may hand the work to a shell extension that wants COM, on
	// the thread that calls it, and returns before the process is made, with
	// no handle to it, unless it is told to wait.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE) == nil {
		defer windows.CoUninitialize()
	}
	verb, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return 0, 0, err
	}
	f, err := windows.UTF16PtrFromString(file)
	if err != nil {
		return 0, 0, err
	}
	p, err := windows.UTF16PtrFromString(parameters)
	if err != nil {
		return 0, 0, err
	}
	info := shellExecuteInfo{
		mask:       seeMaskNoCloseProcess | seeMaskNoAsync | seeMaskFlagNoUI,
		verb:       verb,
		file:       f,
		parameters: p,
		show:       windows.SW_HIDE,
	}
	info.size = uint32(unsafe.Sizeof(info))
	r, _, e := procShellExecuteEx.Call(uintptr(unsafe.Pointer(&info)))
	if r == 0 {
		return 0, 0, e
	}
	if info.process == 0 {
		return 0, 0, fmt.Errorf("ntfs: the system started no process")
	}
	pid, err = windows.GetProcessId(info.process)
	if err != nil {
		windows.CloseHandle(info.process)
		return 0, 0, err
	}
	return info.process, pid, nil
}
