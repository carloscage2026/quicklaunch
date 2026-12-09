package prefs

import (
	"log/slog"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/internal/settings"
	"github.com/carloscage2026/quicklaunch/internal/views/theme"
	"github.com/carloscage2026/quicklaunch/locales"
)

// WelcomeDeps are what the welcome window needs from the rest of the app.
type WelcomeDeps struct {
	Settings *settings.Store
	Hotkey   Hotkey
	// HotkeyChanged is told the shortcut registered after the user set
	// one, "" for none.
	HotkeyChanged func(acc string)
	// GuideFullDiskAccess opens System Settings for the user to give the
	// app Full Disk Access, off the main thread, and calls done on the
	// main thread with whether the app has it then.
	GuideFullDiskAccess func(done func(granted bool))
	// Done is told the user is done with the window, which closes it.
	Done func()
	// GOOS is the system the window is for: only macOS protects folders.
	GOOS string
}

// Welcome is the window of the first launch: what opens the panel, with
// the hotkey to change, and on macOS how the app reads the folders the
// system protects. Its methods run on the main thread.
type Welcome struct {
	deps WelcomeDeps
	// FullDisk is whether the app has Full Disk Access, which the app
	// tells.
	FullDisk *ui.Signal[bool]
	hk       *hotkeyField
	access   *access
	ctx      *ui.Context
}

// NewWelcome returns the welcome window's state.
func NewWelcome(deps WelcomeDeps) *Welcome {
	w := &Welcome{deps: deps, FullDisk: ui.NewSignal(false)}
	w.hk = newHotkeyField(deps.Hotkey, w.update, deps.HotkeyChanged)
	w.access = newAccess(deps.Settings, w.update, deps.GuideFullDiskAccess, w.FullDisk)
	return w
}

var (
	welcomePane  = s.Of(s.Width(s.Fill), s.Padding(28, 32), s.Gap(20))
	welcomeTitle = s.Of(s.FontSize(22), s.FontWeight(s.Bold))
)

// View makes the welcome window's content. It runs once, as the window is
// made.
func (w *Welcome) View() {
	w.ctx = ui.Current()
	ui.ScrollView().Style(theme.Fill).Children(func() {
		ui.Column().Style(welcomePane).Children(func() {
			ui.Text(locales.WelcomeTitle).Style(welcomeTitle)
			ui.Column().Style(section).Children(func() {
				ui.Text(func() string { return locales.WelcomeHotkey(w.deps.GOOS) }).Style(s.Width(s.Fill))
				w.hk.view()
			})
			if w.deps.GOOS == "darwin" {
				w.access.view()
			}
			ui.Row().Style(buttons, s.Justify(s.End), s.Width(s.Fill)).Children(func() {
				ui.PrimaryButton(locales.WelcomeDone).OnClick(w.deps.Done)
			})
		})
	})
}

// update changes the settings and saves them, saying why when that
// failed.
func (w *Welcome) update(fn func(*settings.Settings)) {
	if err := w.deps.Settings.Update(fn); err != nil {
		slog.Error("saving the settings failed", "err", err)
		w.ctx.Toast(locales.ToastActionFailed(err.Error()))
	}
}
