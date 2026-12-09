//go:build windows

package ntfs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// helperIdle is how long a helper waits for the app to speak to it, from its
// start: it starts only once the user said yes, so the app is there within
// moments.
const helperIdle = 30 * time.Second

// helperLinger is how long a helper that no call is using stays: the setting
// that lets it be started turned off ends the calls, and it goes soon after.
const helperLinger = 2 * time.Minute

// pipePath returns the path of the named pipe of a helper.
func pipePath(name string) string { return `\\.\pipe\` + name }

// pipeSDDL returns the security descriptor of a helper's pipe: the user who
// runs it may use it, and no one else. The pipe is made by a process of high
// integrity, which labels what it makes as of high integrity, and a process
// of medium integrity, the app as the user runs it, may not write to that: so
// the pipe is labelled as of medium integrity, which only forbids those below
// it, as a sandboxed program, from writing to it.
func pipeSDDL() (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("ntfs: finding the user: %w", err)
	}
	return "D:P(A;;GA;;;" + u.User.Sid.String() + ")S:(ML;;NW;;;ME)", nil
}

// RunHelper is the elevated helper: the app, started as an administrator by
// the user who allowed it, to read the volumes the app cannot, and to answer
// the three calls of a Source for them, over a pipe, to the app alone. It
// returns the process's exit code, and is to be called before the app does
// anything else, as main does for HelperFlag, with the arguments after it.
//
// It ends when the app does, when the pipe fails, or if the app does not
// speak to it soon after it starts.
func RunHelper(args []string) int {
	a, err := parseHelperArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if !IsElevated() {
		fmt.Fprintln(os.Stderr, "ntfs: the helper has no administrator rights")
		return 3
	}
	if err := runHelper(context.Background(), a); err != nil {
		slog.Error("the NTFS helper failed", "err", err)
		return 1
	}
	return 0
}

func runHelper(ctx context.Context, a helperArgs) error {
	parent, err := openParent(a.parent)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(parent)

	vols := &volumes{srcs: map[byte]Source{}}
	defer vols.close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	idle := time.AfterFunc(helperIdle, cancel) // if the app never speaks
	defer idle.Stop()
	l, srv, err := newHelperServer(a, vols.open)
	if err != nil {
		return err
	}
	srv.Authenticated = func() { idle.Stop() }
	srv.Idle = func() { idle.Reset(helperLinger) }
	go func() { // with the app
		windows.WaitForSingleObject(parent, windows.INFINITE)
		cancel()
	}()
	return srv.Serve(ctx, l)
}

// newHelperServer makes the pipe of a helper and the Server that answers on
// it: only the user may use the pipe, and only the process the arguments
// name may speak on it, with the secret they give. open is how it reads a
// drive's volume.
func newHelperServer(a helperArgs, open func(drive byte) (Source, error)) (net.Listener, *Server, error) {
	sddl, err := pipeSDDL()
	if err != nil {
		return nil, nil, err
	}
	l, err := winio.ListenPipe(pipePath(a.pipe), &winio.PipeConfig{SecurityDescriptor: sddl, InputBufferSize: 64 << 10, OutputBufferSize: 64 << 10})
	if err != nil {
		return nil, nil, fmt.Errorf("ntfs: making the pipe: %w", err)
	}
	return l, &Server{Secret: a.secret, Open: open, Verify: verifyClient(a.parent)}, nil
}

// openParent opens the process of the app, for waiting for it to end, and
// checks it runs the program the helper does: a helper does not serve
// whatever process says it is its parent, which a program the user did not
// mean to elevate would.
func openParent(pid uint32) (windows.Handle, error) {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, fmt.Errorf("ntfs: opening the app's process: %w", err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		windows.CloseHandle(h)
		return 0, fmt.Errorf("ntfs: finding the program of the app's process: %w", err)
	}
	own, err := os.Executable()
	if err != nil {
		windows.CloseHandle(h)
		return 0, err
	}
	if theirs := windows.UTF16ToString(buf[:n]); !strings.EqualFold(filepath.Clean(theirs), filepath.Clean(own)) {
		windows.CloseHandle(h)
		return 0, fmt.Errorf("ntfs: the app's process runs another program than the helper")
	}
	return h, nil
}

// verifyClient returns the Verify of a Server for the app's process: the
// process at the other end of a pipe is the one the helper was started for.
// A same-user program can read the secret on the helper's command line, and
// the pipe's rights are the user's: the process id is what it cannot say it
// is.
func verifyClient(pid uint32) func(net.Conn) error {
	return func(c net.Conn) error {
		f, ok := c.(interface{ Fd() uintptr })
		if !ok {
			return errors.New("the connection has no handle")
		}
		var client uint32
		if err := windows.GetNamedPipeClientProcessId(windows.Handle(f.Fd()), &client); err != nil {
			return fmt.Errorf("finding the client's process: %w", err)
		}
		if client != pid {
			return fmt.Errorf("the client is the process %d, not %d", client, pid)
		}
		return nil
	}
}

// volumes are the volumes a helper has opened, one for each drive, made when
// it is first asked for.
type volumes struct {
	mu   sync.Mutex
	srcs map[byte]Source
}

func (v *volumes) open(drive byte) (Source, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if src, ok := v.srcs[drive]; ok {
		return src, nil
	}
	root := string(rune(drive)) + `:\`
	p, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return nil, err
	}
	if windows.GetDriveType(p) != windows.DRIVE_FIXED {
		return nil, fmt.Errorf("%w: not a fixed drive", ErrUnavailable)
	}
	dev, err := OpenDevice(root, windows.GENERIC_READ)
	if err != nil {
		return nil, err
	}
	src, err := NewSource(dev)
	if err != nil {
		return nil, err
	}
	v.srcs[drive] = src
	return src, nil
}

func (v *volumes) close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, src := range v.srcs {
		src.Close() // nothing to do with a failure to close a volume as the helper ends
	}
	clear(v.srcs)
}
