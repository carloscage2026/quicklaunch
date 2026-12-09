// Package permissions tells what macOS lets the app read. Folders such as
// Desktop, Documents and Downloads, and external drives, are kept from apps
// until the user allows them: reading one before then shows the user a
// prompt, which a scan in the background must not do. With Full Disk
// Access the app reads them all without asking. Other systems keep nothing
// from the app.
package permissions

import (
	"context"
	"path"

	"github.com/egoist/mygo/plugins/permissionflow"
)

// Checker reports what the system lets the app read.
type Checker interface {
	// FullDiskAccess reports whether the app may read every folder of the
	// user without asking, which is true where the system keeps none.
	FullDiskAccess() bool
}

// Service is a Checker that also guides the user to give the app Full
// Disk Access. Its methods are safe from any goroutine.
type Service interface {
	Checker
	// GuideFullDiskAccess opens System Settings where the user gives the
	// app Full Disk Access, with a panel showing the app to drag into its
	// list, and waits until the app has it, the user closes the panel or
	// System Settings, or ctx is done. It reports whether the app has it
	// then. It waits for the user: never call it on the main thread.
	GuideFullDiskAccess(ctx context.Context) (bool, error)
}

// System is the Service of the running app, through PermissionFlow.
type System struct{}

// FullDiskAccess reports whether the app has Full Disk Access. macOS
// tells by whether the app can read a file only that permission opens; it
// shows no prompt.
func (System) FullDiskAccess() bool { return permissionflow.Allowed(permissionflow.FullDiskAccess) }

// GuideFullDiskAccess guides the user through PermissionFlow's panel.
func (System) GuideFullDiskAccess(ctx context.Context) (bool, error) {
	st, err := permissionflow.Guide(ctx, permissionflow.FullDiskAccess, permissionflow.GuideOptions{})
	return st == permissionflow.Granted, err
}

// Protected returns the folders of home that macOS keeps from apps until
// the user allows each, on goos: Desktop, Documents and Downloads. They are
// none elsewhere.
func Protected(goos, home string) []string {
	if goos != "darwin" || home == "" {
		return nil
	}
	// macOS's paths have slashes, whatever system builds them.
	return []string{path.Join(home, "Desktop"), path.Join(home, "Documents"), path.Join(home, "Downloads")}
}
