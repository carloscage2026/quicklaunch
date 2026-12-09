package prefs

import (
	"log/slog"

	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/internal/settings"
	"github.com/carloscage2026/quicklaunch/locales"
)

// hotkeyField records the global shortcut, on the General page and in the
// welcome window. It pauses the app's while the user records one, as the
// system would take the keys first, registers what they recorded, and
// saves it.
type hotkeyField struct {
	hotkey Hotkey
	update func(fn func(*settings.Settings))
	// changed is told the shortcut registered after the user set one, ""
	// for none.
	changed func(acc string)
	value   *ui.Signal[ui.KeyShortcut]
	// note says why the hotkey is not what the user recorded.
	note *ui.Signal[string]
}

func newHotkeyField(hotkey Hotkey, update func(fn func(*settings.Settings)), changed func(acc string)) *hotkeyField {
	return &hotkeyField{hotkey: hotkey, update: update, changed: changed,
		value: ui.NewSignal(parse(hotkey.Current())), note: ui.NewSignal("")}
}

func parse(acc string) ui.KeyShortcut {
	k, err := ui.ParseKeyShortcut(acc)
	if err != nil {
		return ui.KeyShortcut{}
	}
	return k
}

// refresh shows the shortcut registered, which the other window may have
// changed.
func (h *hotkeyField) refresh() { h.value.Set(parse(h.hotkey.Current())) }

func (h *hotkeyField) view() {
	ui.ShortcutRecorder(h.value).OnRecording(h.recording).Label(locales.SettingsHotkey())
	ui.Show(func() bool { return h.note.Get() != "" }, func() {
		ui.Text(h.note.Get).Style(warning)
	})
}

func (h *hotkeyField) recording(on bool) {
	if on {
		h.hotkey.Pause()
		return
	}
	before := h.hotkey.Current()
	if err := h.hotkey.Resume(); err != nil {
		slog.Warn("the hotkey was taken while it was recorded", "err", err)
	}
	acc := h.value.Peek().Accelerator()
	if err := h.hotkey.Set(acc); err != nil {
		slog.Warn("registering the recorded hotkey failed", "err", err)
		h.note.Set(locales.SettingsHotkeyTaken(h.value.Peek().String()))
		h.value.Set(parse(h.hotkey.Current()))
		return
	}
	h.note.Set("")
	if acc == "" {
		h.note.Set(locales.SettingsHotkeyNone())
	}
	saved := acc
	if saved == "" {
		saved = settings.HotkeyNone
	}
	h.update(func(v *settings.Settings) { v.Hotkey = saved })
	if acc != before && h.changed != nil {
		h.changed(acc)
	}
}
