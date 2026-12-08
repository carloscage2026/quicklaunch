// Package system is the app's boundary with the operating system: Shell is
// what the rest of the app asks of the desktop, Desktop does it through
// MyGo, and tests give fakes instead.
package system

import (
	"github.com/egoist/mygo"

	"github.com/carloscage2026/quicklaunch/internal/search/apps"
)

// Shell is what the app asks of the desktop shell. InstalledApps reads the
// disk and must not run on the main thread; FileIcon and TypeIcon draw on
// it, a few milliseconds each.
type Shell interface {
	InstalledApps() ([]apps.App, error)
	LaunchApp(app apps.App) error
	OpenPath(path string) error
	OpenExternal(url string) error
	ShowItemInFolder(path string)
	TrashItem(path string) error
	FileIcon(path string, size int) ([]byte, error)
	TypeIcon(ext string, size int) ([]byte, error)
}

// Desktop is the Shell of the running app, mygo.Shell's.
type Desktop struct{}

var _ Shell = Desktop{}

// InstalledApps lists the installed applications, sorted by name.
func (Desktop) InstalledApps() ([]apps.App, error) {
	installed, err := mygo.Shell.InstalledApps()
	out := make([]apps.App, 0, len(installed))
	for _, a := range installed {
		out = append(out, apps.App{Name: a.Name, ID: a.ID, Path: a.Path})
	}
	return out, err
}

// LaunchApp starts an app, or brings it to the front.
func (Desktop) LaunchApp(app apps.App) error {
	return mygo.Shell.LaunchApp(mygo.InstalledApp{Name: app.Name, ID: app.ID, Path: app.Path})
}

// OpenPath opens a file or a folder with its default app.
func (Desktop) OpenPath(path string) error { return mygo.Shell.OpenPath(path) }

// OpenExternal opens a URL with its default app, a web page in the browser.
func (Desktop) OpenExternal(url string) error { return mygo.Shell.OpenExternal(url) }

// ShowItemInFolder shows a file in Finder or Explorer.
func (Desktop) ShowItemInFolder(path string) { mygo.Shell.ShowItemInFolder(path) }

// TrashItem moves a file or a folder to the trash, and fails rather than
// delete it for good.
func (Desktop) TrashItem(path string) error { return mygo.Shell.TrashItem(path) }

// FileIcon draws the icon of a file, a folder or an app as a PNG of size
// pixels.
func (Desktop) FileIcon(path string, size int) ([]byte, error) {
	return mygo.Shell.FileIcon(path, size)
}

// TypeIcon draws the icon of the files with an extension as a PNG of size
// pixels.
func (Desktop) TypeIcon(ext string, size int) ([]byte, error) {
	return mygo.Shell.TypeIcon(ext, size)
}
