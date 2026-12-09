// Package prefs is the settings window: the hotkey, login, language and
// terminal on its General page, and what the file index covers on its
// Search page. Each change is saved as it is made, and applies at once.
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
	"github.com/carloscage2026/quicklaunch/internal/views/theme"
	"github.com/carloscage2026/quicklaunch/locales"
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
}

// Prefs is the state of the settings window, in signals. Its methods run
// on the main thread.
type Prefs struct {
	deps Deps
	// Page is the page shown: "general" or "search".
	Page *ui.Signal[string]
	// DefaultRoots are the locations the index covers by default, which
	// the app finds on a goroutine, and Status what the index has.
	DefaultRoots *ui.Signal[[]string]
	Entries      *ui.Signal[int]
	Indexing     *ui.Signal[int] // what a scan found so far, -1 while none runs
	// Favorites and Remembered are the history's, which RefreshHistory
	// reads again as it changes.
	Favorites  *ui.Signal[[]search.Result]
	Remembered *ui.Signal[int]

	settings *ui.Signal[settings.Settings]
	hotkey   *ui.Signal[ui.KeyShortcut]
	// hotkeyNote says why the hotkey is not what the user recorded.
	hotkeyNote *ui.Signal[string]
	login      *ui.Signal[bool]
	lang       *ui.Signal[string]
	terminal   *ui.Signal[string]
	hidden     *ui.Signal[bool]
	form       *form
	ctx        *ui.Context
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
		Favorites:    ui.NewSignalFunc(deps.History.Favorites(), slices.Equal[[]search.Result]),
		Remembered:   ui.NewSignal(deps.History.Count()),
		settings:     ui.NewSignalFunc(cur, settings.Settings.Equal),
		hotkey:       ui.NewSignal(parse(deps.Hotkey.Current())),
		hotkeyNote:   ui.NewSignal(""),
		login:        ui.NewSignal(deps.OpenAtLogin()),
		lang:         ui.NewSignal(deps.Locale()),
		terminal:     ui.NewSignal(cur.TerminalApp),
		hidden:       ui.NewSignal(cur.Index.Hidden),
		form:         newForm(),
	}
	deps.Settings.OnChange(func(v settings.Settings) { p.settings.Set(v) })
	return p
}

func parse(acc string) ui.KeyShortcut {
	k, err := ui.ParseKeyShortcut(acc)
	if err != nil {
		return ui.KeyShortcut{}
	}
	return k
}

// Refresh reads again what may have changed outside the window: the
// hotkey and starting at login, as the window shows.
func (p *Prefs) Refresh() {
	p.hotkey.Set(parse(p.deps.Hotkey.Current()))
	p.login.Set(p.deps.OpenAtLogin())
	p.lang.Set(p.deps.Locale())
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
		ui.ShortcutRecorder(p.hotkey).OnRecording(p.recording).Label(locales.SettingsHotkey())
		ui.Show(func() bool { return p.hotkeyNote.Get() != "" }, func() {
			ui.Text(p.hotkeyNote.Get).Style(warning)
		})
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

// recording pauses the global hotkey while the user records one, as the
// system would take the keys first, and registers what they recorded.
func (p *Prefs) recording(on bool) {
	if on {
		p.deps.Hotkey.Pause()
		return
	}
	before := p.deps.Hotkey.Current()
	if err := p.deps.Hotkey.Resume(); err != nil {
		slog.Warn("the hotkey was taken while it was recorded", "err", err)
	}
	acc := p.hotkey.Peek().Accelerator()
	if err := p.deps.Hotkey.Set(acc); err != nil {
		slog.Warn("registering the recorded hotkey failed", "err", err)
		p.hotkeyNote.Set(locales.SettingsHotkeyTaken(p.hotkey.Peek().String()))
		p.hotkey.Set(parse(p.deps.Hotkey.Current()))
		return
	}
	p.hotkeyNote.Set("")
	if acc == "" {
		p.hotkeyNote.Set(locales.SettingsHotkeyNone())
	}
	saved := acc
	if saved == "" {
		saved = settings.HotkeyNone
	}
	p.update(func(v *settings.Settings) { v.Hotkey = saved })
	if acc != before && p.deps.HotkeyChanged != nil {
		p.deps.HotkeyChanged(acc)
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
