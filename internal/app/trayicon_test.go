package app

import (
	"bytes"
	"image/png"
	"math"
	"testing"
)

func TestTrayIconPNG(t *testing.T) {
	img, err := png.Decode(bytes.NewReader(trayIconPNG()))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != trayIconSize || b.Dy() != trayIconSize {
		t.Fatalf("icon is %v, want %d×%d", b, trayIconSize, trayIconSize)
	}
	alpha := func(x, y int) uint32 {
		_, _, _, a := img.At(x, y).RGBA()
		return a
	}
	// A template image is black: macOS tints it from its alpha alone.
	for y := range trayIconSize {
		for x := range trayIconSize {
			if r, g, b, a := img.At(x, y).RGBA(); a > 0 && (r|g|b) != 0 {
				t.Fatalf("pixel (%d, %d) is not black: %d %d %d %d", x, y, r, g, b, a)
			}
		}
	}
	if alpha(13, 13) != 0 {
		t.Error("the lens' center is not transparent")
	}
	if alpha(13, 4) != 0xffff {
		t.Error("the ring is not opaque at the top of the lens")
	}
	if alpha(25, 25) != 0xffff {
		t.Error("the handle is not opaque")
	}
	if alpha(0, 31) != 0 || alpha(31, 0) != 0 {
		t.Error("a corner away from the glyph is not transparent")
	}
}

func TestDistToSegment(t *testing.T) {
	for _, tc := range []struct {
		px, py, want float64
	}{
		{0, 0, 0},              // the start
		{5, 5, 0},              // on the segment
		{0, 10, math.Sqrt(50)}, // beside its middle
		{-3, -4, 5},            // past the start, to the start
		{13, 14, 5},            // past the end, to the end
	} {
		if got := distToSegment(tc.px, tc.py, 0, 0, 10, 10); math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("distToSegment(%v, %v) = %v, want %v", tc.px, tc.py, got, tc.want)
		}
	}
}
