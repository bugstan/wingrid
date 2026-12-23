package ui

// Software rasterizer for the popup panel: draws anti-aliased rounded rectangles, dots and icons into a premultiplied BGRA
// buffer and composites the coverage of GDI-drawn text onto it by color. Text is not drawn directly with GDI because GDI writes
// 0 to the alpha channel, which would make text transparent on the system backdrop material (acrylic).

import "math"

// FRect is a floating-point rectangle (physical pixels).
type FRect struct{ X, Y, W, H float64 }

func (r FRect) Right() float64  { return r.X + r.W }
func (r FRect) Bottom() float64 { return r.Y + r.H }

// Inset shrinks every side by d.
func (r FRect) Inset(d float64) FRect { return FRect{r.X + d, r.Y + d, r.W - 2*d, r.H - 2*d} }

// Canvas is a premultiplied BGRA buffer with rows from top to bottom (same as a 32-bit top-down DIB).
type Canvas struct {
	W, H int
	Pix  []uint8
}

func NewCanvas(w, h int) *Canvas { return &Canvas{W: w, H: h, Pix: make([]uint8, w*h*4)} }

// At returns the premultiplied BGRA at (x, y).
func (c *Canvas) At(x, y int) (b, g, r, a uint8) {
	i := (y*c.W + x) * 4
	return c.Pix[i], c.Pix[i+1], c.Pix[i+2], c.Pix[i+3]
}

// Clear fills the canvas with one color (overwrites, no blending).
func (c *Canvas) Clear(col RGBA) {
	a := uint32(col.A)
	b, g, r := uint8(uint32(col.B)*a/255), uint8(uint32(col.G)*a/255), uint8(uint32(col.R)*a/255)
	for i := 0; i < len(c.Pix); i += 4 {
		c.Pix[i], c.Pix[i+1], c.Pix[i+2], c.Pix[i+3] = b, g, r, col.A
	}
}

// blend composites the color onto pixel i with coverage cov (0 to 1) using the over operator.
func (c *Canvas) blend(i int, col RGBA, cov float64) {
	if cov <= 0 {
		return
	}
	if cov > 1 {
		cov = 1
	}
	sa := float64(col.A) / 255 * cov
	k := 1 - sa
	p := c.Pix[i : i+4 : i+4]
	p[0] = clamp8(float64(col.B)*sa + float64(p[0])*k)
	p[1] = clamp8(float64(col.G)*sa + float64(p[1])*k)
	p[2] = clamp8(float64(col.R)*sa + float64(p[2])*k)
	p[3] = clamp8(255*sa + float64(p[3])*k)
}

func clamp8(v float64) uint8 {
	v = math.Round(v)
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

func clamp01(v float64) float64 { return math.Max(0, math.Min(1, v)) }

// sdRRect is the signed distance from a point to the edge of a rounded rectangle (negative inside).
func sdRRect(px, py float64, r FRect, rad float64) float64 {
	rad = math.Max(0, math.Min(rad, math.Min(r.W, r.H)/2))
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	qx := math.Abs(px-cx) - (r.W/2 - rad)
	qy := math.Abs(py-cy) - (r.H/2 - rad)
	out := math.Hypot(math.Max(qx, 0), math.Max(qy, 0))
	return out + math.Min(math.Max(qx, qy), 0) - rad
}

// span returns the integer pixel range covered by the rectangle, grown by 1 pixel for anti-aliased edges and clipped to the canvas.
func (c *Canvas) span(r FRect) (x0, y0, x1, y1 int) {
	x0, y0 = max(0, int(math.Floor(r.X))-1), max(0, int(math.Floor(r.Y))-1)
	x1, y1 = min(c.W, int(math.Ceil(r.Right()))+1), min(c.H, int(math.Ceil(r.Bottom()))+1)
	return
}

// FillRRect fills an anti-aliased rounded rectangle.
func (c *Canvas) FillRRect(r FRect, rad float64, col RGBA) {
	if r.W <= 0 || r.H <= 0 || col.A == 0 {
		return
	}
	x0, y0, x1, y1 := c.span(r)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c.blend((y*c.W+x)*4, col, clamp01(0.5-sdRRect(float64(x)+0.5, float64(y)+0.5, r, rad)))
		}
	}
}

// StrokeRRect strokes the inside of a rounded rectangle with line width w.
func (c *Canvas) StrokeRRect(r FRect, rad, w float64, col RGBA) {
	if r.W <= 0 || r.H <= 0 || col.A == 0 {
		return
	}
	in := r.Inset(w)
	x0, y0, x1, y1 := c.span(r)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			cov := clamp01(0.5 - sdRRect(px, py, r, rad))
			if in.W > 0 && in.H > 0 {
				cov -= clamp01(0.5 - sdRRect(px, py, in, math.Max(0, rad-w)))
			}
			c.blend((y*c.W+x)*4, col, cov)
		}
	}
}

// FillCircle fills an anti-aliased circle.
func (c *Canvas) FillCircle(cx, cy, rad float64, col RGBA) {
	c.FillRRect(FRect{cx - rad, cy - rad, 2 * rad, 2 * rad}, rad, col)
}

// DrawImage composites a premultiplied BGRA image (width w, height h, stride w*4) with its top-left corner at (x, y), without scaling.
func (c *Canvas) DrawImage(pix []uint8, w, h, x, y int) {
	for j := 0; j < h; j++ {
		dy := y + j
		if dy < 0 || dy >= c.H {
			continue
		}
		for i := 0; i < w; i++ {
			dx := x + i
			if dx < 0 || dx >= c.W {
				continue
			}
			s := pix[(j*w+i)*4 : (j*w+i)*4+4]
			if s[3] == 0 {
				continue
			}
			d := c.Pix[(dy*c.W+dx)*4 : (dy*c.W+dx)*4+4]
			k := 255 - uint32(s[3])
			for n := 0; n < 4; n++ {
				d[n] = uint8(min(255, uint32(s[n])+(uint32(d[n])*k+127)/255))
			}
		}
	}
}

// BlendMask composites a text coverage mask (BGRA of the same size as the canvas, with text drawn by GDI) onto the canvas
// inside the given rectangle in color col. With inverted set, the mask is black text on white (light theme) and coverage is
// 255 minus the channel value; otherwise it is white text on black.
// Each channel uses its own coverage (compatible with ClearType subpixels); alpha uses the largest of the three.
func (c *Canvas) BlendMask(mask []uint8, x0, y0, x1, y1 int, col RGBA, inverted bool) {
	x0, y0 = max(0, x0), max(0, y0)
	x1, y1 = min(c.W, x1), min(c.H, y1)
	fa := float64(col.A) / 255
	fc := [3]float64{float64(col.B), float64(col.G), float64(col.R)}
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			i := (y*c.W + x) * 4
			var cov [3]float64
			any := false
			for n := 0; n < 3; n++ {
				v := mask[i+n]
				if inverted {
					v = 255 - v
				}
				cov[n] = float64(v) / 255 * fa
				if v != 0 {
					any = true
				}
			}
			if !any {
				continue
			}
			ca := max(cov[0], cov[1], cov[2])
			p := c.Pix[i : i+4 : i+4]
			for n := 0; n < 3; n++ {
				p[n] = clamp8(fc[n]*cov[n] + float64(p[n])*(1-cov[n]))
			}
			p[3] = clamp8(255*ca + float64(p[3])*(1-ca))
		}
	}
}
