package ntfs

import (
	"context"
	"errors"
	"sync"
	"testing"
)

// fakeHelper is a helper for tests of the gate.
type fakeHelper struct {
	id      int
	alive   bool
	dropped bool
}

type launcher struct {
	mu    sync.Mutex
	asked int
	next  error
}

func (l *launcher) launch(context.Context) (*fakeHelper, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.asked++
	if l.next != nil {
		return nil, l.next
	}
	return &fakeHelper{id: l.asked, alive: true}, nil
}

func get(g *gate[*fakeHelper], ctx context.Context, mayAsk bool, l *launcher) (*fakeHelper, error) {
	return g.get(ctx, mayAsk, l.launch, func(h *fakeHelper) bool { return h.alive }, func(h *fakeHelper) { h.dropped = true })
}

func TestGateAsksOnce(t *testing.T) {
	var g gate[*fakeHelper]
	l := &launcher{}
	first, err := get(&g, context.Background(), true, l)
	if err != nil || first == nil {
		t.Fatal(err)
	}
	for range 5 {
		h, err := get(&g, context.Background(), true, l)
		if err != nil || h != first {
			t.Fatalf("another call = %v, %v: the helper is the first", h, err)
		}
	}
	if l.asked != 1 {
		t.Errorf("the user was asked %d times", l.asked)
	}
}

func TestGateRemembersNo(t *testing.T) {
	var g gate[*fakeHelper]
	l := &launcher{next: ErrDeclined}
	for range 3 {
		if _, err := get(&g, context.Background(), true, l); !errors.Is(err, ErrDeclined) || !errors.Is(err, ErrUnavailable) {
			t.Fatalf("get = %v, want ErrDeclined", err)
		}
	}
	if l.asked != 1 {
		t.Errorf("the user was asked %d times after saying no", l.asked)
	}
	// The setting turned off, and on again, asks again.
	if _, err := get(&g, context.Background(), false, l); !errors.Is(err, ErrNeedsElevation) {
		t.Errorf("get with the setting off = %v", err)
	}
	l.next = nil
	if h, err := get(&g, context.Background(), true, l); err != nil || h == nil || l.asked != 2 {
		t.Errorf("after the setting was turned on again: %v, %v, asked %d times", h, err, l.asked)
	}
}

func TestGateDoesNotRestartAHelperThatEnded(t *testing.T) {
	var g gate[*fakeHelper]
	l := &launcher{}
	h, _ := get(&g, context.Background(), true, l)
	h.alive = false
	if _, err := get(&g, context.Background(), true, l); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("get after the helper ended = %v", err)
	}
	if !h.dropped {
		t.Error("the helper that ended was not let go of")
	}
	if _, err := get(&g, context.Background(), true, l); !errors.Is(err, ErrUnavailable) || l.asked != 1 {
		t.Errorf("get again = %v, asked %d times: a helper that ended is not started again by itself", err, l.asked)
	}
	// Turned off, and on: a new one.
	get(&g, context.Background(), false, l)
	if h2, err := get(&g, context.Background(), true, l); err != nil || h2 == h || l.asked != 2 {
		t.Errorf("after the setting was turned on again: %v, %v, asked %d times", h2, err, l.asked)
	}
}

func TestGateSettingOffLetsGoOfARunningHelper(t *testing.T) {
	var g gate[*fakeHelper]
	l := &launcher{}
	h, _ := get(&g, context.Background(), true, l)
	if _, err := get(&g, context.Background(), false, l); !errors.Is(err, ErrNeedsElevation) {
		t.Fatalf("get = %v", err)
	}
	if !h.dropped {
		t.Error("the running helper was kept when the setting went off")
	}
}

func TestGateCancelledPromptIsAskedAgain(t *testing.T) {
	var g gate[*fakeHelper]
	l := &launcher{next: context.Canceled}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := get(&g, ctx, true, l); !errors.Is(err, context.Canceled) {
		t.Fatalf("get = %v", err)
	}
	l.next = nil
	if h, err := get(&g, context.Background(), true, l); err != nil || h == nil {
		t.Errorf("a prompt that was stopped, and not answered, is not asked again: %v, %v", h, err)
	}
}

func TestGateDoesNotRetryAFailureToStart(t *testing.T) {
	var g gate[*fakeHelper]
	boom := errors.New("boom")
	l := &launcher{next: boom}
	for range 3 {
		if _, err := get(&g, context.Background(), true, l); !errors.Is(err, boom) {
			t.Fatalf("get = %v", err)
		}
	}
	if l.asked != 1 {
		t.Errorf("a helper that did not start was started %d times", l.asked)
	}
}

func TestGateAsksOneAtATime(t *testing.T) {
	var g gate[*fakeHelper]
	l := &launcher{}
	var wg sync.WaitGroup
	got := make(chan *fakeHelper, 16)
	for range 16 {
		wg.Go(func() {
			h, err := get(&g, context.Background(), true, l)
			if err != nil {
				t.Error(err)
			}
			got <- h
		})
	}
	wg.Wait()
	close(got)
	var first *fakeHelper
	for h := range got {
		if first == nil {
			first = h
		}
		if h != first {
			t.Error("two helpers were made")
		}
	}
	if l.asked != 1 {
		t.Errorf("the user was asked %d times at once", l.asked)
	}
}
