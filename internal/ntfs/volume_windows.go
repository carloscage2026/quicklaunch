//go:build windows

package ntfs

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"syscall"

	"golang.org/x/sys/windows"
)

// OpenDevice opens the volume of a drive root such as `C:\` with the
// access given: windows.GENERIC_READ, which the control codes of the
// journal need of a process, or 0, which can only ask about the volume. It
// is the only place that opens one, and is exported for tools/ntfsprobe,
// which tries what each access allows; the index goes through a Provider.
//
// The handle is opened for overlapped I/O, which is what lets a call that
// waits for a change of the journal be ended on its own, with its context,
// and what makes the system leave such a read outstanding until a record
// comes, rather than return it empty after the request's time-out.
func OpenDevice(root string, access uint32) (Device, error) {
	if !isDriveRoot(root) {
		return nil, fmt.Errorf("%w: not the root of a drive", ErrUnavailable)
	}
	name, err := windows.UTF16PtrFromString(`\\.\` + root[:2]) // `\\.\C:`, with no backslash after it
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	h, err := windows.CreateFile(name, access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return nil, ErrNeedsElevation
		}
		return nil, fmt.Errorf("%w: opening the volume: %w", ErrUnavailable, err)
	}
	return &volume{h: h}, nil
}

// volume is the handle of an open volume.
type volume struct {
	h windows.Handle
}

// Control runs a control code with overlapped I/O. The system writes to the
// OVERLAPPED struct and to the buffers until the call is done, even after
// DeviceIoControl has returned: they are on the heap, which does not move,
// and held until the call has ended.
func (v *volume) Control(ctx context.Context, code uint32, in, out []byte) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	// A request not done when its thread ends is cancelled by the system:
	// the goroutine keeps its thread until it has the result.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	event, err := windows.CreateEvent(nil, 1, 0, nil) // manual reset, not signaled
	if err != nil {
		return 0, fmt.Errorf("ntfs: making an event: %w", err)
	}
	defer windows.CloseHandle(event) // nothing to do with a failure to close it

	ov := &windows.Overlapped{HEvent: event}
	var inp, outp *byte
	if len(in) > 0 {
		inp = &in[0]
	}
	if len(out) > 0 {
		outp = &out[0]
	}
	var n uint32
	err = windows.DeviceIoControl(v.h, code, inp, uint32(len(in)), outp, uint32(len(out)), &n, ov)
	if errors.Is(err, windows.ERROR_IO_PENDING) {
		// Cancel this request, and no other of the handle, as ctx is done.
		ended := make(chan struct{})
		stop := context.AfterFunc(ctx, func() {
			defer close(ended)
			windows.CancelIoEx(v.h, ov) // fails when the request is done by now: nothing to cancel
		})
		err = windows.GetOverlappedResult(v.h, ov, &n, true)
		if !stop() {
			<-ended // the cancel is under way: let it end before the handle may close
		}
	}
	runtime.KeepAlive(in)
	runtime.KeepAlive(out)
	runtime.KeepAlive(ov)
	if err == nil {
		return int(n), nil
	}
	if errors.Is(err, windows.ERROR_OPERATION_ABORTED) && ctx.Err() != nil {
		return 0, ctx.Err()
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return int(n), WinError(errno)
	}
	return int(n), err
}

func (v *volume) Close() error { return windows.CloseHandle(v.h) }
