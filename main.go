// Quicklaunch finds and opens apps, files and folders from the keyboard, in
// the manner of Listary: a global hotkey shows a search panel over every
// app. It lives in the menu bar (the notification area on Windows), without
// a Dock icon or a taskbar button.
//
//	go tool mygo dev
package main

import (
	"log"
	"os"

	"github.com/egoist/mygo"

	"github.com/carloscage2026/quicklaunch/internal/app"
	"github.com/carloscage2026/quicklaunch/internal/ntfs"
)

func main() {
	// This program, started by the app with a flag, as an administrator the
	// user allowed, to read the drives the app may not: it has no window, no
	// tray icon, and no lock of its own, and does nothing else.
	if len(os.Args) > 1 && os.Args[1] == ntfs.HelperFlag {
		os.Exit(ntfs.RunHelper(os.Args[2:]))
	}
	if !mygo.App.RequestSingleInstanceLock() {
		return // the running instance shows its panel (OnSecondInstance)
	}
	// No Dock icon or app switcher entry: the app lives in the tray. A
	// packaged app says so from the start with LSUIElement in mygo.json.
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
	mygo.App.OnWindowAllClosed(func() {}) // keep running with no window open

	a, err := app.New()
	if err != nil {
		log.Fatal(err)
	}
	mygo.App.WhenReady(a.Ready)
	runErr := mygo.App.Run()
	if err := a.Close(); err != nil {
		log.Print(err)
	}
	if runErr != nil {
		log.Fatal(runErr)
	}
}
