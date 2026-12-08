// Package theme holds the styles the app's windows share, so the panel, the
// settings and the onboarding look alike. Colors come from the window's
// theme (s.Palette), which follows the system's light or dark appearance.
package theme

import (
	"runtime"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// IconSize is the side of a result's icon, in DIPs.
const IconSize = 28

// Primary is the modifier of the app's own shortcuts: Command on macOS,
// Control elsewhere.
var Primary = func() ui.Modifiers {
	if runtime.GOOS == "darwin" {
		return ui.Super
	}
	return ui.Ctrl
}()

var (
	// Fill makes an element take all of its parent's room.
	Fill = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	// Muted is secondary text.
	Muted = s.TextColor(s.Palette.TextMuted)
	// Hint is small secondary text, as a footer's.
	Hint = s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
	// Title is a window's heading.
	Title = s.Of(s.FontSize(20), s.FontWeight(s.Bold))
	// Row is a result's row, and RowChosen the row Enter acts on, in the
	// accent color whether the list or the search field has the focus.
	Row       = s.Of(s.Direction(s.Horizontal), s.Padding(6, 10), s.Gap(12), s.Align(s.Center), s.Radius(8), s.Width(s.Fill))
	RowChosen = s.Of(Row, s.Background(s.Palette.Accent.Alpha(0.85)), s.TextColor(s.Palette.AccentText))
	// Icon is a result's icon.
	Icon = s.Of(s.Width(IconSize), s.Height(IconSize), s.NoShrink(true))
	// Tag is the kind of a result, at the end of its row.
	Tag = s.Of(s.FontSize(11), s.Opacity(0.7), s.NoShrink(true))
	// Banner is a notice across the top of a window, as one asking for a
	// permission back.
	Banner = s.Of(s.Direction(s.Horizontal), s.Padding(8, 16), s.Gap(12), s.Align(s.Center),
		s.Background(s.Palette.Warning.Alpha(0.18)))
)
