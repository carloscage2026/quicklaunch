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
	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/internal/actions"
	"github.com/carloscage2026/quicklaunch/internal/hotkey"
	"github.com/carloscage2026/quicklaunch/internal/index"
	"github.com/carloscage2026/quicklaunch/internal/permissions"
	"github.com/carloscage2026/quicklaunch/internal/search"
	"github.com/carloscage2026/quicklaunch/internal/search/apps"
	"github.com/carloscage2026/quicklaunch/internal/search/files"
	"github.com/carloscage2026/quicklaunch/internal/system"
	"github.com/carloscage2026/quicklaunch/internal/views/icons"
	"github.com/carloscage2026/quicklaunch/internal/views/panel"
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
	logs    io.Closer
	shell   system.Shell
	actions actions.Runner

	apps   *apps.Provider
	index  *index.Index
	engine *search.Engine
	icons  *icons.Cache
	hotkey *hotkey.Hotkey
	perms  permissions.Checker
	home   string

	// indexPosted is set while a change of the index waits for the main
	// thread, so a scan's progress posts one update at a time. The rest
	// is read and written on the main thread: lastIndexGen is the index's
	// change count the panel last searched at.
	indexPosted  atomic.Bool
	lastIndexGen uint64
	// roots are the roots the index was last given; rootsBusy is set while
	// a goroutine looks for them.
	roots     []string
	rootsBusy bool
	// stop ends the app's goroutines, as it quits.
	stop context.CancelFunc

	panel    *panel.Panel
	panelWin *mygo.Window
	tray     *mygo.Tray

	// listingApps is set while a goroutine lists the installed apps.
	listingApps bool
	// quitting is set while the app quits, when the panel closes rather
	// than hides.
	quitting bool
}

// New sets up logging and the lifecycle listeners. Call it before
// mygo.App.Run, and Ready once the app is ready.
func New() (*App, error) {
	shell := system.Desktop{}
	a := &App{shell: shell, actions: actions.Runner{Shell: shell, GOOS: runtime.GOOS}, perms: permissions.System{}}
	dir, err := mygo.App.Path(mygo.PathLogs)
	if err != nil {
		return nil, err
	}
	if a.logs, err = setupLogging(dir, mygo.IsDev()); err != nil {
		return nil, err
	}
	slog.Info("starting", "version", mygo.App.Version(), "dev", mygo.IsDev(), "os", runtime.GOOS)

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
	})
	a.engine = search.NewEngine(search.DefaultLimit, a.apps, files.New(a.index, a.home))
	a.icons = icons.New(a.shell, theme.IconSize, maxScale)
	a.panel = panel.New(panel.Deps{
		Search:  a.engine.Search,
		Open:    a.actions.Open,
		Act:     a.act,
		Changed: a.index.Hint,
		Hide:    a.HidePanel,
		Icon:    a.icons.For,
		GOOS:    runtime.GOOS,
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
	acc, err := a.hotkey.RegisterFirst(hotkey.Defaults(runtime.GOOS))
	if err != nil {
		slog.Error("no global hotkey", "err", err)
	}
	a.panel.Hotkey.Set(acc)

	if err := a.setUpTray(); err != nil {
		slog.Error("no tray icon", "err", err)
	}
	a.listApps()
	var ctx context.Context
	ctx, a.stop = context.WithCancel(context.Background())
	a.configureIndex()
	go a.watchVolumes(ctx)
	if !mygo.App.WasOpenedAtLogin() {
		a.ShowPanel() // started by the user: show what it does
	}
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
	if runtime.GOOS == "windows" {
		a.configureIndex() // a drive may have come or gone since: Windows tells no watch
	}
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

// configureIndex finds the roots and gives them to the index, on a
// goroutine: finding the volumes of macOS asks the file system of each. It
// runs as the app starts and whenever drives may have come or gone; the
// index does nothing when the roots are the same.
func (a *App) configureIndex() {
	if a.rootsBusy {
		return
	}
	a.rootsBusy = true
	go func() {
		roots := index.DefaultRoots(a.home)
		opts := indexOptions(runtime.GOOS, a.home, roots, a.perms.FullDiskAccess())
		a.index.Configure(opts)
		a.panelWin.Update(func() {
			a.rootsBusy = false
			if !slices.Equal(roots, a.roots) {
				a.roots = roots
				slog.Info("indexing", "roots", len(opts.Roots), "closed", len(opts.Closed))
			}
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
		if st.Scanning {
			a.panel.Indexing.Set(int(st.Found))
		} else {
			a.panel.Indexing.Set(-1)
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

// updateTrayMenu makes the tray's menu again, as the hotkey it shows
// changes.
func (a *App) updateTrayMenu() {
	if a.tray == nil {
		return
	}
	a.tray.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Label: locales.TrayOpen(), Accelerator: a.hotkey.Current(), Click: func(*mygo.MenuItem, *mygo.Window) { a.ShowPanel() }},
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
