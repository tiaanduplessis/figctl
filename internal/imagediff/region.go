package imagediff

import (
	"encoding/hex"
	"fmt"
	"image"
	"sort"
	"strconv"
	"strings"

	"github.com/tiaanduplessis/figctl/internal/figctl"
)

// MaxRegions caps the clusters reported in Result.Regions.
const MaxRegions = 8

// regionTile is the grid size used to cluster mismatched pixels. Pixels in
// touching tiles belong to the same region.
const regionTile = 16

// Rect is a pixel rectangle; X and Y are its top-left corner.
type Rect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// String formats the rectangle as x,y,width,height, the syntax --crop and
// --ignore accept.
func (r Rect) String() string { return fmt.Sprintf("%d,%d,%d,%d", r.X, r.Y, r.Width, r.Height) }

func (r Rect) image() image.Rectangle { return image.Rect(r.X, r.Y, r.X+r.Width, r.Y+r.Height) }

// ParseRect reads x,y,width,height with a non-negative origin and a
// positive size.
func ParseRect(flag, s string) (Rect, error) {
	parts := strings.Split(s, ",")
	var v [4]int
	ok := len(parts) == 4
	for i := 0; ok && i < 4; i++ {
		n, err := strconv.Atoi(strings.TrimSpace(parts[i]))
		ok = err == nil && n >= 0 && n <= MaxPixels && (i < 2 || n > 0)
		v[i] = n
	}
	if !ok {
		return Rect{}, figctl.Newf(figctl.CodeUsage, "--%s %q must be x,y,width,height in pixels", flag, s).
			WithHint("Use non-negative whole numbers with a positive width and height, for example 0,0,764,282.")
	}
	return Rect{v[0], v[1], v[2], v[3]}, nil
}

// Region is one cluster of mismatched pixels.
type Region struct {
	Rect
	Pixels int `json:"pixels"`
}

// findRegions returns the bounds of every drawn mask pixel and up to
// MaxRegions clusters, largest first. Clusters join mismatched pixels in
// touching regionTile squares, so nearby changes such as the digits of one
// timer form one region.
func findRegions(mask *image.NRGBA) (*Rect, []Region) {
	w, h := mask.Rect.Dx(), mask.Rect.Dy()
	tw, th := (w+regionTile-1)/regionTile, (h+regionTile-1)/regionTile
	boxes := make([]image.Rectangle, tw*th)
	counts := make([]int, tw*th)
	var all image.Rectangle
	for y := 0; y < h; y++ {
		row := mask.Pix[y*mask.Stride:]
		for x := 0; x < w; x++ {
			if row[x*4+3] == 0 {
				continue
			}
			px := image.Rect(x, y, x+1, y+1)
			t := (y/regionTile)*tw + x/regionTile
			boxes[t] = boxes[t].Union(px)
			counts[t]++
			all = all.Union(px)
		}
	}
	if all.Empty() {
		return nil, nil
	}
	var regions []Region
	seen := make([]bool, tw*th)
	for start := range counts {
		if counts[start] == 0 || seen[start] {
			continue
		}
		var box image.Rectangle
		pixels := 0
		stack := []int{start}
		seen[start] = true
		for len(stack) > 0 {
			t := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			box, pixels = box.Union(boxes[t]), pixels+counts[t]
			tx, ty := t%tw, t/tw
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					nx, ny := tx+dx, ty+dy
					if nx < 0 || ny < 0 || nx >= tw || ny >= th {
						continue
					}
					if n := ny*tw + nx; counts[n] > 0 && !seen[n] {
						seen[n] = true
						stack = append(stack, n)
					}
				}
			}
		}
		regions = append(regions, Region{Rect: rectOf(box), Pixels: pixels})
	}
	sort.SliceStable(regions, func(i, j int) bool { return regions[i].Pixels > regions[j].Pixels })
	if len(regions) > MaxRegions {
		regions = regions[:MaxRegions]
	}
	bounds := rectOf(all)
	return &bounds, regions
}

func rectOf(r image.Rectangle) Rect { return Rect{r.Min.X, r.Min.Y, r.Dx(), r.Dy()} }

// Color is a straight-alpha RGBA color.
type Color struct{ R, G, B, A uint8 }

var white = Color{255, 255, 255, 255}

// ParseColor reads #rgb or #rrggbb, with or without the leading #.
func ParseColor(s string) (Color, error) {
	h := strings.TrimPrefix(s, "#")
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	b, err := hex.DecodeString(h)
	if len(b) != 3 || err != nil {
		return Color{}, figctl.Newf(figctl.CodeUsage, "--background %q must be auto or a hex color", s).
			WithHint("Use auto, #fff, or #ffffff.")
	}
	return Color{b[0], b[1], b[2], 255}, nil
}

// Hex formats the color as #rrggbb.
func (c Color) Hex() string { return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B) }

// over composites c over an opaque background.
func (c Color) over(bg Color) Color {
	blend := func(fg, b uint8) uint8 {
		return uint8((int(fg)*int(c.A) + int(b)*(255-int(c.A)) + 127) / 255) //nolint:gosec // a weighted mean of two bytes is a byte
	}
	return Color{blend(c.R, bg.R), blend(c.G, bg.G), blend(c.B, bg.B), 255}
}

func pixel(img *image.NRGBA, x, y int) Color {
	i := img.PixOffset(x, y)
	return Color{img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3]}
}
