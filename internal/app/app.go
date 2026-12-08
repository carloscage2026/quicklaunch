// Package app assembles Quicklaunch: its lifecycle, tray icon, windows and
// the services they share. main only takes the single instance lock and
// hands the rest to it.
package app

import (
	"io"
	"log/slog"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/carloscage2026/quicklaunch/internal/views/panel"
)

const (
	panelWidth  = 680
	panelHeight = 420
)

// App holds what lives as long as the process. Its methods run on the main
// thread, from the app's lifecycle callbacks, the tray and the windows.
type App struct {
	logs  io.Closer
	tray  *mygo.Tray
	panel *mygo.Window
	// quitting is set while the app quits, when the panel closes rather
	// than hides.
	quitting bool
}

// New sets up logging and the lifecycle listeners. Call it before
// mygo.App.Run, and Ready once the app is ready.
func New() (*App, error) {
	a := &App{}
	dir, err := mygo.App.Path(mygo.PathLogs)
	if err != nil {
		return nil, err
	}
	if a.logs, err = setupLogging(dir, mygo.IsDev()); err != nil {
		return nil, err
	}
	slog.Info("starting", "version", mygo.App.Version(), "dev", mygo.IsDev())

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

// Ready creates the tray icon and the hidden panel.
func (a *App) Ready() {
	a.panel = mygo.NewWindow(mygo.WindowOptions{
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
		Content:       ui.View(panel.View),
	})
	// Hide rather than close, on Escape, Cmd-W or Alt-F4, so the panel shows
	// again at once, as it was. Quitting closes it: a panel kept open then
	// would cancel the quit.
	a.panel.OnClose(func(e *mygo.CloseEvent) {
		if a.quitting {
			return
		}
		e.PreventDefault()
		a.panel.Hide()
	})
	a.panel.OnBlur(a.panel.Hide)

	if err := a.setUpTray(); err != nil {
		slog.Error("no tray icon", "err", err)
	}
}

// ShowPanel shows the panel on the display with the pointer, a third of
// the way down, as Spotlight does.
func (a *App) ShowPanel() {
	if a.panel == nil {
		return // not ready yet
	}
	d := mygo.Screen.DisplayNearestPoint(mygo.Screen.CursorScreenPoint())
	w, h := a.panel.Size()
	a.panel.SetPosition(d.WorkArea.X+(d.WorkArea.Width-w)/2, d.WorkArea.Y+(d.WorkArea.Height-h)/3)
	a.panel.Show()
	a.panel.Focus()
}

func (a *App) setUpTray() error {
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:             "main",
		Icon:           trayIconPNG(),
		IconIsTemplate: true,
		ToolTip:        "Quicklaunch",
	})
	if err != nil {
		return err
	}
	a.tray = tray
	tray.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleQuit},
	}))
	return nil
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
