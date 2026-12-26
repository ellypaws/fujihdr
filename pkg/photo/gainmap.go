package photo

import (
	"bufio"
	"image"
	"image/jpeg"
	"math"
	"os"
)

// gainMapScale is how many camera JPEG pixels one gain map pixel covers per side.
const gainMapScale = 2

// rawSaturation is the log2 RAW luminance of a neutral patch at sensor saturation.
const rawSaturation = 0.0

// gainPlan is the gain map before encoding: stops of boost per gain map pixel.
type gainPlan struct {
	W, H  int
	Stops []float32
	Max   float32
}

// planGain computes the boost for every gain map pixel from aligned RAW block luminance.
// jw and jh are the block grid dimensions and fullW and fullH the camera JPEG's.
func planGain(rawLum []float32, jw, jh, fullW, fullH int, resp *response, recipe Recipe) gainPlan {
	lift := resp.lift(recipe.Strength)
	liftAt := func(x float64) float64 {
		p := min(max((x-toneMin)/toneStep, 0), float64(toneBins-1))
		i := min(int(p), toneBins-2)
		f := p - float64(i)
		return lift[i]*(1-f) + lift[i+1]*f
	}
	limit := recipe.HeadroomStops
	// Above three quarters of the headroom the boost eases toward the limit instead of hitting it.
	knee := 0.75 * limit
	soften := func(stops float64) float64 {
		if stops <= knee {
			return stops
		}
		room := limit - knee
		return knee + room*(1-math.Exp(-(stops-knee)/room))
	}

	blocks := raster{W: jw, H: jh, C: 1, Pix: make([]float32, jw*jh)}
	cx, cy := float64(jw)/2, float64(jh)/2
	norm2 := cx*cx + cy*cy
	rows(jh, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := range jw {
				dx, dy := float64(x)-cx, float64(y)-cy
				r2 := (dx*dx + dy*dy) / norm2
				l := min(math.Log2(float64(max(rawLum[y*jw+x], 1e-6))), rawSaturation)
				l += resp.vignette[0]*r2 + resp.vignette[1]*r2*r2
				blocks.Pix[y*jw+x] = float32(soften(liftAt(l)))
			}
		}
	})

	g := gainPlan{W: fullW / gainMapScale, H: fullH / gainMapScale}
	g.Stops = make([]float32, g.W*g.H)
	// Match pixel centers across the entire frame, including partial edge blocks.
	ratioX, ratioY := float64(fullW)/float64(g.W)/blockSize, float64(fullH)/float64(g.H)/blockSize
	rows(g.H, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := range g.W {
				g.Stops[y*g.W+x] = blocks.sample((float64(x)+0.5)*ratioX-0.5, (float64(y)+0.5)*ratioY-0.5, 0)
			}
		}
	})
	for _, v := range g.Stops {
		g.Max = max(g.Max, v)
	}
	return g
}

// write encodes the plan as an 8-bit grayscale JPEG that spans 0 to Max stops linearly.
func (g gainPlan) write(path string) error {
	img := image.NewGray(image.Rect(0, 0, g.W, g.H))
	scale := 255 / g.Max
	for i, v := range g.Stops {
		img.Pix[i] = uint8(v*scale + 0.5)
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	if err := jpeg.Encode(w, img, new(jpeg.Options{Quality: 95})); err != nil {
		f.Close()
		return err
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
