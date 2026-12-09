// Package prefs is the settings window: the hotkey, login, language and
// terminal on its General page, what the file index covers on its Search
// page, the keywords, the history, the updates and their channel, and what
// the app is. Each change is saved as it is made, and applies at once.
// The welcome window of the first launch is here too: it shares the
// hotkey's field and, on macOS, the choice of how the app reads the
// folders the system protects.
package prefs

import (
	"log/slog"
	"slices"
	"time"

	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/internal/search"
	"github.com/carloscage2026/quicklaunch/internal/settings"
	"github.com/carloscage2026/quicklaunch/internal/update"
	"github.com/carloscage2026/quicklaunch/internal/views/theme"
	"github.com/carloscage2026/quicklaunch/locales"
)

// NTFSState is how the app reads the drives, for the line under the switch
// that lets it ask for administrator rights on Windows: it is what the index
// says, as the window need not know the index.
type NTFSState uint8

const (
	// NTFSNone has nothing to say: the drives are read folder by folder, as
	// the switch being off, or a drive that is not NTFS, makes them.
	NTFSNone NTFSState = iota
	// NTFSOn is the state when drives are read from their file tables.
	NTFSOn
	// NTFSDeclined is the state when the user said No to the prompt.
	NTFSDeclined
	// NTFSStandardUser is the state when the account cannot give the rights.
	NTFSStandardUser
	// NTFSNoJournal is the state when a drive has no change journal.
	NTFSNoJournal
	// NTFSLost is the state when the helper that has the rights stopped.
	NTFSLost
)

// Hotkey is the app's global shortcut, as hotkey.Hotkey keeps it.
type Hotkey interface {
	// Current returns the registered shortcut, "" for none.
	Current() string
	// Set registers acc in place of the current one, which it keeps when
	// acc is taken; "" registers none.
	Set(acc string) error
	// Pause and Resume let the user record the shortcut the app has.
	Pause()
	Resume() error
}

// History is what the panel remembers, as history.Store keeps it.
type History interface {
	Favorites() []search.Result
	RemoveFavorite(id string)
	Count() int
	Clear()
}

// Deps are what the settings window needs from the rest of the app.
type Deps struct {
	Settings *settings.Store
	Hotkey   Hotkey
	// HotkeyChanged is told the shortcut registered after the user set
	// one, "" for none: the panel and the tray show it.
	HotkeyChanged func(acc string)
	// OpenAtLogin and SetOpenAtLogin read and change whether the app
	// starts as the user logs in.
	OpenAtLogin    func() bool
	SetOpenAtLogin func(open bool) error
	// Locale is the language the user chose, "" for the system's, and
	// SetLocale changes it; Languages are those the app speaks.
	Locale    func() string
	SetLocale func(tag string)
	Languages []string
	// PickFolder asks the user for a folder, off the main thread, and
	// calls done on it with the path, "" when they canceled.
	PickFolder func(done func(path string))
	// Rebuild scans every location of the index again.
	Rebuild func()
	// History is what the user opened and kept.
	History History
	// GOOS is the system the settings are for.
	GOOS string
	// GuideFullDiskAccess opens System Settings for the user to give the
	// app Full Disk Access, off the main thread, and calls done on the
	// main thread with whether the app has it then.
	GuideFullDiskAccess func(done func(granted bool))
	// AllowFolders lets the app read the folders it asks macOS about
	// again, which it holds after an update (FoldersHeld).
	AllowFolders func()
	// Updates checks for updates and installs them. Version is the app's,
	// and Dev is set in a development build, which does not update.
	Updates update.Updater
	Version string
	Dev     bool
}

// Prefs is the state of the settings window, in signals. Its methods run
// on the main thread.
type Prefs struct {
	deps Deps
	// Page is the page shown: "general", "search", "keywords", "history",
	// "updates" or "about".
	Page *ui.Signal[string]
	// DefaultRoots are the locations the index covers by default, which
	// the app finds on a goroutine, and Status what the index has.
	DefaultRoots *ui.Signal[[]string]
	Entries      *ui.Signal[int]
	Indexing     *ui.Signal[int] // what a scan found so far, -1 while none runs
	// NTFS is how the drives are read, which the app tells.
	NTFS *ui.Signal[NTFSState]
	// Favorites and Remembered are the history's, which RefreshHistory
	// reads again as it changes.
	Favorites  *ui.Signal[[]search.Result]
	Remembered *ui.Signal[int]
	// FullDisk is whether the app has Full Disk Access, and FoldersHeld
	// whether it holds the folders it asks macOS about after an update,
	// which the app tells.
	FullDisk    *ui.Signal[bool]
	FoldersHeld *ui.Signal[bool]

	settings *ui.Signal[settings.Settings]
	hk       *hotkeyField
	access   *access
	login    *ui.Signal[bool]
	lang     *ui.Signal[string]
	terminal *ui.Signal[string]
	hidden   *ui.Signal[bool]
	ntfs     *ui.Signal[bool]
	form     *form
	up       *updates
	ctx      *ui.Context
}

// New returns the settings window's state, read from the settings and the
// app as they are.
func New(deps Deps) *Prefs {
	cur := deps.Settings.Get()
	p := &Prefs{
		deps:         deps,
		Page:         ui.NewSignal("general"),
		DefaultRoots: ui.NewSignalFunc[[]string](nil, slices.Equal),
		Entries:      ui.NewSignal(0),
		Indexing:     ui.NewSignal(-1),
		NTFS:         ui.NewSignal(NTFSNone),
		Favorites:    ui.NewSignalFunc(deps.History.Favorites(), slices.Equal[[]search.Result]),
		Remembered:   ui.NewSignal(deps.History.Count()),
		FullDisk:     ui.NewSignal(false),
		FoldersHeld:  ui.NewSignal(false),
		settings:     ui.NewSignalFunc(cur, settings.Settings.Equal),
		login:        ui.NewSignal(deps.OpenAtLogin()),
		lang:         ui.NewSignal(deps.Locale()),
		terminal:     ui.NewSignal(cur.TerminalApp),
		hidden:       ui.NewSignal(cur.Index.Hidden),
		ntfs:         ui.NewSignal(cur.Index.NTFS),
		form:         newForm(),
		up:           newUpdates(deps.Updates, cur.Beta),
	}
	p.hk = newHotkeyField(deps.Hotkey, p.update, deps.HotkeyChanged)
	p.access = newAccess(deps.Settings, p.update, deps.GuideFullDiskAccess, p.FullDisk)
	p.access.held, p.access.allowFolders = p.FoldersHeld, deps.AllowFolders
	deps.Settings.OnChange(func(v settings.Settings) { p.settings.Set(v) })
	deps.Updates.OnChange(p.refreshUpdates) // as long as the app: the window is hidden, not closed
	return p
}

// Refresh reads again what may have changed outside the window: the
// hotkey, starting at login, the access and the updates, as the window
// shows.
func (p *Prefs) Refresh() {
	p.hk.refresh()
	p.access.refresh()
	p.login.Set(p.deps.OpenAtLogin())
	p.lang.Set(p.deps.Locale())
	p.refreshUpdates()
}

var (
	side     = s.Of(s.Width(170), s.Height(s.Fill), s.Padding(12, 8))
	pane     = s.Of(s.Grow(1), s.Height(s.Fill), s.Padding(20, 24), s.Gap(18))
	section  = s.Of(s.Gap(6), s.Width(s.Fill))
	heading  = s.Of(s.FontSize(13), s.FontWeight(s.Bold))
	note     = s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
	warning  = s.Of(s.FontSize(11), s.TextColor(s.Palette.Danger), s.Width(s.Fill))
	pathRow  = s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(4, 8), s.Radius(6), s.Background(s.Palette.Surface), s.Width(s.Fill))
	pathText = s.Of(s.Grow(1), s.SingleLine(true))
	buttons  = s.Of(s.Direction(s.Horizontal), s.Gap(8))
)

// View makes the settings window's content. It runs once, as the window
// is made.
func (p *Prefs) View() {
	p.ctx = ui.Current()
	ui.Row().Style(theme.Fill).Children(func() {
		ui.Sidebar(p.Page, func() {
			ui.SidebarItem("general", nil, locales.SettingsGeneral())
			ui.SidebarItem("search", nil, locales.SettingsSearch())
			ui.SidebarItem("keywords", nil, locales.SettingsKeywords())
			ui.SidebarItem("history", nil, locales.SettingsHistory())
			ui.SidebarItem("updates", nil, locales.SettingsUpdates())
			ui.SidebarItem("about", nil, locales.SettingsAbout())
		}).Label(locales.SettingsSectionsLabel).Style(side)
		ui.Divider()
		ui.ScrollView().Style(s.Grow(1), s.Height(s.Fill)).Children(func() {
			ui.Dynamic(func() {
				switch p.Page.Get() {
				case "search":
					ui.Column().Style(pane).Children(p.searchPage)
				case "keywords":
					ui.Column().Style(pane).Children(p.keywordsPage)
				case "history":
					ui.Column().Style(pane).Children(p.historyPage)
				case "updates":
					ui.Column().Style(pane).Children(p.updatesPage)
				case "about":
					ui.Column().Style(pane).Children(p.aboutPage)
				default:
					ui.Column().Style(pane).Children(p.generalPage)
				}
			})
		})
	})
}

// update changes the settings and saves them, saying why when that
// failed.
func (p *Prefs) update(fn func(*settings.Settings)) {
	if err := p.deps.Settings.Update(fn); err != nil {
		slog.Error("saving the settings failed", "err", err)
		p.ctx.Toast(locales.ToastActionFailed(err.Error()))
	}
}

func (p *Prefs) generalPage() {
	ui.Column().Style(section).Children(func() {
		ui.Text(locales.SettingsHotkey).Style(heading)
		p.hk.view()
		ui.Text(locales.SettingsHotkeyHint).Style(note)
	})
	ui.Column().Style(section).Children(func() {
		ui.Switch(p.login, locales.SettingsOpenAtLogin())
	})
	ui.Watch(p.login.Get, func(on, was bool) {
		if on == p.deps.OpenAtLogin() {
			return // as the app read it
		}
		if err := p.deps.SetOpenAtLogin(on); err != nil {
			slog.Warn("changing open at login failed", "err", err)
			p.ctx.Toast(locales.ToastActionFailed(err.Error()))
			p.login.Set(was)
		}
	})
	ui.Column().Style(section).Children(func() {
		ui.Text(locales.SettingsLanguage).Style(heading)
		ui.RadioGroup(func() {
			ui.Radio(p.lang, "", locales.SettingsLanguageSystem())
			for _, tag := range p.deps.Languages {
				ui.Radio(p.lang, tag, i18n.Autonym(tag))
			}
		}).Label(locales.SettingsLanguage)
	})
	ui.Watch(p.lang.Get, func(tag, _ string) {
		if tag != p.deps.Locale() {
			p.deps.SetLocale(tag)
		}
	})
	if p.deps.GOOS == "darwin" {
		ui.Column().Style(section).Children(func() {
			ui.Text(locales.SettingsTerminal).Style(heading)
			ui.TextInput(p.terminal).Placeholder("Terminal").Label(locales.SettingsTerminal).Style(s.Width(260))
			ui.Text(locales.SettingsTerminalHint).Style(note)
		})
		// Saved once the typing pauses, not at every key.
		var cancel func()
		ui.Watch(p.terminal.Get, func(name, _ string) {
			if cancel != nil {
				cancel()
			}
			cancel = p.ctx.After(500*time.Millisecond, func() {
				p.update(func(v *settings.Settings) { v.TerminalApp = name })
			})
		})
	}
}

// location is a row of the indexed locations.
type location struct {
	path string
	def  bool // a default location, else one the user added
}

// locations returns the folders the index covers: the default ones the
// user kept, then those they added.
func (p *Prefs) locations() []location {
	cur := p.settings.Get()
	var out []location
	for _, r := range p.DefaultRoots.Get() {
		if !slices.Contains(cur.Index.RemovedRoots, r) {
			out = append(out, location{path: r, def: true})
		}
	}
	for _, r := range cur.Index.Roots {
		if !slices.ContainsFunc(out, func(l location) bool { return l.path == r }) {
			out = append(out, location{path: r})
		}
	}
	return out
}

func (p *Prefs) searchPage() {
	if p.deps.GOOS == "darwin" {
		p.access.view()
	}
	ui.Column().Style(section).Children(func() {
		ui.Text(locales.SettingsLocations).Style(heading)
		ui.For(p.locations, func(l location) string { return l.path }, func(l location) {
			ui.Row().Style(pathRow).Children(func() {
				ui.Text(l.path).Style(pathText).TruncateMiddle()
				if l.def {
					ui.Text(locales.SettingsDefaultLocation).Style(theme.Tag)
				}
				ui.Button("✕").Label(func() string { return locales.SettingsRemove(l.path) }).OnClick(func() { p.removeLocation(l) })
			})
		})
		ui.Row().Style(buttons).Children(func() {
			ui.Button(locales.SettingsAddLocation).OnClick(func() {
				p.deps.PickFolder(func(path string) {
					if path == "" {
						return
					}
					p.update(func(v *settings.Settings) {
						v.Index.RemovedRoots = slices.DeleteFunc(v.Index.RemovedRoots, func(r string) bool { return r == path })
						if !slices.Contains(v.Index.Roots, path) && !slices.Contains(p.DefaultRoots.Peek(), path) {
							v.Index.Roots = append(v.Index.Roots, path)
						}
					})
				})
			})
		})
	})
	ui.Column().Style(section).Children(func() {
		ui.Text(locales.SettingsExcluded).Style(heading)
		ui.For(func() []string { return p.settings.Get().Index.Exclude }, func(path string) string { return path }, func(path string) {
			ui.Row().Style(pathRow).Children(func() {
				ui.Text(path).Style(pathText).TruncateMiddle()
				ui.Button("✕").Label(func() string { return locales.SettingsRemove(path) }).OnClick(func() {
					p.update(func(v *settings.Settings) {
						v.Index.Exclude = slices.DeleteFunc(v.Index.Exclude, func(e string) bool { return e == path })
					})
				})
			})
		})
		ui.Row().Style(buttons).Children(func() {
			ui.Button(locales.SettingsAddExcluded).OnClick(func() {
				p.deps.PickFolder(func(path string) {
					if path == "" {
						return
					}
					p.update(func(v *settings.Settings) {
						if !slices.Contains(v.Index.Exclude, path) {
							v.Index.Exclude = append(v.Index.Exclude, path)
						}
					})
				})
			})
		})
	})
	ui.Column().Style(section).Children(func() {
		ui.Switch(p.hidden, locales.SettingsHidden())
	})
	ui.Watch(p.hidden.Get, func(on, _ bool) {
		if on != p.deps.Settings.Get().Index.Hidden {
			p.update(func(v *settings.Settings) { v.Index.Hidden = on })
		}
	})
	if p.deps.GOOS == "windows" {
		ui.Column().Style(section).Children(func() {
			ui.Switch(p.ntfs, locales.SettingsNTFS())
			ui.Text(locales.SettingsNTFSHint).Style(note)
			ui.Show(func() bool { return p.NTFS.Get() != NTFSNone }, func() {
				ui.Text(func() string { return ntfsStatus(p.NTFS.Get()) }).Style(note, s.TextColor(s.Palette.Text))
			})
		})
		ui.Watch(p.ntfs.Get, func(on, _ bool) {
			if on != p.deps.Settings.Get().Index.NTFS {
				p.update(func(v *settings.Settings) { v.Index.NTFS = on })
			}
		})
	}
	ui.Column().Style(section).Children(func() {
		ui.Text(func() string {
			if n := p.Indexing.Get(); n >= 0 {
				return locales.PanelIndexing(n)
			}
			return locales.SettingsIndexStatus(p.Entries.Get())
		}).Style(note)
		ui.Row().Style(buttons).Children(func() {
			ui.Button(locales.SettingsRebuild).Disabled(func() bool { return p.Indexing.Get() >= 0 }).OnClick(p.deps.Rebuild)
		})
	})
}

// ntfsStatus returns what to tell the user of how the drives are read.
func ntfsStatus(st NTFSState) string {
	switch st {
	case NTFSOn:
		return locales.SettingsNTFSOn()
	case NTFSDeclined:
		return locales.SettingsNTFSDeclined()
	case NTFSStandardUser:
		return locales.SettingsNTFSStandardUser()
	case NTFSNoJournal:
		return locales.SettingsNTFSNoJournal()
	case NTFSLost:
		return locales.SettingsNTFSLost()
	}
	return ""
}

// RefreshHistory reads the history again, as it changed.
func (p *Prefs) RefreshHistory() {
	p.Favorites.Set(p.deps.History.Favorites())
	p.Remembered.Set(p.deps.History.Count())
}

func (p *Prefs) historyPage() {
	ui.Column().Style(section).Children(func() {
		ui.Text(locales.SettingsFavorites).Style(heading)
		ui.Show(func() bool { return len(p.Favorites.Get()) == 0 }, func() {
			ui.Text(func() string { return locales.SettingsNoFavorites(ui.ShortcutText(theme.Primary, ui.KeyD)) }).Style(note)
		})
		ui.For(p.Favorites, func(r search.Result) string { return r.ID }, func(r search.Result) {
			ui.Row().Style(pathRow).Children(func() {
				ui.Column().Style(s.Grow(1), s.Gap(1)).Children(func() {
					ui.Text(r.Title).Style(s.SingleLine(true))
					if r.Detail != "" {
						ui.Text(r.Detail).Style(note, s.SingleLine(true)).TruncateMiddle()
					}
				})
				ui.Button("✕").Label(func() string { return locales.SettingsRemove(r.Title) }).OnClick(func() {
					p.deps.History.RemoveFavorite(r.ID)
					p.RefreshHistory()
				})
			})
		})
	})
	ui.Column().Style(section).Children(func() {
		ui.Text(locales.SettingsRecent).Style(heading)
		ui.Text(func() string { return locales.SettingsHistoryCount(p.Remembered.Get()) }).Style(note)
		ui.Row().Style(buttons).Children(func() {
			ui.Button(locales.SettingsClearHistory).Disabled(func() bool { return p.Remembered.Get() == 0 }).OnClick(func() {
				p.deps.History.Clear()
				p.RefreshHistory()
				p.ctx.Toast(locales.ToastHistoryCleared())
			})
		})
	})
}

// removeLocation takes a folder out of the index: a default one is
// remembered as removed, one the user added is forgotten.
func (p *Prefs) removeLocation(l location) {
	p.update(func(v *settings.Settings) {
		if l.def {
			if !slices.Contains(v.Index.RemovedRoots, l.path) {
				v.Index.RemovedRoots = append(v.Index.RemovedRoots, l.path)
			}
			return
		}
		v.Index.Roots = slices.DeleteFunc(v.Index.Roots, func(r string) bool { return r == l.path })
	})
}
