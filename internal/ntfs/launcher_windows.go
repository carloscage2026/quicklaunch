//go:build windows

package ntfs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

const (
	// promptWait is how long the user has to answer the prompt for
	// administrator rights: after it, the answer is taken for no.
	promptWait = 2 * time.Minute
	// pipeWait is how long a helper that was started has to make its pipe.
	pipeWait = 15 * time.Second
	// pipeRetry is how often a pipe that is not there yet is tried for.
	pipeRetry = 50 * time.Millisecond
)

// helper is a helper process this app started, and what it takes to connect to
// it.
type helper struct {
	args    helperArgs
	process windows.Handle // for telling it is gone
	pid     uint32
}

// status says whether the helper's process is running, and if it is not,
// whether it ended as it was to: with the exit code of 0.
func (h *helper) status() helperStatus {
	if ev, err := windows.WaitForSingleObject(h.process, 0); err == nil && ev == uint32(windows.WAIT_TIMEOUT) {
		return helperRunning
	}
	var code uint32
	if err := windows.GetExitCodeProcess(h.process, &code); err == nil && code == 0 {
		return helperExited
	}
	return helperFailed
}

// alive reports whether the helper's process is running.
func (h *helper) alive() bool { return h.status() == helperRunning }

func (h *helper) close() { windows.CloseHandle(h.process) }

// launchHelper starts the helper, which has the system ask the user for
// administrator rights, and waits for its pipe. It fails with ErrDeclined when
// the user says no, or does not answer in promptWait. It is called on no
// thread that must not wait: it takes as long as the user does.
func launchHelper(ctx context.Context) (*helper, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	args, err := newHelperArgs(windows.GetCurrentProcessId())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}

	// ShellExecuteEx does not return until the prompt is answered, and cannot
	// be cancelled: it runs on a goroutine of its own, and a prompt that is
	// left unanswered is let go of. Its helper, if the user says yes after
	// that, finds no one to speak to it and ends.
	type started struct {
		process windows.Handle
		pid     uint32
		err     error
	}
	result := make(chan started, 1)
	go func() {
		process, pid, err := runAs(exe, args.commandLine())
		result <- started{process, pid, err}
	}()
	ctx, cancel := context.WithTimeout(ctx, promptWait)
	defer cancel()
	var st started
	select {
	case st = <-result:
	case <-ctx.Done():
		go func() { // closes what it gets, as nothing else will
			if st := <-result; st.err == nil {
				windows.CloseHandle(st.process)
			}
		}()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, ErrDeclined
		}
		return nil, ctx.Err()
	}
	if st.err != nil {
		if errors.Is(st.err, windows.ERROR_CANCELLED) {
			return nil, ErrDeclined
		}
		return nil, fmt.Errorf("%w: starting the helper: %w", ErrUnavailable, st.err)
	}
	h := &helper{args: args, process: st.process, pid: st.pid}

	// The user said yes: the helper makes its pipe within moments.
	wait, stop := context.WithTimeout(context.Background(), pipeWait)
	defer stop()
	for {
		c, err := h.dial(wait)
		if err == nil {
			c.Close() // a connection that says nothing, and is let go
			return h, nil
		}
		if !h.alive() {
			h.close()
			return nil, fmt.Errorf("%w: the helper ended: %w", ErrUnavailable, err)
		}
		select {
		case <-wait.Done():
			h.close()
			return nil, fmt.Errorf("%w: the helper made no pipe: %w", ErrUnavailable, err)
		case <-ctx.Done():
			h.close()
			return nil, ctx.Err()
		case <-time.After(pipeRetry):
		}
	}
}

// dial connects to the helper's pipe, and checks that the process that made it
// is the helper: a process that made a pipe of that name first, which the name
// being on the command line of the helper lets a program of the user's try,
// does not get what the app says to it.
func (h *helper) dial(ctx context.Context) (net.Conn, error) {
	c, err := winio.DialPipeContext(ctx, pipePath(h.args.pipe))
	if err != nil {
		return nil, err
	}
	f, ok := c.(interface{ Fd() uintptr })
	if !ok {
		c.Close()
		return nil, errors.New("the connection has no handle")
	}
	var server uint32
	if err := windows.GetNamedPipeServerProcessId(windows.Handle(f.Fd()), &server); err != nil {
		c.Close()
		return nil, fmt.Errorf("finding the server's process: %w", err)
	}
	if server != h.pid {
		c.Close()
		slog.Warn("a pipe of the helper's name is made by another process", "pid", server, "helper", h.pid)
		return nil, fmt.Errorf("the pipe is the process %d's, not the helper's", server)
	}
	return c, nil
}
