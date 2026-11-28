package tray

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"sync"
)

// The tray icon is drawn in code (an envelope on a rounded square), so there
// are no binary assets to manage per platform.

const iconSize = 64

var (
	iconOnce              sync.Once
	pngColor, pngTemplate []byte
)

func renderIcons() {
	iconOnce.Do(func() {
		pngColor = encode(draw(color.NRGBA{0x25, 0x63, 0xeb, 0xff}, color.NRGBA{0xff, 0xff, 0xff, 0xff}, false))
		// macOS template: black glyph on transparent; the OS tints it.
		pngTemplate = encode(draw(color.NRGBA{}, color.NRGBA{0, 0, 0, 0xff}, true))
	})
}

func iconPNG() []byte         { renderIcons(); return pngColor }
func iconTemplatePNG() []byte { renderIcons(); return pngTemplate }

// iconICO wraps the PNG in an ICO container (PNG-in-ICO, Vista+).
func iconICO() []byte {
	p := iconPNG()
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, struct {
		Reserved, Type, Count uint16
	}{0, 1, 1})
	binary.Write(&b, binary.LittleEndian, struct {
		W, H, Colors, Reserved uint8
		Planes, BPP            uint16
		Size, Offset           uint32
	}{iconSize, iconSize, 0, 0, 1, 32, uint32(len(p)), 6 + 16})
	b.Write(p)
	return b.Bytes()
}

func encode(img image.Image) []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// draw renders the icon with simple anti-aliasing via 4x4 supersampling.
func draw(bg, fg color.NRGBA, glyphOnly bool) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, iconSize, iconSize))
	const ss = 4
	for y := 0; y < iconSize; y++ {
		for x := 0; x < iconSize; x++ {
			var bgCov, fgCov float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					px := float64(x) + (float64(sx)+0.5)/ss
					py := float64(y) + (float64(sy)+0.5)/ss
					inBg := inRoundRect(px, py, 2, 2, 62, 62, 14)
					inFg := inEnvelope(px, py)
					if glyphOnly {
						inFg = inEnvelopeSolid(px, py)
					}
					if inBg && !glyphOnly {
						bgCov++
					}
					if inFg && (inBg || glyphOnly) {
						fgCov++
					}
				}
			}
			bgCov /= ss * ss
			fgCov /= ss * ss
			img.SetNRGBA(x, y, blend(bg, fg, bgCov, fgCov))
		}
	}
	return img
}

func blend(bg, fg color.NRGBA, bgCov, fgCov float64) color.NRGBA {
	// Composite fg over bg, both with their coverage as alpha.
	ab := float64(bg.A) / 255 * bgCov
	af := float64(fg.A) / 255 * fgCov
	a := af + ab*(1-af)
	if a == 0 {
		return color.NRGBA{}
	}
	mix := func(f, b uint8) uint8 {
		return uint8(math.Round((float64(f)*af + float64(b)*ab*(1-af)) / a))
	}
	return color.NRGBA{mix(fg.R, bg.R), mix(fg.G, bg.G), mix(fg.B, bg.B), uint8(math.Round(a * 255))}
}

func inRoundRect(x, y, x0, y0, x1, y1, r float64) bool {
	if x < x0 || x > x1 || y < y0 || y > y1 {
		return false
	}
	cx := math.Max(x0+r, math.Min(x, x1-r))
	cy := math.Max(y0+r, math.Min(y, y1-r))
	return (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r
}

// Envelope geometry (outline style, used on the coloured icon).
const (
	ex0, ey0, ex1, ey1 = 13.0, 19.0, 51.0, 45.0
	stroke             = 3.6
)

func inEnvelope(x, y float64) bool {
	outer := inRoundRect(x, y, ex0, ey0, ex1, ey1, 3)
	inner := inRoundRect(x, y, ex0+stroke, ey0+stroke, ex1-stroke, ey1-stroke, 1)
	if outer && !inner {
		return true
	}
	if !outer {
		return false
	}
	// The flap: two lines from the top corners to the centre.
	mx, my := (ex0+ex1)/2, ey0+14
	return distToSegment(x, y, ex0+2, ey0+2, mx, my) < stroke/2 ||
		distToSegment(x, y, ex1-2, ey0+2, mx, my) < stroke/2
}

// inEnvelopeSolid is a filled envelope with a cut-out flap (template icon).
func inEnvelopeSolid(x, y float64) bool {
	if !inRoundRect(x, y, ex0-4, ey0-2, ex1+4, ey1+2, 4) {
		return false
	}
	mx, my := (ex0+ex1)/2, ey0+15
	return distToSegment(x, y, ex0-2, ey0, mx, my) > 2.2 && distToSegment(x, y, ex1+2, ey0, mx, my) > 2.2
}

func distToSegment(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	t := ((px-ax)*dx + (py-ay)*dy) / (dx*dx + dy*dy)
	t = math.Max(0, math.Min(1, t))
	qx, qy := ax+t*dx, ay+t*dy
	return math.Hypot(px-qx, py-qy)
}
