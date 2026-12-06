// Command genicons renders the PNG application icons (regular and maskable) without any
// external image tooling, so the build stays reproducible:
//
//	go run ./tools/genicons [output-dir]
package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strconv"
)

var (
	blue  = color.RGBA{0x25, 0x63, 0xeb, 0xff}
	white = color.RGBA{0xff, 0xff, 0xff, 0xff}
	amber = color.RGBA{0xf5, 0x9e, 0x0b, 0xff}
)

func main() {
	out := "web/public/icons"
	if len(os.Args) > 1 {
		out = os.Args[1]
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		fail(err)
	}
	for _, size := range []int{192, 512} {
		if err := write(filepath.Join(out, "icon-"+strconv.Itoa(size)+".png"), render(size, 0)); err != nil {
			fail(err)
		}
	}
	// Maskable icons may have their outer 20% cropped by the launcher, so keep a safe margin.
	if err := write(filepath.Join(out, "icon-maskable-512.png"), render(512, 0.2)); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "genicons:", err)
	os.Exit(1)
}

// render draws a rounded blue tile with a white horseshoe magnet and amber tips.
// padding shrinks the artwork relative to the tile (0 = full bleed).
func render(size int, padding float64) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	s := float64(size)
	tile := s * (1 - 2*padding)
	off := (s - tile) / 2
	radius := tile * 0.24

	// 4x supersampling keeps the curves smooth at small sizes.
	const ss = 4
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var r, g, b float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					px := (float64(x) + (float64(sx)+0.5)/ss - off) / tile * 64
					py := (float64(y) + (float64(sy)+0.5)/ss - off) / tile * 64
					c := sample(px, py, radius/tile*64)
					r += float64(c.R)
					g += float64(c.G)
					b += float64(c.B)
				}
			}
			n := float64(ss * ss)
			img.Set(x, y, color.RGBA{uint8(r / n), uint8(g / n), uint8(b / n), 0xff})
		}
	}
	return img
}

// sample evaluates the icon at 64x64 design coordinates. Pixels outside the tile are white so
// that anti-aliasing blends toward the launcher background instead of black.
func sample(px, py, corner float64) color.RGBA {
	if px < 0 || px > 64 || py < 0 || py > 64 || !inRoundedRect(px, py, 64, 64, corner) {
		return white
	}
	if c, ok := magnet(px-32, py-32); ok {
		return c
	}
	return blue
}

// inRoundedRect reports whether (px, py) lies inside a w×h rounded rectangle with radius r.
func inRoundedRect(px, py, w, h, r float64) bool {
	if px >= r && px <= w-r {
		return true
	}
	if py >= r && py <= h-r {
		return true
	}
	for _, c := range [][2]float64{{r, r}, {w - r, r}, {r, h - r}, {w - r, h - r}} {
		if math.Hypot(px-c[0], py-c[1]) <= r {
			return true
		}
	}
	return false
}

// magnet draws a horseshoe magnet in centre-origin coordinates: a lower semicircle of radius
// radius joined to two vertical legs opening upward. The leg tips are amber.
func magnet(px, py float64) (color.RGBA, bool) {
	const (
		radius   = 12.0
		stroke   = 7.0
		centreY  = 4.0
		legTop   = -20.0
		tipBelow = -11.0
	)
	var dist float64
	switch {
	case py < legTop:
		return color.RGBA{}, false // flat top end of the leg
	case py >= centreY:
		dist = math.Abs(math.Hypot(px, py-centreY) - radius)
	default:
		dist = math.Abs(math.Abs(px) - radius)
	}
	if dist > stroke/2 {
		return color.RGBA{}, false
	}
	if py < tipBelow {
		return amber, true
	}
	return white, true
}

func write(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}
