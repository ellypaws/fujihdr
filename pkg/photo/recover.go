package photo

import (
	"bufio"
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"os"
)

// recoveryKnee is the JPEG luminance where recovery starts to bend the camera's tone curve.
// Everything darker keeps the camera's rendering exactly.
const recoveryKnee = 0.35

// recovered returns the tone curve with its shoulder stretched over more of the scene. The
// camera's curve reaches white headroom stops below sensor saturation. The recovered curve
// follows it up to the knee, then eases into white amount of the way further up, so at an
// amount of 1 only what saturated the sensor is white.
func (r *response) recovered(amount, headroom float64) *response {
	out := *r
	kneeY := math.Log2(recoveryKnee)
	kneeX := r.inverse(kneeY)
	whiteX := rawSaturation - (1-amount)*max(headroom, 0)
	span := whiteX - kneeX
	if amount <= 0 || span <= 0 {
		return &out
	}
	rise := -kneeY
	// A cubic from the knee to white, leaving the knee at the camera curve's own slope and
	// arriving at white still rising, so the brightest detail keeps some contrast.
	enter := min((r.at(kneeX+toneStep)-r.at(kneeX-toneStep))/(2*toneStep)*span, 3*rise)
	arrive := 0.35 * rise
	for i := range out.y {
		x := toneMin + float64(i)*toneStep
		switch {
		case x <= kneeX:
		case x >= whiteX:
			out.y[i] = 0
		default:
			t := (x - kneeX) / span
			t2, t3 := t*t, t*t*t
			out.y[i] = (2*t3-3*t2+1)*kneeY + (t3-2*t2+t)*enter + (t3-t2)*arrive
		}
	}
	return &out
}

// response returns the tone curve the SDR rendition of a recipe follows.
func (a *Analysis) response(recipe Recipe) *response {
	if recipe.Recover == 0 {
		return a.resp
	}
	return a.resp.recovered(recipe.Recover, a.SceneHeadroom)
}

// writeRecovered writes the SDR rendition that follows curve as a JPEG. Where the camera JPEG
// still holds detail it is darkened to the level curve gives, which keeps its color. Where the
// camera JPEG clipped, the picture comes from the RAW through curve and the film simulation's
// look: from fine when it is given, and from the analysis blocks otherwise.
func (a *Analysis) writeRecovered(curve *response, fine *detail, out string) error {
	ycc, err := decodeJPEG(a.JPEG)
	if err != nil {
		return err
	}
	s := blockSDR(ycc, blockSize)
	film := lookFor(a.Camera.Fuji.FilmMode)
	w, h := a.jw, a.jh

	// fill is the weight of the RAW rendering in each block.
	fill := make([]float32, w*h)
	for i := range fill {
		top := max(s.RGB.Pix[i*3], s.RGB.Pix[i*3+1], s.RGB.Pix[i*3+2])
		t := min(max((top-0.80)/(0.96-0.80), 0), 1)
		fill[i] = max(t*t*(3-2*t), min(s.Clip[i]*4, 1))
	}
	// Widening the weight keeps the camera JPEG's clipped edge out of the transition.
	for i, v := range boxBlur(fill, w, h, 2) {
		fill[i] = max(fill[i], min(v*1.5, 1))
	}

	cx, cy := float64(w)/2, float64(h)/2
	norm2 := cx*cx + cy*cy
	vignette := func(x, y float64) float64 {
		dx, dy := x-cx, y-cy
		r2 := (dx*dx + dy*dy) / norm2
		return a.resp.vignette[0]*r2 + a.resp.vignette[1]*r2*r2
	}
	// render puts a linear RAW color through curve and the look. Where the sensor clipped the
	// RAW color is wrong, so clipped parts go neutral.
	render := func(c [3]float32, clipped float32, stops float64) [3]float32 {
		lum := min(math.Log2(float64(max(luma(c[0], c[1], c[2]), 1e-6))), rawSaturation) + stops
		neutral := float32(math.Exp2(curve.at(lum)))
		t := film.apply(curve.toned(c, stops))
		for k := range t {
			t[k] = decodeSRGB(t[k])*(1-clipped) + neutral*clipped
		}
		return t
	}

	// plan holds, per block, the gain for the camera JPEG and the RAW rendering's weight. With
	// fine the rest is the photosite to read and how far the sensor clipped there. Without, it
	// is the RAW rendering itself in linear sRGB.
	plan := newRaster(w, h, 5)
	rows(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := range w {
				i := y*w + x
				stops := vignette(float64(x), float64(y))
				lum := min(math.Log2(float64(max(a.rawLum[i], 1e-6))), rawSaturation) + stops
				p := plan.Pix[i*5:]
				p[0] = float32(math.Exp2(curve.at(lum) - a.resp.at(lum)))
				p[1] = fill[i]
				clipped := min(a.raw.Pix[i*4+3]*2, 1)
				if fine != nil {
					qx, qy := a.warp.at(float64(x), float64(y))
					p[2] = float32(qx*blockSize + (blockSize-1)/2.0)
					p[3] = float32(qy*blockSize + (blockSize-1)/2.0)
					p[4] = clipped
					continue
				}
				c := render([3]float32(a.raw.Pix[i*4:i*4+3]), clipped, stops)
				copy(p[2:5], c[:])
			}
		}
	})

	b := ycc.Bounds()
	img := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	// Each JPEG pixel reads the plan between block centers, which sit at 3x+1 in pixels. The
	// outermost pixels lie beyond the last center and continue the slope.
	type tap struct {
		i int
		f float32
		// at is the pixel's position in blocks.
		at float64
	}
	taps := func(n, blocks int) []tap {
		out := make([]tap, n)
		for p := range out {
			q := (float64(p)+0.5)/blockSize - 0.5
			i := min(max(int(math.Floor(q)), 0), blocks-2)
			out[p] = tap{i, float32(q - float64(i)), q}
		}
		return out
	}
	xs, ys := taps(b.Dx(), w), taps(b.Dy(), h)
	rows(b.Dy(), func(y0, y1 int) {
		var v [5]float32
		for y := y0; y < y1; y++ {
			ty := ys[y]
			for x := range b.Dx() {
				tx := xs[x]
				p0, p1 := plan.Pix[(ty.i*w+tx.i)*5:], plan.Pix[((ty.i+1)*w+tx.i)*5:]
				for k := range 5 {
					top := p0[k]*(1-tx.f) + p0[5+k]*tx.f
					bottom := p1[k]*(1-tx.f) + p1[5+k]*tx.f
					v[k] = top*(1-ty.f) + bottom*ty.f
				}
				weight := min(max(v[1], 0), 1)
				keep := (1 - weight) * max(v[0], 0)
				var c [3]float32
				switch {
				case weight == 0:
				case fine != nil:
					c = render(fine.at(v[2], v[3]), min(max(v[4], 0), 1), vignette(tx.at, ty.at))
				default:
					c = [3]float32(v[2:5])
				}
				px, py := b.Min.X+x, b.Min.Y+y
				yi, ci := ycc.YOffset(px, py), ycc.COffset(px, py)
				r8, g8, b8 := color.YCbCrToRGB(ycc.Y[yi], ycc.Cb[ci], ycc.Cr[ci])
				o := img.Pix[img.PixOffset(x, y):]
				o[0] = uint8(encodeSRGB(srgbToLinear[r8]*keep+c[0]*weight)*255 + 0.5)
				o[1] = uint8(encodeSRGB(srgbToLinear[g8]*keep+c[1]*weight)*255 + 0.5)
				o[2] = uint8(encodeSRGB(srgbToLinear[b8]*keep+c[2]*weight)*255 + 0.5)
				o[3] = 255
			}
		}
	})

	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, img, &jpeg.Options{Quality: 95}); err != nil {
		return err
	}
	original, err := os.ReadFile(a.JPEG)
	if err != nil {
		return err
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(f, 1<<20)
	// The camera's EXIF goes in front, so orientation and capture data carry over.
	data := encoded.Bytes()
	bw.Write(data[:2])
	bw.Write(exifSegment(original))
	bw.Write(data[2:])
	if err := bw.Flush(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// exifSegment returns the APP1 EXIF segment of a JPEG file, marker included, or nil.
func exifSegment(data []byte) []byte {
	i := 2
	for i+4 <= len(data) && data[i] == 0xff && data[i+1] != 0xda {
		size := 2 + int(data[i+2])<<8 + int(data[i+3])
		if i+size > len(data) {
			break
		}
		if data[i+1] == 0xe1 && bytes.HasPrefix(data[i+4:i+size], []byte("Exif\x00\x00")) {
			return data[i : i+size]
		}
		i += size
	}
	return nil
}
