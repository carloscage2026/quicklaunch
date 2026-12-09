//go:build windows

package ntfs

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// These tests run the helper's side of the pipe, and the app's, in this one
// process, over a real named pipe. They need no rights: what they cover is
// the pipe's security descriptor, which go-winio parses, the checks of who is
// at the other end, and the protocol over the system's pipes. What they
// cannot is the prompt for administrator rights, which is a checklist.

// fakeSource answers the three calls with little.
type fakeSource struct{ journal Journal }

func (f fakeSource) Journal(context.Context) (Journal, error) { return f.journal, nil }
func (fakeSource) Enumerate(_ context.Context, fn func(Entry) error) error {
	return fn(Entry{FRN: 5<<48 | 5, Parent: 5<<48 | 5, Attr: AttrDirectory, Name: []byte("root")})
}
func (fakeSource) Read(ctx context.Context, from int64, id uint64, wait bool) (Batch, error) {
	if wait {
		<-ctx.Done()
		return Batch{}, ctx.Err()
	}
	return Batch{Next: from}, nil
}
func (fakeSource) Close() error { return nil }

func TestPipeSDDLIsValid(t *testing.T) {
	sddl, err := pipeSDDL()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := winio.SddlToSecurityDescriptor(sddl); err != nil {
		t.Errorf("%q is not a security descriptor: %v", sddl, err)
	}
}

func startPipeHelper(t *testing.T, pid uint32) (*helper, *helperArgs) {
	t.Helper()
	a, err := newHelperArgs(pid)
	if err != nil {
		t.Fatal(err)
	}
	l, srv, err := newHelperServer(a, func(drive byte) (Source, error) {
		if drive != 'C' {
			return nil, ErrNotNTFS
		}
		return fakeSource{Journal{ID: 7, First: 1, Next: 9, Serial: 3}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { srv.Serve(ctx, l); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	// The helper's own process is this one, which a launcher would take from
	// ShellExecuteEx.
	return &helper{args: a, pid: windows.GetCurrentProcessId()}, &a
}

func TestPipeHelperAnswersTheApp(t *testing.T) {
	h, _ := startPipeHelper(t, windows.GetCurrentProcessId())
	src := NewRemote(h.dial, h.args.secret, 'C')
	defer src.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	j, err := src.Journal(ctx)
	if err != nil || j.ID != 7 || j.Next != 9 || j.Serial != 3 {
		t.Fatalf("Journal = %+v, %v", j, err)
	}
	var names []string
	if err := src.Enumerate(ctx, func(e Entry) error { names = append(names, string(e.Name)); return nil }); err != nil || len(names) != 1 || names[0] != "root" {
		t.Errorf("Enumerate = %q, %v", names, err)
	}
	if b, err := src.Read(ctx, 4, 7, false); err != nil || b.Next != 4 {
		t.Errorf("Read = %+v, %v", b, err)
	}
	if _, err := NewRemote(h.dial, h.args.secret, 'D').Journal(ctx); !errors.Is(err, ErrNotNTFS) {
		t.Errorf("Journal of a drive the helper has not = %v", err)
	}

	// A read that waits ends with its context, and the helper's end of it too.
	waitCtx, stop := context.WithCancel(ctx)
	ended := make(chan error, 1)
	go func() { _, err := src.Read(waitCtx, 4, 7, true); ended <- err }()
	stop()
	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Read that waits = %v", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("a read that waits did not end with its context")
	}
}

func TestPipeHelperRefusesWhatIsNotTheApp(t *testing.T) {
	// A helper for another process than this one: its client is not that.
	h, _ := startPipeHelper(t, windows.GetCurrentProcessId()+1)
	src := NewRemote(h.dial, h.args.secret, 'C')
	defer src.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := src.Journal(ctx); err == nil {
		t.Error("a helper answered a client that is not the process it was started for")
	}

	// And one with the right process but another secret.
	h2, _ := startPipeHelper(t, windows.GetCurrentProcessId())
	bad := NewRemote(h2.dial, make([]byte, secretLen), 'C')
	defer bad.Close()
	if _, err := bad.Journal(ctx); err == nil {
		t.Error("a helper answered a client with another secret")
	}
}

func TestDialChecksTheServersProcess(t *testing.T) {
	h, _ := startPipeHelper(t, windows.GetCurrentProcessId())
	other := *h
	other.pid = windows.GetCurrentProcessId() + 1 // as if another process had made the pipe
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if c, err := other.dial(ctx); err == nil {
		c.Close()
		t.Error("a pipe made by another process than the helper's was taken for the helper's")
	}
	c, err := h.dial(ctx)
	if err != nil {
		t.Fatalf("dial = %v", err)
	}
	c.Close()
}

func TestHelperPipeCannotBeMadeTwice(t *testing.T) {
	// The pipe of a helper's name cannot be made again: no one takes the app's
	// place by making it first once the helper has.
	a, _ := newHelperArgs(windows.GetCurrentProcessId())
	l, _, err := newHelperServer(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if l2, _, err := newHelperServer(a, nil); err == nil {
		l2.Close()
		t.Error("a second pipe of the same name was made")
	}
}
