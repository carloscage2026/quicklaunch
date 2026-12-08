// Package app assembles Quicklaunch: its lifecycle, tray icon, windows and
// the services they share. main only takes the single instance lock and
// hands the rest to it.
package app

import (
	"io"
	"log/slog"
	"os"
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/internal/actions"
	"github.com/carloscage2026/quicklaunch/internal/hotkey"
	"github.com/carloscage2026/quicklaunch/internal/search"
	"github.com/carloscage2026/quicklaunch/internal/search/apps"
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
	engine *search.Engine
	icons  *icons.Cache
	hotkey *hotkey.Hotkey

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
	a := &App{shell: shell, actions: actions.Runner{Shell: shell}}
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
	})
	return a, nil
}

// Ready makes the panel, registers the hotkey and adds the tray icon.
func (a *App) Ready() {
	home, _ := os.UserHomeDir() // "" only shortens fewer paths
	a.apps = apps.New(runtime.GOOS, home)
	a.engine = search.NewEngine(search.DefaultLimit, a.apps)
	a.icons = icons.New(a.shell, theme.IconSize, maxScale)
	a.panel = panel.New(panel.Deps{
		Search: a.engine.Search,
		Open:   a.actions.Open,
		Hide:   a.HidePanel,
		Icon:   a.icons.For,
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
	if !mygo.App.WasOpenedAtLogin() {
		a.ShowPanel() // started by the user: show what it does
	}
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
