// Quicklaunch finds and opens apps, files and folders from the keyboard, in
// the manner of Listary: a global hotkey shows a search panel over every
// app. It lives in the menu bar (the notification area on Windows), without
// a Dock icon or a taskbar button.
//
//	go tool mygo dev
package main

import (
	"log"

	"github.com/egoist/mygo"

	"github.com/carloscage2026/quicklaunch/internal/app"
)

func main() {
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
