package ntfs_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/carloscage2026/quicklaunch/internal/ntfs"
	"github.com/carloscage2026/quicklaunch/internal/ntfs/ntfstest"
)

// pipeListener is a listener whose connections are the ends of net.Pipe,
// which has no address, and no kernel: the helper's protocol, as it is in
// Windows' pipes, without them.
type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{conns: make(chan net.Conn), closed: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

// dial is a Dialer of the listener.
func (l *pipeListener) dial(ctx context.Context) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.conns <- server:
		return client, nil
	case <-l.closed:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// helper runs a Server over volumes, which a Remote reads through.
type helper struct {
	l       *pipeListener
	secret  []byte
	opened  map[byte]ntfs.Source
	mu      sync.Mutex
	served  chan struct{}
	authed  chan struct{}
	opens   int
	failOpn error
}

func startHelper(t *testing.T, vols map[byte]*ntfstest.Volume) *helper {
	t.Helper()
	h := &helper{l: newPipeListener(), secret: bytes.Repeat([]byte{0x5a}, 32), opened: map[byte]ntfs.Source{},
		served: make(chan struct{}), authed: make(chan struct{}, 64)}
	srv := &ntfs.Server{
		Secret:        h.secret,
		Authenticated: func() { h.authed <- struct{}{} },
		Open: func(drive byte) (ntfs.Source, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.opens++
			if h.failOpn != nil {
				return nil, h.failOpn
			}
			if src, ok := h.opened[drive]; ok {
				return src, nil
			}
			v := vols[drive]
			if v == nil {
				return nil, ntfs.ErrNotNTFS
			}
			src, err := v.Source()
			if err != nil {
				return nil, err
			}
			h.opened[drive] = src
			return src, nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { srv.Serve(ctx, h.l); close(h.served) }()
	t.Cleanup(func() {
		cancel()
		<-h.served
		for _, s := range h.opened {
			s.Close()
		}
	})
	return h
}

func (h *helper) remote(t *testing.T, drive byte) ntfs.Source {
	t.Helper()
	r := ntfs.NewRemote(h.l.dial, h.secret, drive)
	t.Cleanup(func() { r.Close() })
	return r
}

func TestRemoteLikeDirect(t *testing.T) {
	v := ntfstest.New()
	v.Create("Users/me/Documents/报告 😀.txt")
	v.CreateAttr("Users/me/hidden.dat", ntfs.AttrHidden)
	v.Create("a")
	h := startHelper(t, map[byte]*ntfstest.Volume{'C': v})
	remote := h.remote(t, 'C')
	direct := open(t, v)
	ctx := context.Background()

	// The journal.
	jr, err := remote.Journal(ctx)
	if err != nil {
		t.Fatal(err)
	}
	jd, _ := direct.Journal(ctx)
	if jr != jd {
		t.Errorf("Journal = %+v, direct %+v", jr, jd)
	}

	// The listing: the same entries, in the same order.
	got, want := enumerate(t, remote), enumerate(t, direct)
	if len(got) != len(want) {
		t.Fatalf("listed %d entries, direct lists %d", len(got), len(want))
	}
	for i := range want {
		if got[i].FRN != want[i].FRN || got[i].Parent != want[i].Parent || got[i].Attr != want[i].Attr ||
			got[i].SecurityID != want[i].SecurityID || got[i].name != want[i].name {
			t.Fatalf("entry %d: %+v, direct %+v", i, got[i], want[i])
		}
	}

	// The changes.
	v.Create("Users/me/new.txt")
	v.Rename("a", "b")
	v.Touch("b") // not asked for
	gb, err := remote.Read(ctx, jr.Next, jr.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	wb, _ := direct.Read(ctx, jr.Next, jr.ID, false)
	if gb.Next != wb.Next || len(gb.Changes) != len(wb.Changes) {
		t.Fatalf("Read = %d changes to %d, direct %d to %d", len(gb.Changes), gb.Next, len(wb.Changes), wb.Next)
	}
	for i := range wb.Changes {
		g, w := gb.Changes[i], wb.Changes[i]
		if g.FRN != w.FRN || g.Parent != w.Parent || g.Reason != w.Reason || g.USN != w.USN || string(g.Name) != string(w.Name) {
			t.Errorf("change %d: %+v, direct %+v", i, g, w)
		}
	}
}

func TestRemoteErrors(t *testing.T) {
	v := ntfstest.New()
	h := startHelper(t, map[byte]*ntfstest.Volume{'C': v})
	remote := h.remote(t, 'C')
	ctx := context.Background()
	j, err := remote.Journal(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// What the direct source says, the helper says, and the client says again.
	if _, err := remote.Read(ctx, j.Next, j.ID+1, false); !errors.Is(err, ntfs.ErrCursorLost) {
		t.Errorf("Read with another id = %v, want ErrCursorLost", err)
	}
	v.DeleteJournal()
	if _, err := remote.Journal(ctx); !errors.Is(err, ntfs.ErrNoJournal) || !errors.Is(err, ntfs.ErrUnavailable) {
		t.Errorf("Journal of a volume without one = %v", err)
	}
	// A drive the helper has no volume for, one that is no letter, and a helper that cannot open.
	if _, err := h.remote(t, 'D').Journal(ctx); !errors.Is(err, ntfs.ErrNotNTFS) {
		t.Errorf("Journal of another drive = %v, want ErrNotNTFS", err)
	}
	if _, err := h.remote(t, '1').Journal(ctx); err == nil {
		t.Error("a drive that is no letter was answered")
	}
	h.mu.Lock()
	h.failOpn = ntfs.ErrNeedsElevation
	h.mu.Unlock()
	if _, err := remote.Journal(ctx); !errors.Is(err, ntfs.ErrNeedsElevation) {
		t.Errorf("Journal when the helper cannot open = %v", err)
	}
}

func TestRemoteRefusesAClientWithAnotherSecret(t *testing.T) {
	v := ntfstest.New()
	h := startHelper(t, map[byte]*ntfstest.Volume{'C': v})
	bad := ntfs.NewRemote(h.l.dial, bytes.Repeat([]byte{1}, 32), 'C')
	defer bad.Close()
	if _, err := bad.Journal(context.Background()); err == nil {
		t.Error("a client with another secret was answered")
	}
	h.mu.Lock()
	opens := h.opens
	h.mu.Unlock()
	if opens != 0 {
		t.Errorf("the helper opened a volume %d times for a client it refused", opens)
	}
	select {
	case <-h.authed:
		t.Error("a client with another secret was counted as the app")
	default:
	}
}

func TestRemoteEnumerateStopsAndCancels(t *testing.T) {
	v := ntfstest.New()
	v.Silent(func() {
		for i := range 3000 {
			v.Create(fmt.Sprintf("d/file-with-a-long-enough-name-%05d.txt", i))
		}
	})
	h := startHelper(t, map[byte]*ntfstest.Volume{'C': v})
	remote := h.remote(t, 'C')

	stop := errors.New("stop")
	n := 0
	err := remote.Enumerate(context.Background(), func(ntfs.Entry) error {
		n++
		if n == 100 {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) || n != 100 {
		t.Errorf("Enumerate = %v after %d entries, want stop after 100", err, n)
	}
	// The pages are several, so the listing really came in pieces.
	count := 0
	if err := remote.Enumerate(context.Background(), func(ntfs.Entry) error { count++; return nil }); err != nil || count != v.Len() {
		t.Errorf("Enumerate = %v, %d entries of %d", err, count, v.Len())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := remote.Enumerate(ctx, func(ntfs.Entry) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("Enumerate with a done context = %v", err)
	}
}

// TestRemoteWaitingReadEnds checks that a read that waits for the journal ends
// with its context, and that the helper ends its call of the volume, so that
// it does not keep a read in the system for a client that has gone.
func TestRemoteWaitingReadEnds(t *testing.T) {
	v := ntfstest.New()
	waiting := make(chan struct{}, 8)
	v.OnWait = func() { waiting <- struct{}{} }
	h := startHelper(t, map[byte]*ntfstest.Volume{'C': v})
	remote := h.remote(t, 'C')
	j, err := remote.Journal(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := remote.Read(ctx, j.Next, j.ID, true); done <- err }()
	select {
	case <-waiting:
	case <-time.After(time.Minute):
		t.Fatal("the read did not reach the volume")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Read = %v, want the context's error", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("the read did not end with its context")
	}

	// The helper's call of the volume ended too: a change made now is read
	// by a new call, and only that one returns.
	got := make(chan ntfs.Batch, 1)
	go func() {
		b, _ := remote.Read(context.Background(), j.Next, j.ID, true)
		got <- b
	}()
	<-waiting
	v.Create("Docs/after.txt")
	select {
	case b := <-got:
		if len(b.Changes) == 0 {
			t.Error("the read that waited returned nothing")
		}
	case <-time.After(time.Minute):
		t.Fatal("the next read did not return")
	}
}

func TestRemoteCloseEndsCalls(t *testing.T) {
	v := ntfstest.New()
	waiting := make(chan struct{}, 8)
	v.OnWait = func() { waiting <- struct{}{} }
	h := startHelper(t, map[byte]*ntfstest.Volume{'C': v})
	remote := ntfs.NewRemote(h.l.dial, h.secret, 'C')
	j, err := remote.Journal(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := remote.Read(context.Background(), j.Next, j.ID, true); done <- err }()
	<-waiting
	if err := remote.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ntfs.ErrClosed) {
			t.Errorf("Read after Close = %v, want ErrClosed", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("Read did not end with Close")
	}
	if _, err := remote.Journal(context.Background()); !errors.Is(err, ntfs.ErrClosed) {
		t.Errorf("Journal after Close = %v", err)
	}
	if err := remote.Close(); err != nil {
		t.Errorf("a second Close = %v", err)
	}
}

func TestRemoteCallsAtOnce(t *testing.T) {
	v := ntfstest.New()
	v.Silent(func() {
		for i := range 400 {
			v.Create(fmt.Sprintf("d/f%d", i))
		}
	})
	h := startHelper(t, map[byte]*ntfstest.Volume{'C': v})
	remote := h.remote(t, 'C')
	j, _ := remote.Journal(context.Background())
	var wg sync.WaitGroup
	errs := make(chan error, 24)
	for i := range 24 {
		wg.Go(func() {
			switch i % 3 {
			case 0:
				_, err := remote.Journal(context.Background())
				errs <- err
			case 1:
				errs <- remote.Enumerate(context.Background(), func(ntfs.Entry) error { return nil })
			default:
				_, err := remote.Read(context.Background(), j.Next, j.ID, false)
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if len(h.authed) < 24 {
		t.Errorf("%d calls were let in, want 24", len(h.authed))
	}
}

var _ = slices.Equal[[]int]
