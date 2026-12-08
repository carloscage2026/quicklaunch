package hotkey

import (
	"errors"
	"slices"
	"testing"
)

// fakeRegistrar takes shortcuts unless another app holds them, as the
// system would.
type fakeRegistrar struct {
	taken      map[string]bool // held by other apps
	registered []string
	calls      []string
}

var errTaken = errors.New("taken")

func (f *fakeRegistrar) Register(acc string, fn func()) error {
	f.calls = append(f.calls, "register "+acc)
	if f.taken[acc] || slices.Contains(f.registered, acc) {
		return errTaken
	}
	f.registered = append(f.registered, acc)
	return nil
}

func (f *fakeRegistrar) Unregister(acc string) {
	f.calls = append(f.calls, "unregister "+acc)
	f.registered = slices.DeleteFunc(f.registered, func(a string) bool { return a == acc })
}

func TestRegisterFirstFallsBack(t *testing.T) {
	reg := &fakeRegistrar{taken: map[string]bool{"Alt+Space": true}}
	h := New(reg, func() {})
	got, err := h.RegisterFirst(Defaults("windows"))
	if err != nil || got != "Alt+Shift+Space" || h.Current() != "Alt+Shift+Space" {
		t.Fatalf("RegisterFirst = %q, %v; current %q", got, err, h.Current())
	}
	if !slices.Equal(reg.registered, []string{"Alt+Shift+Space"}) {
		t.Errorf("registered %q", reg.registered)
	}
}

func TestRegisterFirstNoneFree(t *testing.T) {
	reg := &fakeRegistrar{taken: map[string]bool{"Alt+Space": true, "Alt+Shift+Space": true, "Ctrl+Alt+Space": true}}
	h := New(reg, func() {})
	got, err := h.RegisterFirst(Defaults("windows"))
	if !errors.Is(err, ErrNone) || !errors.Is(err, errTaken) || got != "" {
		t.Errorf("RegisterFirst = %q, %v", got, err)
	}
}

func TestSetKeepsOldWhenTaken(t *testing.T) {
	reg := &fakeRegistrar{taken: map[string]bool{"Ctrl+Alt+Space": true}}
	h := New(reg, func() {})
	if err := h.Set("Alt+Shift+Space"); err != nil {
		t.Fatal(err)
	}
	if err := h.Set("Ctrl+Alt+Space"); !errors.Is(err, errTaken) {
		t.Errorf("Set(taken) = %v", err)
	}
	if h.Current() != "Alt+Shift+Space" || !slices.Equal(reg.registered, []string{"Alt+Shift+Space"}) {
		t.Errorf("current %q, registered %q", h.Current(), reg.registered)
	}
	if err := h.Set("Ctrl+Shift+K"); err != nil {
		t.Fatal(err)
	}
	if h.Current() != "Ctrl+Shift+K" || !slices.Equal(reg.registered, []string{"Ctrl+Shift+K"}) {
		t.Errorf("after a change: current %q, registered %q", h.Current(), reg.registered)
	}
	// The same keys again, written otherwise, change nothing.
	calls := len(reg.calls)
	if err := h.Set("shift+ctrl+k"); err != nil || len(reg.calls) != calls {
		t.Errorf("Set(same) = %v, calls %q", err, reg.calls[calls:])
	}
	if err := h.Set(""); err != nil || h.Current() != "" || len(reg.registered) != 0 {
		t.Errorf("Set(\"\") = %v, current %q, registered %q", err, h.Current(), reg.registered)
	}
}

func TestPauseResume(t *testing.T) {
	reg := &fakeRegistrar{}
	h := New(reg, func() {})
	if err := h.Set("Alt+Shift+Space"); err != nil {
		t.Fatal(err)
	}
	h.Pause()
	h.Pause()
	if len(reg.registered) != 0 {
		t.Fatalf("registered while paused: %q", reg.registered)
	}
	// A shortcut set while paused is registered as recording ends.
	if err := h.Set("Ctrl+Alt+K"); err != nil {
		t.Fatal(err)
	}
	if len(reg.registered) != 0 {
		t.Fatalf("registered while paused: %q", reg.registered)
	}
	if err := h.Resume(); err != nil || !slices.Equal(reg.registered, []string{"Ctrl+Alt+K"}) {
		t.Errorf("Resume = %v, registered %q", err, reg.registered)
	}
	if err := h.Resume(); err != nil {
		t.Errorf("a second Resume = %v", err)
	}

	h.Pause()
	reg.taken = map[string]bool{"Ctrl+Alt+K": true}
	if err := h.Resume(); !errors.Is(err, errTaken) || h.Current() != "" {
		t.Errorf("Resume of a taken shortcut = %v, current %q", err, h.Current())
	}
}

func TestEqual(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"Alt+Shift+Space", "shift+alt+space", true},
		{"Option+Space", "Alt+Space", true},
		{"Command+K", "Cmd+K", true},
		{"Ctrl+K", "Control+k", true},
		{"Alt+Space", "Alt+Shift+Space", false},
		{"Cmd+K", "Ctrl+K", false},
		{"", "", true},
	} {
		if got := Equal(tc.a, tc.b); got != tc.want {
			t.Errorf("Equal(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestDefaults(t *testing.T) {
	if d := Defaults("darwin"); d[0] != "Alt+Shift+Space" {
		t.Errorf("macOS default %q", d)
	}
	if d := Defaults("windows"); !slices.Equal(d, []string{"Alt+Space", "Alt+Shift+Space", "Ctrl+Alt+Space"}) {
		t.Errorf("Windows defaults %q", d)
	}
}
