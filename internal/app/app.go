// Package app assembles Quicklaunch: its lifecycle, tray icon, windows and
// the services they share. main only takes the single instance lock and
// hands the rest to it.
package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/internal/actions"
	"github.com/carloscage2026/quicklaunch/internal/calc"
	"github.com/carloscage2026/quicklaunch/internal/history"
	"github.com/carloscage2026/quicklaunch/internal/hotkey"
	"github.com/carloscage2026/quicklaunch/internal/index"
	"github.com/carloscage2026/quicklaunch/internal/ntfs"
	"github.com/carloscage2026/quicklaunch/internal/permissions"
	"github.com/carloscage2026/quicklaunch/internal/search"
	"github.com/carloscage2026/quicklaunch/internal/search/apps"
	"github.com/carloscage2026/quicklaunch/internal/search/files"
	"github.com/carloscage2026/quicklaunch/internal/search/keywords"
	"github.com/carloscage2026/quicklaunch/internal/settings"
	"github.com/carloscage2026/quicklaunch/internal/system"
	"github.com/carloscage2026/quicklaunch/internal/update"
	"github.com/carloscage2026/quicklaunch/internal/views/icons"
	"github.com/carloscage2026/quicklaunch/internal/views/panel"
	"github.com/carloscage2026/quicklaunch/internal/views/prefs"
	"github.com/carloscage2026/quicklaunch/internal/views/theme"
	"github.com/carloscage2026/quicklaunch/locales"
)

const (
	panelWidth  = 680
	panelHeight = 420
)

// App holds what lives as long as the process. Its methods run on the main
// thread, from the app's lifecycle callbacks, the tray, the hotkey and the
// windows.
type App struct {
	logs     io.Closer
	shell    system.Shell
	actions  actions.Runner
	settings *settings.Store
	history  *history.Store
	updates  update.Updater
	channel  *update.Channel

	apps     *apps.Provider
	keywords *keywords.Provider
	index    *index.Index
	engine   *search.Engine
	icons    *icons.Cache
	hotkey   *hotkey.Hotkey
	perms    permissions.Service
	home     string
	version  string // the app's, "" in development

	// indexPosted is set while a change of the index waits for the main
	// thread, so a scan's progress posts one update at a time. The rest
	// is read and written on the main thread: lastIndexGen is the index's
	// change count the panel last searched at.
	indexPosted  atomic.Bool
	lastIndexGen uint64
	// roots are the roots the index was last given; rootsBusy is set while
	// a goroutine looks for them. fullDisk is whether the app had Full
	// Disk Access then.
	roots     []string
	rootsBusy bool
	fullDisk  bool
	// ctx is done as the app quits, which stop does: it ends the app's
	// goroutines. stopGuide closes the Full Disk Access guide under way.
	ctx       context.Context
	stop      context.CancelFunc
	stopGuide context.CancelFunc

	panel    *panel.Panel
	panelWin *mygo.Window
	tray     *mygo.Tray
	// prefs and prefsWin are the settings window, made the first time it
	// opens; welcome and welcomeWin the window of the first launch, while
	// it shows.
	prefs      *prefs.Prefs
	prefsWin   *mygo.Window
	welcome    *prefs.Welcome
	welcomeWin *mygo.Window

	// listingApps is set while a goroutine lists the installed apps.
	listingApps bool
	// quitting is set while the app quits, when the panel closes rather
	// than hides.
	quitting bool
}

// New sets up logging, the updates and the lifecycle listeners. Call it
// before mygo.App.Run, and Ready once the app is ready.
func New() (*App, error) {
	// The update window, which checks in the background 10 seconds after
	// the app is ready, then daily.
	mygo.Use(updater.Plugin)
	shell := system.Desktop{}
	a := &App{shell: shell, actions: actions.Runner{Shell: shell, GOOS: runtime.GOOS}, perms: permissions.System{},
		updates: update.System{}}
	dir, err := mygo.App.Path(mygo.PathLogs)
	if err != nil {
		return nil, err
	}
	if a.logs, err = setupLogging(dir, mygo.IsDev()); err != nil {
		return nil, err
	}
	a.version = mygo.App.Version()
	slog.Info("starting", "version", a.version, "dev", mygo.IsDev(), "os", runtime.GOOS)
	data, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return nil, err
	}
	if a.settings, err = settings.Open(filepath.Join(data, "settings.json"), time.Now); err != nil {
		return nil, err
	}
	a.noteVersion()
	a.channel = update.New(a.updates, a.settings.Get().Beta) // before the first check
	a.actions.TerminalApp = a.settings.Get().TerminalApp
	if a.history, err = history.Open(filepath.Join(data, "history.json"), time.Now); err != nil {
		return nil, err
	}
	mygo.App.OnLocaleChanged(func(string) { a.localeChanged() })

	mygo.App.OnSecondInstance(func([]string, string) { a.ShowPanel() })
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { a.quitting = true })
	mygo.App.OnQuitCanceled(func() { a.quitting = false })
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		if a.tray != nil {
			a.tray.Destroy()
		}
		if a.stop != nil {
			a.stop()
		}
		if a.index != nil {
			a.index.Close() // writes the snapshot
		}
		a.history.Close() // writes what changed
	})
	return a, nil
}

// Ready makes the panel, registers the hotkey and adds the tray icon.
func (a *App) Ready() {
	a.home, _ = os.UserHomeDir() // "" only shortens fewer paths and indexes no home
	a.apps = apps.New(runtime.GOOS, a.home)
	cache, err := mygo.App.Path(mygo.PathCache)
	if err != nil {
		slog.Warn("no cache folder, the index is not kept", "err", err)
	}
	a.index = index.New(index.Config{
		GOOS:         runtime.GOOS,
		OnChange:     a.indexChanged,
		Watcher:      system.HintWatcher{},
		SnapshotPath: snapshotPath(cache),
		Debounce:     2 * time.Second,
		DeepEvery:    10 * time.Minute,
		SaveEvery:    5 * time.Minute,
		Reconcile:    6 * time.Hour,
		Volumes:      ntfs.NewProvider(),
	})
	// The keywords first, which take a query starting with one for
	// themselves, and the calculator. Then the history: what the user
	// opened shows even where the file index keeps only its best matches,
	// and a result found twice keeps the first provider's form (an app
	// stays an app).
	a.keywords = keywords.New(a.settings.Get().Commands)
	a.actions.Commands = a.keywords.Commands
	a.engine = search.NewEngine(search.DefaultLimit, a.keywords, calc.Provider{}, a.history, a.apps, files.New(a.index, a.home))
	a.engine.SetUsage(a.history)
	a.engine.SetEmpty(a.suggestions)
	a.icons = icons.New(a.shell, theme.IconSize, maxScale)
	// Open calls the runner as it is then, which the method value
	// a.actions.Open would copy as it is now.
	a.panel = panel.New(panel.Deps{
		Search:         a.engine.Search,
		Open:           func(r search.Result) error { return a.actions.Open(r) },
		Act:            a.act,
		Changed:        a.index.Hint,
		Used:           a.history.Used,
		ToggleFavorite: a.history.ToggleFavorite,
		Hide:           a.HidePanel,
		OpenSettings:   a.OpenSettings,
		AllowAccess:    a.allowAccess,
		Icon:           a.icons.For,
		GOOS:           runtime.GOOS,
	})
	a.panelWin = mygo.NewWindow(mygo.WindowOptions{
		Title:         "Quicklaunch",
		Panel:         true,
		Hidden:        true,
		Frameless:     true,
		Transparent:   true,
		Vibrancy:      mygo.VibrancyGlass,
		CornerRadius:  16,
		Width:         panelWidth,
		Height:        panelHeight,
		DisableResize: true,
		Content:       ui.View(a.panel.View),
	})
	// Hide rather than close, on Cmd-W or Alt-F4, so the panel shows again
	// at once, as it was. Quitting closes it: a panel kept open then would
	// cancel the quit.
	a.panelWin.OnClose(func(e *mygo.CloseEvent) {
		if a.quitting {
			return
		}
		e.PreventDefault()
		a.HidePanel()
	})
	a.panelWin.OnBlur(a.HidePanel) // the user went elsewhere

	a.hotkey = hotkey.New(mygo.GlobalShortcut, a.TogglePanel)
	a.registerHotkey()
	a.settings.OnChange(a.settingsChanged)
	// The panel and the settings change the history on the main thread,
	// where this runs.
	a.history.OnChange(func() {
		a.panel.Refresh()
		if a.prefs != nil {
			a.prefs.RefreshHistory()
		}
	})

	if err := a.setUpTray(); err != nil {
		slog.Error("no tray icon", "err", err)
	}
	a.listApps()
	a.ctx, a.stop = context.WithCancel(context.Background())
	a.configureIndex()
	go a.watchVolumes(a.ctx)
	switch {
	case !a.settings.Get().Onboarded:
		a.showWelcome()
	case !mygo.App.WasOpenedAtLogin():
		a.ShowPanel() // started by the user: show what it does
	}
}

// showWelcome shows the window of the first launch. Closed, by its button
// or as any window, it shows no more, and the panel shows.
func (a *App) showWelcome() {
	a.welcome = prefs.NewWelcome(prefs.WelcomeDeps{
		Settings:            a.settings,
		Hotkey:              a.hotkey,
		HotkeyChanged:       a.hotkeyChanged,
		GuideFullDiskAccess: a.guideFullDiskAccess,
		Done:                func() { a.welcomeWin.Close() },
		GOOS:                runtime.GOOS,
	})
	a.welcome.FullDisk.Set(a.fullDisk)
	height := 300
	if runtime.GOOS == "darwin" {
		height = 520 // with the choice of access
	}
	a.welcomeWin = mygo.NewWindow(mygo.WindowOptions{
		Title:     locales.WelcomeTitle(),
		Width:     560,
		Height:    height,
		MinWidth:  480,
		MinHeight: 280,
		Hidden:    true,
		Content:   ui.View(a.welcome.View),
	})
	a.welcomeWin.OnClosed(func() {
		a.welcome, a.welcomeWin = nil, nil
		if a.quitting {
			return // not seen through: it shows again at the next launch
		}
		if err := a.settings.Update(func(v *settings.Settings) { v.Onboarded = true }); err != nil {
			slog.Error("saving the settings failed", "err", err)
		}
		a.ShowPanel()
	})
	a.welcomeWin.Show()
	a.welcomeWin.Focus()
	mygo.App.Focus() // an app without a Dock icon comes to the front for its window
}

// guideFullDiskAccess opens System Settings for the user to give the app
// Full Disk Access, with PermissionFlow's panel, on a goroutine: it waits
// for the user. done, when set, is told on the main thread whether the
// app has it then, and the index reads the protected folders at once when
// it does. A guide closes the one before.
func (a *App) guideFullDiskAccess(done func(granted bool)) {
	if a.stopGuide != nil {
		a.stopGuide()
	}
	ctx, stop := context.WithCancel(a.ctx)
	a.stopGuide = stop
	go func() {
		granted, err := a.perms.GuideFullDiskAccess(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Warn("the full disk access guide failed", "err", err)
		}
		a.panelWin.Update(func() {
			stop()
			a.configureIndex() // reads the access again, and opens the folders
			if done != nil {
				done(granted)
			}
		})
	}()
}

// allowAccess gives the app what the panel's banner says it lacks: it
// reads the folders it held after an update, or guides the user to give it
// Full Disk Access. The panel hides, for System Settings or the prompts of
// macOS.
func (a *App) allowAccess() {
	a.HidePanel()
	if a.panel.Banner.Peek() == panel.FoldersHeld {
		a.allowFolders()
		return
	}
	a.guideFullDiskAccess(nil)
}

// allowFolders has the index read the folders it held after an update
// (foldersHeld), now that the user is there for what macOS may ask: the
// version noted, they are held no more.
func (a *App) allowFolders() {
	if err := a.settings.Update(func(v *settings.Settings) { v.LastRunVersion = a.version }); err != nil {
		slog.Error("saving the settings failed", "err", err)
	}
}

// noteVersion notes the version running as the one that ran last, unless
// the update holds the protected folders (foldersHeld): allowFolders notes
// it once the user allows them. A user who has not finished the welcome
// window has nothing held.
func (a *App) noteVersion() {
	st := a.settings.Get()
	if st.LastRunVersion == a.version || st.Onboarded && foldersHeld(runtime.GOOS, st, a.version) {
		return
	}
	if err := a.settings.Update(func(v *settings.Settings) { v.LastRunVersion = a.version }); err != nil {
		slog.Error("saving the settings failed", "err", err)
	}
}

// accessChanged shows whether the app reads the folders macOS protects as
// the user chose where the app shows it: the panel's banner, the settings
// and the welcome.
func (a *App) accessChanged() {
	st := a.settings.Get()
	held := foldersHeld(runtime.GOOS, st, a.version) && !a.fullDisk
	banner := panel.NoBanner
	switch {
	case runtime.GOOS == "darwin" && st.Access == settings.AccessFull && !a.fullDisk:
		banner = panel.NoFullDisk
	case held:
		banner = panel.FoldersHeld
	}
	a.panel.Banner.Set(banner)
	if a.prefs != nil {
		a.prefs.FullDisk.Set(a.fullDisk)
		a.prefs.FoldersHeld.Set(held)
	}
	if a.welcome != nil {
		a.welcome.FullDisk.Set(a.fullDisk)
	}
}

// suggestions are what the panel shows while the query is empty: the
// favorites, then the results opened last.
func (a *App) suggestions() []search.Result {
	fav := a.history.Favorites()
	return append(fav, a.history.Recent(max(0, search.DefaultLimit-len(fav)))...)
}

// registerHotkey registers the hotkey the user chose, or the platform's
// defaults, the first free one, when they chose none or theirs is taken
// now: the panel must be reachable. One who turned it off has none.
func (a *App) registerHotkey() {
	switch acc := a.settings.Get().Hotkey; acc {
	case settings.HotkeyNone:
	case "":
		if _, err := a.hotkey.RegisterFirst(hotkey.Defaults(runtime.GOOS)); err != nil {
			slog.Error("no global hotkey", "err", err)
		}
	default:
		if err := a.hotkey.Set(acc); err != nil {
			slog.Warn("the chosen hotkey is taken, using a default", "err", err)
			if _, err := a.hotkey.RegisterFirst(hotkey.Defaults(runtime.GOOS)); err != nil {
				slog.Error("no global hotkey", "err", err)
			}
		}
	}
	a.panel.Hotkey.Set(a.hotkey.Current())
}

// settingsChanged applies what the user changed in the settings.
func (a *App) settingsChanged(s settings.Settings) {
	a.actions.TerminalApp = s.TerminalApp
	a.keywords.Set(s.Commands)
	a.channel.Set(s.Beta)
	a.configureIndex() // the index does nothing when what it covers is the same
}

// hotkeyChanged shows the hotkey the user set where the app shows it.
func (a *App) hotkeyChanged(acc string) {
	a.panel.Hotkey.Set(acc)
	a.updateTrayMenu()
}

// localeChanged says the app's texts that are not native UI, which follows
// the language itself, in the new language.
func (a *App) localeChanged() {
	a.updateTrayMenu()
	if a.tray != nil {
		a.tray.SetToolTip(locales.TrayTooltip())
	}
	if a.prefsWin != nil {
		a.prefsWin.SetTitle(locales.SettingsTitle())
	}
}

// OpenSettings shows the settings window, made the first time.
func (a *App) OpenSettings() {
	if a.panelWin == nil {
		return // not ready yet
	}
	a.HidePanel()
	if a.prefsWin == nil {
		a.prefs = prefs.New(prefs.Deps{
			Settings:       a.settings,
			Hotkey:         a.hotkey,
			HotkeyChanged:  a.hotkeyChanged,
			OpenAtLogin:    mygo.App.OpenAtLogin,
			SetOpenAtLogin: mygo.App.SetOpenAtLogin,
			Locale:         mygo.App.ChosenLocale,
			SetLocale:      mygo.App.SetLocale,
			Languages:      mygo.App.Languages(),
			PickFolder:     a.pickFolder,
			Rebuild:        a.index.Rebuild,
			History:        a.history,
			GOOS:           runtime.GOOS,

			GuideFullDiskAccess: a.guideFullDiskAccess,
			AllowFolders:        a.allowFolders,
			Updates:             a.updates,
			Version:             a.version,
			Dev:                 mygo.IsDev(),
		})
		a.prefs.DefaultRoots.Set(a.roots)
		a.prefs.FullDisk.Set(a.fullDisk)
		a.prefs.FoldersHeld.Set(a.panel.Banner.Peek() == panel.FoldersHeld)
		st := a.index.Status()
		a.prefs.Entries.Set(st.Entries)
		a.prefs.NTFS.Set(ntfsState(st.NTFS))
		a.prefsWin = mygo.NewWindow(mygo.WindowOptions{
			Title:     locales.SettingsTitle(),
			Width:     720,
			Height:    520,
			MinWidth:  560,
			MinHeight: 400,
			Hidden:    true,
			StateKey:  "settings",
			Content:   ui.View(a.prefs.View),
		})
		// Hidden rather than closed, so it opens again as it was; quitting
		// closes it.
		a.prefsWin.OnClose(func(e *mygo.CloseEvent) {
			if !a.quitting {
				e.PreventDefault()
				a.prefsWin.Hide()
			}
		})
	}
	a.prefs.Refresh()
	a.prefsWin.Show()
	a.prefsWin.Focus()
	mygo.App.Focus() // an app without a Dock icon comes to the front for its window
}

// pickFolder asks for a folder in a dialog over the settings window, off
// the main thread, which the dialog would block.
func (a *App) pickFolder(done func(path string)) {
	win := a.prefsWin
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Directory: true, CreateDirectories: true})
		if err != nil {
			slog.Warn("the folder dialog failed", "err", err)
		}
		path := ""
		if len(paths) > 0 {
			path = paths[0]
		}
		win.Update(func() { done(path) })
	}()
}

// act runs an action of the panel's on a result.
func (a *App) act(id actions.ID, r search.Result) error {
	switch id {
	case actions.Reveal:
		return a.actions.Reveal(r)
	case actions.Terminal:
		return a.actions.OpenTerminal(r)
	case actions.Trash:
		return a.actions.Trash(r)
	}
	return fmt.Errorf("app: no action %q", id)
}

// ShowPanel shows the panel on the display with the pointer, a third of
// the way down as Spotlight does, with an empty query.
func (a *App) ShowPanel() {
	if a.panelWin == nil {
		return // not ready yet
	}
	d := mygo.Screen.DisplayNearestPoint(mygo.Screen.CursorScreenPoint())
	w, h := a.panelWin.Size()
	a.panelWin.SetPosition(d.WorkArea.X+(d.WorkArea.Width-w)/2, d.WorkArea.Y+(d.WorkArea.Height-h)/3)
	a.panel.Reset()
	a.listApps() // apps may have come or gone since
	// Drives may have come or gone since, which Windows tells no watch,
	// and the user may have given or taken Full Disk Access.
	a.configureIndex()
	a.panelWin.Show()
	a.panelWin.Focus()
}

// HidePanel hides the panel, which gives the keyboard back to the app the
// user was in.
func (a *App) HidePanel() {
	if a.panelWin != nil {
		a.panelWin.Hide()
	}
}

// TogglePanel shows the panel, or hides it when it shows: what the hotkey
// does.
func (a *App) TogglePanel() {
	if a.panelWin != nil && a.panelWin.IsVisible() {
		a.HidePanel()
		return
	}
	a.ShowPanel()
}

// listApps lists the installed apps on a goroutine, as the app starts and
// each time the panel shows. A failure keeps the apps listed before.
func (a *App) listApps() {
	if a.listingApps {
		return
	}
	a.listingApps = true
	first := a.apps.Len() == 0
	if first {
		a.panel.Loading.Set(true)
	}
	go func() {
		list, err := a.shell.InstalledApps()
		if err != nil {
			slog.Warn("listing installed apps failed", "err", err)
		}
		if err == nil || len(list) > 0 {
			a.apps.Set(list)
		}
		a.panelWin.Update(func() {
			a.listingApps = false
			a.panel.Loading.Set(false)
			a.panel.Refresh()
			if first {
				slog.Info("installed apps listed", "count", a.apps.Len())
			}
		})
	}()
}

// configureIndex finds the roots and whether the app has Full Disk Access,
// and gives the index what it covers then, on a goroutine: finding the
// volumes of macOS asks the file system of each. It runs as the app starts,
// as the panel shows and the settings change, and whenever drives may have
// come or gone; the index does nothing when what it covers is the same.
func (a *App) configureIndex() {
	if a.rootsBusy {
		return
	}
	a.rootsBusy = true
	user := a.settings.Get()
	go func() {
		roots := index.DefaultRoots(a.home)
		fullDisk := a.perms.FullDiskAccess()
		opts := indexOptions(runtime.GOOS, a.home, roots, user, fullDisk, a.version)
		a.index.Configure(opts)
		a.panelWin.Update(func() {
			a.rootsBusy = false
			a.fullDisk = fullDisk
			a.accessChanged()
			if !slices.Equal(roots, a.roots) {
				a.roots = roots
				slog.Info("indexing", "roots", len(opts.Roots), "closed", len(opts.Closed))
			}
			if a.prefs != nil {
				a.prefs.DefaultRoots.Set(roots)
			}
			if now := a.settings.Get(); now.Index.Equal(user.Index) && now.Access == user.Access && now.LastRunVersion == user.LastRunVersion {
				return
			}
			a.configureIndex() // the settings changed while the roots were looked for
		})
	}()
}

// watchVolumes has the index follow the drives plugged in and out, which
// macOS mounts in /Volumes. Elsewhere it does nothing: Windows' drives are
// looked for again as the panel shows.
func (a *App) watchVolumes(ctx context.Context) {
	if runtime.GOOS != "darwin" {
		return
	}
	err := system.HintWatcher{}.Watch(ctx, "/Volumes", false, func(string) bool { return false }, func([]string) {
		a.panelWin.Update(a.configureIndex)
	})
	if err != nil && ctx.Err() == nil {
		slog.Warn("watching /Volumes failed, drives plugged in show at the next launch", "err", err)
	}
}

// snapshotPath is where the index keeps its snapshot, in the cache folder:
// "" without one, which keeps none.
func snapshotPath(cache string) string {
	if cache == "" {
		return ""
	}
	return filepath.Join(cache, "index-v1.bin")
}

// indexChanged runs on the index's goroutines as it changes: it has the
// main thread show the scan's progress, and search again once what can be
// searched changed.
func (a *App) indexChanged() {
	if a.panelWin == nil || !a.indexPosted.CompareAndSwap(false, true) {
		return // the update posted before reads the status as it runs
	}
	a.panelWin.Update(func() {
		a.indexPosted.Store(false)
		st := a.index.Status()
		found := -1
		if st.Scanning {
			found = int(st.Found)
		}
		a.panel.Indexing.Set(found)
		if a.prefs != nil {
			a.prefs.Indexing.Set(found)
			a.prefs.Entries.Set(st.Entries)
			a.prefs.NTFS.Set(ntfsState(st.NTFS))
		}
		if st.Gen != a.lastIndexGen {
			a.lastIndexGen = st.Gen
			a.panel.Refresh()
		}
	})
}

func (a *App) setUpTray() error {
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:             "main",
		Icon:           trayIconPNG(),
		IconIsTemplate: true,
		ToolTip:        locales.TrayTooltip(),
	})
	if err != nil {
		return err
	}
	a.tray = tray
	a.updateTrayMenu()
	return nil
}

// updateTrayMenu makes the tray's menu again, as the hotkey it shows or
// the language changes.
func (a *App) updateTrayMenu() {
	if a.tray == nil {
		return
	}
	a.tray.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Label: locales.TrayOpen(), Accelerator: a.hotkey.Current(), Click: func(*mygo.MenuItem, *mygo.Window) { a.ShowPanel() }},
		{Label: locales.TrayOpenSettings(), Accelerator: "CmdOrCtrl+,", Click: func(*mygo.MenuItem, *mygo.Window) { a.OpenSettings() }},
		updater.MenuItem(), // in the language the app shows: the menu is made again as it changes
		mygo.Separator(),
		{Role: mygo.RoleQuit},
	}))
}

// maxScale is the largest scale factor of the displays, at which icons are
// drawn so they are sharp on any of them.
func maxScale() float64 {
	scale := 1.0
	for _, d := range mygo.Screen.Displays() {
		scale = max(scale, d.ScaleFactor)
	}
	return scale
}

// Close flushes and closes the log file. Call it after mygo.App.Run
// returns.
func (a *App) Close() error {
	if a.logs == nil {
		return nil
	}
	err := a.logs.Close()
	a.logs = nil
	return err
}
