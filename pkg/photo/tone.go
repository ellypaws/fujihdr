package photo

import (
	"errors"
	"math"
	"slices"
)

// The tone fit works on a grid over log2 RAW luminance, where 0 is sensor saturation.
const (
	toneMin  = -14.0
	toneMax  = 1.5
	toneStep = 1.0 / 8
	toneBins = int((toneMax-toneMin)/toneStep) + 1
)

// response is the camera's rendering measured from one photo: log2 of JPEG luminance for each
// log2 RAW luminance on the tone grid. It is monotonic.
type response struct {
	y [toneBins]float64
	// lo and hi bound the grid cells at() reads. During the fit they are the cells with enough
	// pixels behind them, afterwards the whole grid.
	lo, hi int
	// measuredLo and measuredHi are the RAW log2 luminances the photo itself covered.
	measuredLo, measuredHi float64
	// vignette is the gain the camera applied toward the corners, as stops per r² and r⁴.
	vignette [2]float64
	// spread is the median absolute deviation of JPEG luminance around the curve, in stops.
	spread float64
}

func (r *response) at(x float64) float64 {
	p := (x - toneMin) / toneStep
	p = min(max(p, float64(r.lo)), float64(r.hi))
	i := min(int(p), toneBins-2)
	f := p - float64(i)
	return r.y[i]*(1-f) + r.y[i+1]*f
}

// inverse returns the RAW log2 luminance that renders to JPEG log2 luminance y.
func (r *response) inverse(y float64) float64 {
	if y <= r.y[r.lo] {
		return toneMin + float64(r.lo)*toneStep
	}
	if y > r.y[r.hi] {
		return toneMin + float64(r.hi)*toneStep
	}
	offset, _ := slices.BinarySearch(r.y[r.lo+1:r.hi+1], y)
	i := r.lo + offset
	f := (y - r.y[i]) / (r.y[i+1] - r.y[i])
	return toneMin + (float64(i)+f)*toneStep
}

var errToneFit = errors.New("the RAW and camera JPEG do not follow a consistent tone curve")

// fitResponse measures the camera's tone curve from aligned JPEG and RAW block luminance.
// Blocks the sensor clipped are left out. Blocks the JPEG clipped stay in, since that plateau
// is part of the curve.
func fitResponse(jpegLum, rawLum, rawClip []float32, w, h int) (*response, error) {
	const yMin, yStep, yBins = -12.0, 1.0 / 32, 400
	r := new(response)
	cx, cy := float64(w)/2, float64(h)/2
	norm2 := cx*cx + cy*cy
	radius2 := func(i int) float64 {
		dx, dy := float64(i%w)-cx, float64(i/w)-cy
		return (dx*dx + dy*dy) / norm2
	}
	usable := func(i int) bool {
		return rawClip[i] == 0 && jpegLum[i] > 0 && rawLum[i] > 0
	}

	// The same exposures feed three curve fits and two vignette fits.
	logJPEG, logRAW := make([]float64, len(jpegLum)), make([]float64, len(rawLum))
	rows(h, func(y0, y1 int) {
		for i := y0 * w; i < y1*w; i++ {
			if usable(i) {
				logJPEG[i], logRAW[i] = math.Log2(float64(jpegLum[i])), math.Log2(float64(rawLum[i]))
			}
		}
	})
	for pass := range 3 {
		hist := make([]uint32, toneBins*yBins)
		for i := range jpegLum {
			if !usable(i) {
				continue
			}
			r2 := radius2(i)
			x := logRAW[i] + r.vignette[0]*r2 + r.vignette[1]*r2*r2
			xi := int(math.Round((x - toneMin) / toneStep))
			yi := int((logJPEG[i] - yMin) / yStep)
			if xi < 0 || xi >= toneBins || yi < 0 || yi >= yBins {
				continue
			}
			hist[xi*yBins+yi]++
		}

		var med, weight [toneBins]float64
		r.lo, r.hi = -1, -1
		for xi := range toneBins {
			var total uint32
			for _, c := range hist[xi*yBins : (xi+1)*yBins] {
				total += c
			}
			if total < 120 {
				continue
			}
			var run uint32
			for yi, c := range hist[xi*yBins : (xi+1)*yBins] {
				run += c
				if run*2 >= total {
					med[xi] = yMin + (float64(yi)+0.5)*yStep
					break
				}
			}
			weight[xi] = float64(total)
			if r.lo < 0 {
				r.lo = xi
			}
			r.hi = xi
		}
		if r.lo < 0 || r.hi-r.lo < 16 {
			return nil, errToneFit
		}
		// Cells inside the range without enough pixels take a value between their neighbors.
		for xi := r.lo + 1; xi < r.hi; xi++ {
			if weight[xi] > 0 {
				continue
			}
			next := xi + 1
			for weight[next] == 0 {
				next++
			}
			f := 1 / float64(next-xi+1)
			med[xi] = med[xi-1]*(1-f) + med[next]*f
			weight[xi] = 1
		}
		isotonic(med[r.lo:r.hi+1], weight[r.lo:r.hi+1])
		r.y = med

		if pass == 2 {
			break
		}
		r.vignette = fitVignette(r, logJPEG, logRAW, usable, radius2)
	}

	r.extend()

	// Spread of the JPEG around the fitted curve.
	var dev [200]uint32
	var n uint32
	for i := range jpegLum {
		if !usable(i) || i%7 != 0 {
			continue
		}
		r2 := radius2(i)
		x := logRAW[i] + r.vignette[0]*r2 + r.vignette[1]*r2*r2
		d := math.Abs(logJPEG[i] - r.at(x))
		dev[min(int(d*100), len(dev)-1)]++
		n++
	}
	var run uint32
	for i, c := range dev {
		run += c
		if run*2 >= n {
			r.spread = (float64(i) + 0.5) / 100
			break
		}
	}
	return r, nil
}

// fitVignette estimates how much brighter the JPEG gets toward the corners than the tone
// curve predicts, in stops of RAW exposure, from midtone blocks.
func fitVignette(r *response, logJPEG, logRAW []float64, usable func(int) bool, radius2 func(int) float64) [2]float64 {
	const rings = 20
	var sum, count [rings]float64
	lo, hi := math.Log2(0.04), math.Log2(0.45)
	for i, y := range logJPEG {
		if !usable(i) {
			continue
		}
		if y < lo || y > hi {
			continue
		}
		r2 := radius2(i)
		x := logRAW[i] + r.vignette[0]*r2 + r.vignette[1]*r2*r2
		ring := min(int(r2*rings), rings-1)
		sum[ring] += r.inverse(y) - x
		count[ring]++
	}
	// Least squares for offset + a r² + b r⁴ over ring means, weighted by pixel count.
	var ata [5][5]float64
	var atb [5]float64
	for ring := range rings {
		if count[ring] < 500 {
			continue
		}
		r2 := (float64(ring) + 0.5) / rings
		row := [3]float64{1, r2, r2 * r2}
		for p := range 3 {
			for q := range 3 {
				ata[p][q] += count[ring] * row[p] * row[q]
			}
			atb[p] += count[ring] * row[p] * sum[ring] / count[ring]
		}
	}
	sol, ok := solve(ata, atb, 3)
	if !ok {
		return r.vignette
	}
	return [2]float64{r.vignette[0] + sol[1], r.vignette[1] + sol[2]}
}

// isotonic replaces y with its weighted least squares non-decreasing fit.
func isotonic(y, weight []float64) {
	type block struct {
		sum, weight float64
		count       int
	}
	blocks := make([]block, 0, len(y))
	for i := range y {
		blocks = append(blocks, block{y[i] * weight[i], weight[i], 1})
		for len(blocks) > 1 {
			a, b := blocks[len(blocks)-2], blocks[len(blocks)-1]
			if a.sum/a.weight <= b.sum/b.weight {
				break
			}
			blocks = blocks[:len(blocks)-1]
			blocks[len(blocks)-1] = block{a.sum + b.sum, a.weight + b.weight, a.count + b.count}
		}
	}
	i := 0
	for _, b := range blocks {
		for range b.count {
			y[i] = b.sum / b.weight
			i++
		}
	}
}

// extend smooths the measured curve and continues it over the whole grid: straight on below
// the darkest measured cell, and above the brightest one a shoulder that eases into JPEG white.
func (r *response) extend() {
	lo, hi := r.lo, r.hi
	r.measuredLo, r.measuredHi = toneMin+float64(lo)*toneStep, toneMin+float64(hi)*toneStep
	smooth := r.y
	for i := lo; i <= hi; i++ {
		var sum, n float64
		for j := max(i-2, lo); j <= min(i+2, hi); j++ {
			sum += r.y[j]
			n++
		}
		smooth[i] = sum / n
	}
	r.y = smooth

	slopeLo := (r.y[lo+4] - r.y[lo]) / 4
	for i := lo - 1; i >= 0; i-- {
		r.y[i] = r.y[i+1] - slopeLo
	}
	// log2 luminance approaches 0 as exp(-rate x), matched to the slope at the last measured cell.
	slopeHi := max((r.y[hi]-r.y[hi-4])/4, 0)
	gap := -r.y[hi]
	for i := hi + 1; i < toneBins; i++ {
		if gap <= 1e-6 {
			r.y[i] = max(r.y[hi], 0)
			continue
		}
		r.y[i] = -gap * math.Exp(-slopeHi*float64(i-hi)/gap)
	}
	r.lo, r.hi = 0, toneBins-1
}

// lift returns how many stops above the JPEG the HDR rendition sits for each grid cell.
// Wherever the camera's curve rises by less than strength stops per stop of scene light above
// middle gray, the HDR rendition keeps rising at strength instead. At strength 1 highlights
// stay proportional to the scene.
func (r *response) lift(strength float64) (out [toneBins]float64) {
	gray := int(math.Ceil((r.inverse(math.Log2(0.18)) - toneMin) / toneStep))
	for i := max(gray, 1); i < toneBins; i++ {
		out[i] = out[i-1] + max(0, strength*toneStep-(r.y[i]-r.y[i-1]))
	}
	return out
}
