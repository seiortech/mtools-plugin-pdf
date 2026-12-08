package pdf

import (
	"image"
	"image/color"
	"math"
)

// RenderStrokeOnto rasterizes a single freehand stroke incrementally onto an existing NRGBA canvas.
func RenderStrokeOnto(dst *image.NRGBA, s Stroke) {
	if dst == nil || len(s.Points) == 0 {
		return
	}
	radius := s.Width / 2.0
	if radius < 0.5 {
		radius = 1.0
	}
	if len(s.Points) == 1 {
		drawFilledCircle(dst, s.Points[0].X, s.Points[0].Y, radius, s.Color, s.Eraser)
		return
	}
	for i := 0; i < len(s.Points)-1; i++ {
		p0 := s.Points[i]
		p1 := s.Points[i+1]
		drawThickLine(dst, p0.X, p0.Y, p1.X, p1.Y, radius, s.Color, s.Eraser)
	}
}

// RenderStrokesToImage rasterizes freehand strokes onto a transparent NRGBA image.
func RenderStrokesToImage(w, h int, strokes []Stroke) *image.NRGBA {
	if w <= 0 {
		w = 600
	}
	if h <= 0 {
		h = 300
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for _, s := range strokes {
		RenderStrokeOnto(dst, s)
	}
	return dst
}

func drawFilledCircle(img *image.NRGBA, cx, cy, r float64, c color.RGBA, eraser bool) {
	if img == nil || math.IsNaN(cx) || math.IsInf(cx, 0) || math.IsNaN(cy) || math.IsInf(cy, 0) || math.IsNaN(r) || math.IsInf(r, 0) || r <= 0 {
		return
	}
	bounds := img.Bounds()
	minX := max(bounds.Min.X, int(math.Floor(cx-r)))
	maxX := min(bounds.Max.X-1, int(math.Ceil(cx+r)))
	minY := max(bounds.Min.Y, int(math.Floor(cy-r)))
	maxY := min(bounds.Max.Y-1, int(math.Ceil(cy+r)))
	if minX > maxX || minY > maxY {
		return
	}

	r2 := r * r
	if eraser {
		for y := minY; y <= maxY; y++ {
			dy := float64(y) - cy
			dy2 := dy * dy
			rowOff := img.PixOffset(0, y)
			for x := minX; x <= maxX; x++ {
				dx := float64(x) - cx
				if dx*dx+dy2 <= r2 {
					off := rowOff + x*4
					img.Pix[off] = 0
					img.Pix[off+1] = 0
					img.Pix[off+2] = 0
					img.Pix[off+3] = 0
				}
			}
		}
		return
	}

	// Un-premultiply color.RGBA to straight alpha for NRGBA storage.
	sr, sg, sb, sa := c.R, c.G, c.B, c.A
	if sa == 0 {
		return
	}
	if sa < 255 {
		ai := int(sa)
		sr = uint8(min((int(sr)*255+ai/2)/ai, 255))
		sg = uint8(min((int(sg)*255+ai/2)/ai, 255))
		sb = uint8(min((int(sb)*255+ai/2)/ai, 255))
	}

	for y := minY; y <= maxY; y++ {
		dy := float64(y) - cy
		dy2 := dy * dy
		rowOff := img.PixOffset(0, y)
		for x := minX; x <= maxX; x++ {
			dx := float64(x) - cx
			if dx*dx+dy2 <= r2 {
				off := rowOff + x*4
				if sa == 255 {
					img.Pix[off] = sr
					img.Pix[off+1] = sg
					img.Pix[off+2] = sb
					img.Pix[off+3] = 255
				} else {
					da := img.Pix[off+3]
					if da == 0 {
						img.Pix[off] = sr
						img.Pix[off+1] = sg
						img.Pix[off+2] = sb
						img.Pix[off+3] = sa
					} else {
						invSA := 255 - int(sa)
						outA := int(sa) + (int(da)*invSA+127)/255
						if outA > 0 {
							img.Pix[off] = uint8(min((int(sr)*int(sa)+int(img.Pix[off])*int(da)*invSA/255+outA/2)/outA, 255))
							img.Pix[off+1] = uint8(min((int(sg)*int(sa)+int(img.Pix[off+1])*int(da)*invSA/255+outA/2)/outA, 255))
							img.Pix[off+2] = uint8(min((int(sb)*int(sa)+int(img.Pix[off+2])*int(da)*invSA/255+outA/2)/outA, 255))
							img.Pix[off+3] = uint8(min(outA, 255))
						}
					}
				}
			}
		}
	}
}

func drawThickLine(img *image.NRGBA, x0, y0, x1, y1, r float64, c color.RGBA, eraser bool) {
	if img == nil || math.IsNaN(x0) || math.IsInf(x0, 0) || math.IsNaN(y0) || math.IsInf(y0, 0) ||
		math.IsNaN(x1) || math.IsInf(x1, 0) || math.IsNaN(y1) || math.IsInf(y1, 0) ||
		math.IsNaN(r) || math.IsInf(r, 0) || r <= 0 {
		return
	}
	b := img.Bounds()
	pad := math.Ceil(r) + 1
	minX := float64(b.Min.X) - pad
	maxX := float64(b.Max.X) + pad
	minY := float64(b.Min.Y) - pad
	maxY := float64(b.Max.Y) + pad
	// Liang-Barsky clip to expanded image bounds to prevent unbounded CPU loops on huge coordinates.
	dx := x1 - x0
	dy := y1 - y0
	t0, t1 := 0.0, 1.0
	clipEdge := func(p, q float64) bool {
		if p == 0 {
			return q >= 0
		}
		t := q / p
		if p < 0 {
			if t > t1 {
				return false
			}
			if t > t0 {
				t0 = t
			}
		} else {
			if t < t0 {
				return false
			}
			if t < t1 {
				t1 = t
			}
		}
		return true
	}
	if !clipEdge(-dx, x0-minX) || !clipEdge(dx, maxX-x0) || !clipEdge(-dy, y0-minY) || !clipEdge(dy, maxY-y0) {
		return
	}
	cx0 := x0 + t0*dx
	cy0 := y0 + t0*dy
	cx1 := x0 + t1*dx
	cy1 := y0 + t1*dy

	cdx := cx1 - cx0
	cdy := cy1 - cy0
	dist := math.Hypot(cdx, cdy)
	if dist == 0 {
		drawFilledCircle(img, cx0, cy0, r, c, eraser)
		return
	}

	step := math.Max(0.5, r*0.5)
	steps := int(math.Ceil(dist / step))
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		drawFilledCircle(img, cx0+t*cdx, cy0+t*cdy, r, c, eraser)
	}
}
