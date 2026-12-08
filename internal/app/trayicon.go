package app

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// trayIconSize is the tray icon's side in pixels: 16 points at 2x, which
// macOS and Windows scale down where the bar is smaller.
const trayIconSize = 32

// trayIconPNG draws the tray icon: a magnifying glass, black on
// transparent, as a template image that macOS tints for the menu bar and
// Windows draws white on a dark taskbar. Each pixel's alpha is its
// coverage, sampled 4×4 times, so the edges are smooth.
func trayIconPNG() []byte {
	const (
		n       = trayIconSize
		samples = 4
		cx, cy  = 13.0, 13.0 // the lens' center
		outer   = 10.0       // the ring's outer radius
		inner   = 7.0        // and inner radius
		hx0     = 20.0       // the handle runs from (hx0, hx0)
		hx1     = 28.5       // to (hx1, hx1)
		half    = 2.0        // half the handle's thickness
	)
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	for y := range n {
		for x := range n {
			hits := 0
			for sy := range samples {
				for sx := range samples {
					px := float64(x) + (float64(sx)+0.5)/samples
					py := float64(y) + (float64(sy)+0.5)/samples
					d := math.Hypot(px-cx, py-cy)
					if (d >= inner && d <= outer) || distToSegment(px, py, hx0, hx0, hx1, hx1) <= half {
						hits++
					}
				}
			}
			if hits > 0 {
				img.SetNRGBA(x, y, color.NRGBA{A: uint8(hits * 255 / (samples * samples))})
			}
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img) // encoding to memory cannot fail
	return b.Bytes()
}

// distToSegment is the distance from (px, py) to the segment from (ax, ay)
// to (bx, by).
func distToSegment(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	t := ((px-ax)*dx + (py-ay)*dy) / (dx*dx + dy*dy)
	t = max(0, min(1, t))
	return math.Hypot(px-(ax+t*dx), py-(ay+t*dy))
}
