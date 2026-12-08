// Package panel is the search panel that the global hotkey shows over every
// app.
package panel

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	page  = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.Padding(24))
	title = s.Of(s.FontSize(22), s.FontWeight(s.Bold))
	hint  = s.TextColor(s.Palette.TextMuted)
)

// View is the panel's content. It runs once, as the panel opens.
func View() {
	ui.Column().Style(page).Children(func() {
		ui.Text("Quicklaunch").Style(title)
		ui.Text("Search arrives in a later version.").Style(hint)
	})
}
