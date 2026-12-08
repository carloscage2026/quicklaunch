// Package hotkey registers the global shortcut that shows and hides the
// panel. It tries the platform's defaults in turn, keeps the shortcut that
// took, and changes it without losing the old one when the new one is
// taken.
package hotkey

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Registrar registers global shortcuts, as mygo.GlobalShortcut does.
type Registrar interface {
	Register(accelerator string, fn func()) error
	Unregister(accelerator string)
}

// Defaults returns the shortcuts tried in turn on goos, the first one free
// taken. macOS gives a shortcut to every app that registers it and tells of
// no conflict, so its default avoids ⌘Space (Spotlight) and ⌥Space
// (Raycast, Alfred); Windows tells, so Alt+Space, as PowerToys Run uses,
// comes first there.
func Defaults(goos string) []string {
	if goos == "darwin" {
		return []string{"Alt+Shift+Space", "Cmd+Alt+Shift+Space"}
	}
	return []string{"Alt+Space", "Alt+Shift+Space", "Ctrl+Alt+Space"}
}

// ErrNone is returned when no candidate shortcut could be registered.
var ErrNone = errors.New("hotkey: no shortcut could be registered")

// Hotkey is the app's global shortcut. Its methods run on the main thread.
type Hotkey struct {
	reg     Registrar
	fn      func()
	current string // "" while none is registered
	paused  bool
}

// New returns a hotkey calling fn when pressed, with no shortcut yet.
func New(reg Registrar, fn func()) *Hotkey {
	return &Hotkey{reg: reg, fn: fn}
}

// Current returns the registered shortcut, "" for none.
func (h *Hotkey) Current() string { return h.current }

// RegisterFirst registers the first of candidates that is free, in place
// of the current shortcut, and returns it. When none is free it keeps the
// current one and returns ErrNone with the reasons.
func (h *Hotkey) RegisterFirst(candidates []string) (string, error) {
	var errs []error
	for _, acc := range candidates {
		if acc == "" {
			continue
		}
		if err := h.Set(acc); err != nil {
			errs = append(errs, err)
			continue
		}
		return acc, nil
	}
	return h.current, errors.Join(append([]error{ErrNone}, errs...)...)
}

// Set makes acc the shortcut. When acc is taken it keeps the current
// shortcut and returns the error. Setting the current shortcut again does
// nothing; an empty acc unregisters the shortcut.
func (h *Hotkey) Set(acc string) error {
	acc = strings.TrimSpace(acc)
	if Equal(acc, h.current) {
		return nil
	}
	if acc == "" {
		h.unregister()
		h.current = ""
		return nil
	}
	if h.paused {
		h.current = acc // registered as Resume runs
		return nil
	}
	if err := h.reg.Register(acc, h.fn); err != nil {
		return fmt.Errorf("hotkey %s: %w", acc, err)
	}
	h.unregister()
	h.current = acc
	return nil
}

// Pause unregisters the shortcut until Resume, as while the user records a
// new one: the system would take the keys before the window sees them.
func (h *Hotkey) Pause() {
	if h.paused {
		return
	}
	h.unregister()
	h.paused = true
}

// Resume registers the shortcut again after Pause. When it was taken
// meanwhile it is left unregistered, and the error says so.
func (h *Hotkey) Resume() error {
	if !h.paused {
		return nil
	}
	h.paused = false
	if h.current == "" {
		return nil
	}
	if err := h.reg.Register(h.current, h.fn); err != nil {
		acc := h.current
		h.current = ""
		return fmt.Errorf("hotkey %s: %w", acc, err)
	}
	return nil
}

func (h *Hotkey) unregister() {
	if h.current != "" && !h.paused {
		h.reg.Unregister(h.current)
	}
}

// Equal reports whether two accelerators name the same keys, in any case
// and order of modifiers: "Shift+Alt+space" is "Alt+Shift+Space".
func Equal(a, b string) bool {
	return normalize(a) == normalize(b)
}

// modifierOrder is the order normalize writes modifiers in.
var modifierOrder = []string{"cmdorctrl", "cmd", "super", "meta", "win", "ctrl", "alt", "shift"}

// modifierAliases are other names of the modifiers.
var modifierAliases = map[string]string{
	"command": "cmd", "control": "ctrl", "option": "alt", "commandorcontrol": "cmdorctrl",
}

func normalize(acc string) string {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(acc)), "+")
	key, mods := parts[len(parts)-1], parts[:len(parts)-1]
	for i, m := range mods {
		if alias, ok := modifierAliases[m]; ok {
			mods[i] = alias
		}
	}
	slices.SortStableFunc(mods, func(a, b string) int {
		ia, ib := slices.Index(modifierOrder, a), slices.Index(modifierOrder, b)
		if ia < 0 {
			ia = len(modifierOrder) // unknown ones last, as written
		}
		if ib < 0 {
			ib = len(modifierOrder)
		}
		return ia - ib
	})
	return strings.Join(append(mods, key), "+")
}
