package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"
	"sync"

	"github.com/charmbracelet/lipgloss"
)

type decodedLogo struct {
	width  int
	height int
	pixels []color.NRGBA
}

var (
	logoDecodeOnce sync.Once
	logoImage      decodedLogo

	logoCacheMu sync.Mutex
	logoCache   = make(map[[2]int]string)
)

func loadCroppedLogo() decodedLogo {
	logoDecodeOnce.Do(func() {
		img, err := png.Decode(bytes.NewReader(embeddedLogoPNG))
		if err != nil {
			return
		}
		b := img.Bounds()
		if b.Empty() {
			return
		}

		minX, minY := b.Max.X, b.Max.Y
		maxX, maxY := b.Min.X-1, b.Min.Y-1

		nrgba, isNRGBA := img.(*image.NRGBA)
		pixelAt := func(x, y int) color.NRGBA {
			if isNRGBA {
				return nrgba.NRGBAAt(x, y)
			}
			return color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
		}

		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				if pixelAt(x, y).A > 20 {
					if x < minX {
						minX = x
					}
					if x > maxX {
						maxX = x
					}
					if y < minY {
						minY = y
					}
					if y > maxY {
						maxY = y
					}
				}
			}
		}

		if maxX < minX || maxY < minY {
			return
		}

		w := maxX - minX + 1
		h := maxY - minY + 1
		pixels := make([]color.NRGBA, w*h)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				pixels[y*w+x] = pixelAt(minX+x, minY+y)
			}
		}
		logoImage = decodedLogo{
			width:  w,
			height: h,
			pixels: pixels,
		}
	})
	return logoImage
}

type logoCell struct {
	ch rune
	fg string
	bg string
}

func renderLogo(maxCols, maxRows int) string {
	if maxCols < 8 || maxRows < 4 {
		return ""
	}
	src := loadCroppedLogo()
	if src.width <= 0 || src.height <= 0 {
		return ""
	}

	aspect := float64(src.width) / float64(src.height)
	cols := maxCols
	rows := int(math.Round(float64(cols) / (2.0 * aspect)))
	if rows > maxRows {
		rows = maxRows
		cols = int(math.Round(float64(rows) * 2.0 * aspect))
	}
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}
	if cols > maxCols {
		cols = maxCols
	}
	if rows > maxRows {
		rows = maxRows
	}

	key := [2]int{cols, rows}
	logoCacheMu.Lock()
	if cached, ok := logoCache[key]; ok {
		logoCacheMu.Unlock()
		return cached
	}
	logoCacheMu.Unlock()

	dstW := cols
	dstH := rows * 2
	type sampledPixel struct {
		opaque bool
		hex    string
	}
	grid := make([]sampledPixel, dstW*dstH)

	for cy := 0; cy < dstH; cy++ {
		y0 := cy * src.height / dstH
		y1 := (cy + 1) * src.height / dstH
		if y1 <= y0 {
			y1 = min(src.height, y0+1)
		}
		for cx := 0; cx < dstW; cx++ {
			x0 := cx * src.width / dstW
			x1 := (cx + 1) * src.width / dstW
			if x1 <= x0 {
				x1 = min(src.width, x0+1)
			}

			var sumA, sumR, sumG, sumB uint64
			var count uint64
			for y := y0; y < y1; y++ {
				rowOff := y * src.width
				for x := x0; x < x1; x++ {
					px := src.pixels[rowOff+x]
					a := uint64(px.A)
					sumA += a
					sumR += uint64(px.R) * a
					sumG += uint64(px.G) * a
					sumB += uint64(px.B) * a
					count++
				}
			}
			if count == 0 || sumA/count < 96 {
				continue
			}
			r := uint8(sumR / sumA)
			g := uint8(sumG / sumA)
			b := uint8(sumB / sumA)
			grid[cy*dstW+cx] = sampledPixel{
				opaque: true,
				hex:    fmt.Sprintf("#%02x%02x%02x", r, g, b),
			}
		}
	}

	renderedRows := make([]string, 0, rows)
	rowHasInk := make([]bool, 0, rows)

	for r := 0; r < rows; r++ {
		topOff := (2 * r) * dstW
		botOff := (2*r + 1) * dstW
		cells := make([]logoCell, cols)
		hasInk := false
		for c := 0; c < cols; c++ {
			top := grid[topOff+c]
			bot := grid[botOff+c]
			switch {
			case top.opaque && bot.opaque:
				hasInk = true
				if top.hex == bot.hex {
					cells[c] = logoCell{ch: '█', fg: top.hex}
				} else {
					cells[c] = logoCell{ch: '▀', fg: top.hex, bg: bot.hex}
				}
			case top.opaque:
				hasInk = true
				cells[c] = logoCell{ch: '▀', fg: top.hex}
			case bot.opaque:
				hasInk = true
				cells[c] = logoCell{ch: '▄', fg: bot.hex}
			default:
				cells[c] = logoCell{ch: ' '}
			}
		}

		var rowOut strings.Builder
		for i := 0; i < len(cells); {
			cur := cells[i]
			j := i + 1
			for j < len(cells) && cells[j].fg == cur.fg && cells[j].bg == cur.bg &&
				((cur.fg == "" && cur.bg == "") || cells[j].ch == cur.ch) {
				j++
			}
			var run strings.Builder
			for k := i; k < j; k++ {
				run.WriteRune(cells[k].ch)
			}
			text := run.String()
			if cur.fg == "" && cur.bg == "" {
				rowOut.WriteString(text)
			} else {
				style := lipgloss.NewStyle()
				if cur.fg != "" {
					style = style.Foreground(lipgloss.Color(cur.fg))
				}
				if cur.bg != "" {
					style = style.Background(lipgloss.Color(cur.bg))
				}
				rowOut.WriteString(style.Render(text))
			}
			i = j
		}
		renderedRows = append(renderedRows, rowOut.String())
		rowHasInk = append(rowHasInk, hasInk)
	}

	firstInk := 0
	for firstInk < len(rowHasInk) && !rowHasInk[firstInk] {
		firstInk++
	}
	lastInk := len(rowHasInk) - 1
	for lastInk >= firstInk && !rowHasInk[lastInk] {
		lastInk--
	}

	out := ""
	if firstInk <= lastInk {
		out = strings.Join(renderedRows[firstInk:lastInk+1], "\n")
	}

	logoCacheMu.Lock()
	logoCache[key] = out
	logoCacheMu.Unlock()
	return out
}
