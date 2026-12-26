package photo

import (
	"bufio"
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math"
	"os"
)

// recoveryKnee is the JPEG luminance where recovery starts to bend the camera's tone curve.
// Everything darker keeps the camera's rendering exactly.
const recoveryKnee = 0.35

// recovered returns the tone curve with its shoulder stretched over more of the scene. The
// camera's curve reaches white headroom stops below sensor saturation. The recovered curve
// follows it up to the knee and blends toward a longer shoulder that reaches white at
// sensor saturation. Recovery only lowers the original curve.
func (r *response) recovered(amount, headroom, whiteX float64) *response {
	out := *r
	kneeY := math.Log2(recoveryKnee)
	kneeX := r.inverse(kneeY)
	span := whiteX - kneeX
	if amount <= 0 || headroom <= 0 || span <= 0 {
		return &out
	}
	rise := -kneeY
	// Limit the entry slope of the cubic so a steep film curve cannot use
	// up the entire output range before the last stop of measured detail.
	enter := min((r.at(kneeX+toneStep)-r.at(kneeX-toneStep))/(2*toneStep)*span, 1.5*rise)
	arrive := 0.85 * rise
	for i := range out.y {
		x := toneMin + float64(i)*toneStep
		if x <= kneeX || x >= whiteX {
			continue
		}
		t := (x - kneeX) / span
		t2, t3 := t*t, t*t*t
		shoulder := (2*t3-3*t2+1)*kneeY + (t3-2*t2+t)*enter + (t3-t2)*arrive
		out.y[i] += amount * min(shoulder-r.y[i], 0)
	}
	return &out
}

// response returns the tone curve the SDR rendition of a recipe follows.
func (a *Analysis) response(recipe Recipe) *response {
	if recipe.Recover == 0 {
		return a.resp
	}
	return a.resp.recovered(recipe.Recover, a.SceneHeadroom, a.whiteStops)
}

// recoveryColor places a color at the recovered luminance, reducing chroma toward neutral
// only as far as needed to fit linear sRGB. Clipping channels independently can flatten texture.
func recoveryColor(c [3]float32, target float32) [3]float32 {
	y := luma(c[0], c[1], c[2])
	if y <= 1e-6 {
		return [3]float32{target, target, target}
	}
	lo, hi := min(c[0], c[1], c[2]), max(c[0], c[1], c[2])
	scale := target / y
	if lo < 0 {
		scale = min(scale, target/(y-lo))
	}
	if hi > y {
		scale = min(scale, (1-target)/(hi-y))
	}
	return [3]float32{
		target + (c[0]-y)*scale,
		target + (c[1]-y)*scale,
		target + (c[2]-y)*scale,
	}
}

func recoveryWeight(top float32) float32 {
	lo, hi := srgbToLinear[204], srgbToLinear[245]
	t := min(max((top-lo)/(hi-lo), 0), 1)
	return t * t * (3 - 2*t)
}

// writeRecovered develops the whole frame for a standalone RAF. With a sidecar it
// preserves the camera rendering outside the highlight shoulder.
func (a *Analysis) writeRecovered(curve *response, amount float32, fine *detail, out string) error {
	standalone := a.JPEG == a.RAF
	film := a.custom
	if film == nil {
		film = lookFor(a.Camera.Fuji.FilmMode)
	}
	w, h := a.jw, a.jh
	var ycc *image.YCbCr
	var s *sdr
	var fill []float32
	if !standalone {
		var err error
		ycc, err = decodeJPEG(a.JPEG)
		if err != nil {
			return err
		}
		s = blockSDR(ycc, blockSize)
		// fill is the weight of the RAW rendering in each block.
		fill = make([]float32, w*h)
		for i := range fill {
			top := max(s.RGB.Pix[i*3], s.RGB.Pix[i*3+1], s.RGB.Pix[i*3+2])
			fill[i] = max(recoveryWeight(top), min(s.Clip[i]*4, 1))
		}
		// Widening the weight keeps the camera JPEG's clipped edge out of the transition.
		for i, v := range boxBlur(fill, w, h, 2) {
			fill[i] = max(fill[i], min(v*1.5, 1))
		}
	}
	cx, cy := float64(w)/2, float64(h)/2
	norm2 := cx*cx + cy*cy
	vignette := func(x, y float64) float64 {
		dx, dy := x-cx, y-cy
		r2 := (dx*dx + dy*dy) / norm2
		return a.resp.vignette[0]*r2 + a.resp.vignette[1]*r2*r2
	}
	lookCeiling := a.resp.inverse(math.Log2(0.80))
	render := func(c, jpegColor [3]float32, clipped float32, stops float64) [3]float32 {
		lum := min(math.Log2(float64(max(luma(c[0], c[1], c[2]), 1e-6))), a.whiteStops) + stops
		target := min(float32(math.Exp2(curve.at(lum))), 1)
		if standalone {
			// Saturated channels have unreliable ratios. Fade their color to
			// neutral while retaining luminance from the remaining channels.
			jpegColor = [3]float32{target, target, target}
		}
		if clipped == 1 {
			return recoveryColor(jpegColor, target)
		}
		// The look was fitted only on unclipped samples. Keep the RAW channel ratios when
		// moving into that range, then restore luminance after applying the look.
		brightest := math.Log2(float64(max(c[0], c[1], c[2], 1e-6)))
		if film != nil {
			t := film.apply(a.resp.toned(c, min(stops, lookCeiling-brightest)))
			c = [3]float32{decodeSRGB(t[0]), decodeSRGB(t[1]), decodeSRGB(t[2])}
		}
		rawColor := recoveryColor(c, target)
		if clipped > 0 {
			fallback := recoveryColor(jpegColor, target)
			for k := range rawColor {
				rawColor[k] += clipped * (fallback[k] - rawColor[k])
			}
		}
		return rawColor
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
				lum := min(math.Log2(float64(max(a.rawLum[i], 1e-6))), a.whiteStops) + stops
				p := plan.Pix[i*5:]
				if !standalone {
					p[0] = float32(math.Exp2(curve.at(lum) - a.resp.at(lum)))
					p[1] = fill[i]
				}
				clipped := a.raw.Pix[i*4+3]
				if fine != nil {
					qx, qy := a.warp.at(float64(x), float64(y))
					p[2] = float32(qx*blockSize + (blockSize-1)/2.0)
					p[3] = float32(qy*blockSize + (blockSize-1)/2.0)
					p[4] = clipped
					continue
				}
				c := render([3]float32(a.raw.Pix[i*4:i*4+3]), [3]float32(s.RGB.Pix[i*3:i*3+3]), clipped, stops)
				copy(p[2:5], c[:])
			}
		}
	})

	b := image.Rect(0, 0, a.Width, a.Height)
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
				var jpegColor [3]float32
				weight := float32(1)
				if !standalone {
					yi, ci := ycc.YOffset(x, y), ycc.COffset(x, y)
					r8, g8, b8 := color.YCbCrToRGB(ycc.Y[yi], ycc.Cb[ci], ycc.Cr[ci])
					jpegColor = [3]float32{srgbToLinear[r8], srgbToLinear[g8], srgbToLinear[b8]}
					top := max(jpegColor[0], jpegColor[1], jpegColor[2])
					weight = amount * min(max(v[1], 0), recoveryWeight(top))
				}
				keep := (1 - weight) * max(v[0], 0)
				var c [3]float32
				switch {
				case weight == 0:
				case fine != nil:
					c = render(fine.at(v[2], v[3]), jpegColor, min(max(v[4], 0), 1), vignette(tx.at, ty.at))
				default:
					c = [3]float32(v[2:5])
				}
				o := img.Pix[img.PixOffset(x, y):]
				for k := range c {
					o[k] = uint8(encodeSRGB(jpegColor[k]*keep+c[k]*weight)*255 + 0.5)
				}
				o[3] = 255
			}
		}
	})

	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, img, new(jpeg.Options{Quality: 95})); err != nil {
		return err
	}
	source, err := os.Open(a.JPEG)
	if err != nil {
		return err
	}
	defer source.Close()
	reader, err := cameraJPEG(source)
	if err != nil {
		return err
	}
	original, err := io.ReadAll(io.LimitReader(reader, 1<<17))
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
	if standalone {
		setDimensions(exifBlock(original), a.Width, a.Height)
	}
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
