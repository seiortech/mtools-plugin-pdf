package pdf

import (
	"image"
	"image/color"
	"math"
)

// InkColorMode defines how ink color is rendered during background removal or drawing.
type InkColorMode int

const (
	InkOriginal InkColorMode = iota
	InkBlack
	InkBlue
	InkRed
)

// NormalizedRect represents a bounding box with coordinates in [0.0, 1.0].
type NormalizedRect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

func DefaultNormalizedRect() NormalizedRect {
	return NormalizedRect{X: 0, Y: 0, W: 1, H: 1}
}

// Point represents a 2D coordinate.
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Stroke represents a single continuous freehand stroke.
type Stroke struct {
	Points []Point    `json:"points"`
	Width  float64    `json:"width"`
	Color  color.RGBA `json:"color"`
	Eraser bool       `json:"eraser"`
}

// PhotoProcessOptions configures paper background removal and recoloring.
type PhotoProcessOptions struct {
	Threshold  float64        // 0.0 to 1.0; luminance above this threshold becomes transparent
	Contrast   float64        // >= 1.0; enhances stroke contrast
	InkMode    InkColorMode   // InkOriginal, InkBlack, InkBlue, InkRed
	Crop       NormalizedRect // Crop window inside source image [0..1]
	EnhanceInk bool           // If true, applies EnhanceSignatureInk after background removal
}

func DefaultPhotoProcessOptions() PhotoProcessOptions {
	return PhotoProcessOptions{
		Threshold: 0.80,
		Contrast:  1.5,
		InkMode:   InkBlack,
		Crop:      DefaultNormalizedRect(),
	}
}

func buildAlphaLUT(thresh, contrast float64) [1025]uint8 {
	var lut [1025]uint8
	invContrast := 1.0 / contrast
	for i := 0; i <= 1024; i++ {
		lum := float64(i) / 1024.0
		if lum >= thresh {
			continue
		}
		rawAlpha := (thresh - lum) / thresh
		alpha := math.Pow(rawAlpha, invContrast)
		if alpha > 1.0 {
			alpha = 1.0
		}
		if alpha <= 0.01 {
			continue
		}
		lut[i] = uint8(math.Round(alpha * 255.0))
	}
	return lut
}

func inkRGBForRemoveBG(mode InkColorMode) (uint8, uint8, uint8, bool) {
	switch mode {
	case InkBlack:
		return 31, 40, 34, true
	case InkBlue:
		return 29, 78, 216, true
	case InkRed:
		return 185, 28, 28, true
	default:
		return 0, 0, 0, false
	}
}

func clampCropRect(crop NormalizedRect, srcW, srcH int) (int, int, int, int) {
	if math.IsNaN(crop.X) || math.IsInf(crop.X, 0) ||
		math.IsNaN(crop.Y) || math.IsInf(crop.Y, 0) ||
		math.IsNaN(crop.W) || math.IsInf(crop.W, 0) ||
		math.IsNaN(crop.H) || math.IsInf(crop.H, 0) {
		return 0, 0, srcW, srcH
	}
	cropX := max(0, int(crop.X*float64(srcW)))
	cropY := max(0, int(crop.Y*float64(srcH)))
	cropW := int(crop.W * float64(srcW))
	cropH := int(crop.H * float64(srcH))
	if cropW <= 0 || cropX >= srcW {
		cropX, cropW = 0, srcW
	}
	if cropH <= 0 || cropY >= srcH {
		cropY, cropH = 0, srcH
	}
	if cropX+cropW > srcW {
		cropW = srcW - cropX
	}
	if cropY+cropH > srcH {
		cropH = srcH - cropY
	}
	return cropX, cropY, cropW, cropH
}

// RemoveBackground strips white/light paper background from an image,
// converting the paper to transparent alpha while keeping or recoloring ink strokes.
func RemoveBackground(src image.Image, opts PhotoProcessOptions) *image.NRGBA {
	if src == nil {
		return image.NewNRGBA(image.Rect(0, 0, 1, 1))
	}
	bounds := src.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return image.NewNRGBA(image.Rect(0, 0, 1, 1))
	}

	cropX, cropY, cropW, cropH := clampCropRect(opts.Crop, srcW, srcH)

	dst := image.NewNRGBA(image.Rect(0, 0, cropW, cropH))

	thresh := opts.Threshold
	if math.IsNaN(thresh) || math.IsInf(thresh, 0) || thresh <= 0 {
		thresh = 0.80
	}
	contrast := opts.Contrast
	if math.IsNaN(contrast) || math.IsInf(contrast, 0) || contrast < 1.0 {
		contrast = 1.0
	}

	lut := buildAlphaLUT(thresh, contrast)
	tintR, tintG, tintB, useTint := inkRGBForRemoveBG(opts.InkMode)
	startX := bounds.Min.X + cropX
	startY := bounds.Min.Y + cropY

	switch s := src.(type) {
	case *image.NRGBA:
		for y := 0; y < cropH; y++ {
			srcRow := s.PixOffset(startX, startY+y)
			dstRow := y * dst.Stride
			for x := 0; x < cropW; x++ {
				so := srcRow + x*4
				a := s.Pix[so+3]
				if a == 0 {
					continue
				}
				r, g, b := s.Pix[so], s.Pix[so+1], s.Pix[so+2]
				lumIdx := (306*int(r) + 601*int(g) + 117*int(b) + 127) / 255
				alphaByte := lut[lumIdx]
				outAlpha := uint8((int(alphaByte)*int(a) + 127) / 255)
				if outAlpha == 0 {
					continue
				}
				do := dstRow + x*4
				if useTint {
					dst.Pix[do] = tintR
					dst.Pix[do+1] = tintG
					dst.Pix[do+2] = tintB
				} else {
					dst.Pix[do] = r
					dst.Pix[do+1] = g
					dst.Pix[do+2] = b
				}
				dst.Pix[do+3] = outAlpha
			}
		}

	case *image.RGBA:
		for y := 0; y < cropH; y++ {
			srcRow := s.PixOffset(startX, startY+y)
			dstRow := y * dst.Stride
			for x := 0; x < cropW; x++ {
				so := srcRow + x*4
				a := s.Pix[so+3]
				if a == 0 {
					continue
				}
				r, g, b := s.Pix[so], s.Pix[so+1], s.Pix[so+2]
				if a != 255 {
					ai := int(a)
					r = uint8(min((int(r)*255+ai/2)/ai, 255))
					g = uint8(min((int(g)*255+ai/2)/ai, 255))
					b = uint8(min((int(b)*255+ai/2)/ai, 255))
				}
				lumIdx := (306*int(r) + 601*int(g) + 117*int(b) + 127) / 255
				alphaByte := lut[lumIdx]
				outAlpha := uint8((int(alphaByte)*int(a) + 127) / 255)
				if outAlpha == 0 {
					continue
				}
				do := dstRow + x*4
				if useTint {
					dst.Pix[do] = tintR
					dst.Pix[do+1] = tintG
					dst.Pix[do+2] = tintB
				} else {
					dst.Pix[do] = r
					dst.Pix[do+1] = g
					dst.Pix[do+2] = b
				}
				dst.Pix[do+3] = outAlpha
			}
		}

	case *image.YCbCr:
		for y := 0; y < cropH; y++ {
			sy := startY + y
			dstRow := y * dst.Stride
			for x := 0; x < cropW; x++ {
				sx := startX + x
				yv := s.Y[s.YOffset(sx, sy)]
				if useTint {
					lumIdx := (int(yv)*1024 + 127) / 255
					alphaByte := lut[lumIdx]
					if alphaByte == 0 {
						continue
					}
					do := dstRow + x*4
					dst.Pix[do] = tintR
					dst.Pix[do+1] = tintG
					dst.Pix[do+2] = tintB
					dst.Pix[do+3] = alphaByte
					continue
				}
				co := s.COffset(sx, sy)
				r, g, b := color.YCbCrToRGB(yv, s.Cb[co], s.Cr[co])
				lumIdx := (306*int(r) + 601*int(g) + 117*int(b) + 127) / 255
				alphaByte := lut[lumIdx]
				if alphaByte == 0 {
					continue
				}
				do := dstRow + x*4
				dst.Pix[do] = r
				dst.Pix[do+1] = g
				dst.Pix[do+2] = b
				dst.Pix[do+3] = alphaByte
			}
		}

	default:
		for y := 0; y < cropH; y++ {
			dstRow := y * dst.Stride
			for x := 0; x < cropW; x++ {
				r, g, b, a := src.At(startX+x, startY+y).RGBA()
				if a == 0 {
					continue
				}
				r8 := uint8(min((r*255+a/2)/a, 255))
				g8 := uint8(min((g*255+a/2)/a, 255))
				b8 := uint8(min((b*255+a/2)/a, 255))
				lumIdx := (306*int(r8) + 601*int(g8) + 117*int(b8) + 127) / 255
				alphaByte := lut[lumIdx]
				outAlpha := uint8((int(alphaByte)*int(a>>8) + 127) / 255)
				if outAlpha == 0 {
					continue
				}
				do := dstRow + x*4
				if useTint {
					dst.Pix[do] = tintR
					dst.Pix[do+1] = tintG
					dst.Pix[do+2] = tintB
				} else {
					dst.Pix[do] = r8
					dst.Pix[do+1] = g8
					dst.Pix[do+2] = b8
				}
				dst.Pix[do+3] = outAlpha
			}
		}
	}

	if opts.EnhanceInk {
		return EnhanceSignatureInk(dst)
	}
	return dst
}

// AutoTrimAlphaBounds crops away transparent borders from an NRGBA image.
func AutoTrimAlphaBounds(src *image.NRGBA, alphaMin uint8) *image.NRGBA {
	if src == nil {
		return image.NewNRGBA(image.Rect(0, 0, 1, 1))
	}
	bounds := src.Bounds()
	w := bounds.Dx()
	h := bounds.Dy()
	if w <= 0 || h <= 0 {
		return src
	}

	minX, minY := w, h
	maxX, maxY := -1, -1

	for y := 0; y < h; y++ {
		rowOff := src.PixOffset(bounds.Min.X, bounds.Min.Y+y)
		for x := 0; x < w; x++ {
			if src.Pix[rowOff+x*4+3] > alphaMin {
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
		return image.NewNRGBA(image.Rect(0, 0, 1, 1))
	}

	const pad = 2
	minX = max(0, minX-pad)
	minY = max(0, minY-pad)
	maxX = min(w-1, maxX+pad)
	maxY = min(h-1, maxY+pad)

	trimmedW := maxX - minX + 1
	trimmedH := maxY - minY + 1
	dst := image.NewNRGBA(image.Rect(0, 0, trimmedW, trimmedH))
	rowBytes := trimmedW * 4

	for y := 0; y < trimmedH; y++ {
		srcOff := src.PixOffset(bounds.Min.X+minX, bounds.Min.Y+minY+y)
		dstOff := y * dst.Stride
		copy(dst.Pix[dstOff:dstOff+rowBytes], src.Pix[srcOff:srcOff+rowBytes])
	}

	return dst
}
