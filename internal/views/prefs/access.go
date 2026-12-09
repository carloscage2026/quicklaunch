package prefs

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/internal/settings"
	"github.com/carloscage2026/quicklaunch/locales"
)

// access is the choice of how the app reads the folders macOS protects,
// in the welcome window and on the Search page: with Full Disk Access,
// folder by folder as macOS asks, or not at all. The choice is saved as it
// is made.
type access struct {
	store  *settings.Store
	update func(fn func(*settings.Settings))
	// guide opens System Settings for Full Disk Access, and calls done on
	// the main thread with whether the app has it then.
	guide func(done func(granted bool))
	// fullDisk is whether the app has Full Disk Access, which the app
	// tells, and guiding is set while System Settings is open for it.
	fullDisk *ui.Signal[bool]
	guiding  *ui.Signal[bool]
	mode     *ui.Signal[settings.Access]
	// held, when set, is whether the app was updated and reads the
	// folders asked about each again once the user allows it, which
	// allowFolders does.
	held         *ui.Signal[bool]
	allowFolders func()
}

func newAccess(store *settings.Store, update func(fn func(*settings.Settings)), guide func(done func(granted bool)), fullDisk *ui.Signal[bool]) *access {
	return &access{store: store, update: update, guide: guide, fullDisk: fullDisk,
		guiding: ui.NewSignal(false), mode: ui.NewSignal(shownAccess(store.Get().Access))}
}

// shownAccess is the choice that shows for a: not reading the folders,
// until the user chooses.
func shownAccess(a settings.Access) settings.Access {
	if a == "" {
		return settings.AccessNone
	}
	return a
}

// refresh shows the choice saved, which the other window may have
// changed.
func (a *access) refresh() { a.mode.Set(shownAccess(a.store.Get().Access)) }

var (
	choiceNote = s.Of(note, s.Padding(0, 0, 6, 26)) // under its radio's label
	granted    = s.Of(s.FontSize(11), s.TextColor(s.Palette.Success), s.Width(s.Fill))
)

func (a *access) view() {
	ui.Column().Style(section).Children(func() {
		ui.Text(locales.AccessTitle).Style(heading)
		ui.Text(locales.AccessHint).Style(note)
		ui.RadioGroup(func() {
			ui.Radio(a.mode, settings.AccessFull, locales.AccessFull())
			ui.Text(locales.AccessFullHint).Style(choiceNote)
			ui.Radio(a.mode, settings.AccessFolders, locales.AccessFolders())
			ui.Text(locales.AccessFoldersHint).Style(choiceNote)
			ui.Radio(a.mode, settings.AccessNone, locales.AccessNone())
			ui.Text(locales.AccessNoneHint).Style(choiceNote)
		}).Label(locales.AccessTitle)
		ui.Show(func() bool { return a.mode.Get() == settings.AccessFull }, func() {
			ui.Show(a.fullDisk, func() {
				ui.Text(locales.AccessGranted).Style(granted)
			}, func() {
				ui.Row().Style(buttons).Children(func() {
					ui.Button(locales.AccessOpenSettings).Disabled(a.guiding).OnClick(a.startGuide)
				})
				ui.Show(a.guiding, func() {
					ui.Text(locales.AccessWaiting).Style(note)
				})
			})
		})
		if a.held != nil {
			ui.Show(func() bool { return a.mode.Get() == settings.AccessFolders && a.held.Get() }, func() {
				ui.Text(locales.AccessFoldersHeld).Style(note)
				ui.Row().Style(buttons).Children(func() {
					ui.Button(locales.AccessAllowFolders).OnClick(a.allowFolders)
				})
			})
		}
	})
	ui.Watch(a.mode.Get, func(m, _ settings.Access) {
		if m != shownAccess(a.store.Get().Access) {
			a.update(func(v *settings.Settings) { v.Access = m })
		}
	})
}

// startGuide opens System Settings for Full Disk Access, one guide at a
// time.
func (a *access) startGuide() {
	if a.guiding.Peek() {
		return
	}
	a.guiding.Set(true)
	a.guide(func(granted bool) {
		a.guiding.Set(false)
		a.fullDisk.Set(granted)
	})
}
