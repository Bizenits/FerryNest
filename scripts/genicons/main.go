// genicons renders the FerryNest app and tray icons with pure Go
// (no design tool needed). Run: go run ./scripts/genicons
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

type rgba = color.NRGBA

func lerp(a, b uint8, t float64) uint8 { return uint8(float64(a) + (float64(b)-float64(a))*t) }

// sdRoundRect: signed distance to a rounded rectangle centered at (cx,cy).
func sdRoundRect(x, y, cx, cy, hw, hh, r float64) float64 {
	qx := math.Abs(x-cx) - hw + r
	qy := math.Abs(y-cy) - hh + r
	ox, oy := math.Max(qx, 0), math.Max(qy, 0)
	return math.Hypot(ox, oy) + math.Min(math.Max(qx, qy), 0) - r
}

// arrow coverage: vertical arrow centred at cx, from y0 (tail) to y1 (head).
func inArrow(x, y, cx, y0, y1, shaft, head float64) bool {
	up := y1 < y0
	headLen := head * 0.95
	var hy float64 // y where the head starts
	if up {
		hy = y1 + headLen
		if y >= hy && y <= y0 && math.Abs(x-cx) <= shaft/2 {
			return true
		}
		if y >= y1 && y < hy {
			t := (y - y1) / headLen
			return math.Abs(x-cx) <= head*t
		}
	} else {
		hy = y1 - headLen
		if y <= hy && y >= y0 && math.Abs(x-cx) <= shaft/2 {
			return true
		}
		if y <= y1 && y > hy {
			t := (y1 - y) / headLen
			return math.Abs(x-cx) <= head*t
		}
	}
	return false
}

func glyph(x, y, s float64) bool {
	// two arrows: up on the left, down on the right (⇅)
	return inArrow(x, y, s*0.38, s*0.76, s*0.22, s*0.085, s*0.16) ||
		inArrow(x, y, s*0.62, s*0.24, s*0.78, s*0.085, s*0.16)
}

// render with 4x4 supersampling.
func render(size int, bg bool, fg rgba, badge *rgba) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	s := float64(size)
	const ss = 4
	c1, c2 := rgba{0x2f, 0x6b, 0xff, 255}, rgba{0x22, 0xc1, 0xc3, 255}
	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			var r, g, b, a float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					x := float64(px) + (float64(sx)+0.5)/ss
					y := float64(py) + (float64(sy)+0.5)/ss
					var c rgba
					on := false
					if bg && sdRoundRect(x, y, s/2, s/2, s*0.45, s*0.45, s*0.22) <= 0 {
						t := (x + y) / (2 * s)
						c = rgba{lerp(c1.R, c2.R, t), lerp(c1.G, c2.G, t), lerp(c1.B, c2.B, t), 255}
						on = true
					}
					gs := s
					gx, gy := x, y
					if bg { // glyph inset inside the tile
						gs = s * 0.78
						gx, gy = x-s*0.11, y-s*0.11
					}
					if gx >= 0 && gy >= 0 && glyph(gx, gy, gs) {
						c = fg
						on = true
					}
					if badge != nil && math.Hypot(x-s*0.80, y-s*0.80) <= s*0.19 {
						if math.Hypot(x-s*0.80, y-s*0.80) <= s*0.15 {
							c = *badge
						} else {
							c = rgba{255, 255, 255, 255}
						}
						on = true
					}
					if on {
						fa := float64(c.A) / 255
						r += float64(c.R) * fa
						g += float64(c.G) * fa
						b += float64(c.B) * fa
						a += fa
					}
				}
			}
			n := float64(ss * ss)
			if a > 0 {
				img.SetNRGBA(px, py, rgba{uint8(r / a), uint8(g / a), uint8(b / a), uint8(a / n * 255)})
			}
		}
	}
	return img
}

func save(path string, img image.Image) {
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	f, err := os.Create(path)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		panic(err)
	}
}

func pngBytes(img image.Image) []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// writeICO writes a Windows .ico with embedded PNG images.
func writeICO(path string, sizes []int) {
	var imgs [][]byte
	for _, s := range sizes {
		imgs = append(imgs, pngBytes(render(s, true, rgba{255, 255, 255, 255}, nil)))
	}
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, []uint16{0, 1, uint16(len(sizes))})
	offset := 6 + 16*len(sizes)
	for i, s := range sizes {
		w := byte(s)
		if s >= 256 {
			w = 0
		}
		buf.Write([]byte{w, w, 0, 0})
		_ = binary.Write(&buf, binary.LittleEndian, []uint16{1, 32})
		_ = binary.Write(&buf, binary.LittleEndian, []uint32{uint32(len(imgs[i])), uint32(offset)})
		offset += len(imgs[i])
	}
	for _, b := range imgs {
		buf.Write(b)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		panic(err)
	}
}

func main() {
	out := "cmd/ferrynest/icons"
	white := rgba{255, 255, 255, 255}
	black := rgba{0, 0, 0, 255}
	save(filepath.Join(out, "appicon.png"), render(1024, true, white, nil))
	save(filepath.Join("packaging", "appicon.png"), render(1024, true, white, nil))
	writeICO(filepath.Join("packaging", "windows", "icon.ico"), []int{16, 24, 32, 48, 64, 128, 256})
	// macOS menu bar template (black glyph, system tints it)
	save(filepath.Join(out, "tray-mac.png"), render(44, false, black, nil))
	// Windows / Linux tray: coloured tile with status badge
	save(filepath.Join(out, "tray.png"), render(64, true, white, nil))
	badges := map[string]rgba{
		"syncing": {0x2f, 0x6b, 0xff, 255},
		"error":   {0xdc, 0x26, 0x26, 255},
		"paused":  {0x8a, 0x93, 0xa6, 255},
		"offline": {0xd9, 0x77, 0x06, 255},
	}
	for name, c := range badges {
		c := c
		save(filepath.Join(out, "tray-"+name+".png"), render(64, true, white, &c))
		save(filepath.Join(out, "tray-mac-"+name+".png"), render(44, false, black, &c))
	}
}
