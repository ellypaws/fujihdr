package photo

import (
	"errors"
	"fmt"
	"math"
	"slices"
)

// warp maps a position in the camera JPEG's block grid to the RAW block grid. The camera crops
// the sensor and corrects lens distortion, so the mapping is a shift plus a scale that varies
// with the squared distance from the JPEG center, plus a smooth field for what that leaves.
type warp struct {
	cx, cy, norm float64
	tx, ty       float64
	// k scales the offset from center: k[0] + k[1] r² + k[2] r⁴, r in half diagonals.
	k [3]float64
	// field holds the leftover displacement at each lattice node, x then y.
	field lattice

	// RMS is the residual in blocks, measured on patches the fit did not use.
	RMS     float64
	Patches int
}

// lattice is a regular grid of two-component values over the JPEG block grid.
type lattice struct {
	cols, rows     int
	x0, y0, dx, dy float64
	v              []float64
}

func (l lattice) at(x, y float64) (float64, float64) {
	if l.v == nil {
		return 0, 0
	}
	gx := min(max((x-l.x0)/l.dx, 0), float64(l.cols-1))
	gy := min(max((y-l.y0)/l.dy, 0), float64(l.rows-1))
	c0, r0 := min(int(gx), l.cols-2), min(int(gy), l.rows-2)
	fx, fy := gx-float64(c0), gy-float64(r0)
	mix := func(o int) float64 {
		a, b := l.v[(r0*l.cols+c0)*2+o], l.v[(r0*l.cols+c0+1)*2+o]
		c, d := l.v[((r0+1)*l.cols+c0)*2+o], l.v[((r0+1)*l.cols+c0+1)*2+o]
		return (a*(1-fx)+b*fx)*(1-fy) + (c*(1-fx)+d*fx)*fy
	}
	return mix(0), mix(1)
}

func (w warp) at(x, y float64) (float64, float64) {
	dx, dy := x-w.cx, y-w.cy
	r2 := (dx*dx + dy*dy) / (w.norm * w.norm)
	s := w.k[0] + w.k[1]*r2 + w.k[2]*r2*r2
	fx, fy := w.field.at(x, y)
	return x + w.tx + s*dx + fx, y + w.ty + s*dy + fy
}

// structure removes tone and exposure from a luminance plane and keeps the local detail a
// JPEG and its RAW share: log luminance minus its local mean.
func structure(lum []float32, w, h, radius int) []float32 {
	out := make([]float32, len(lum))
	for i, v := range lum {
		out[i] = log2f(max(v, 1e-4))
	}
	blur := boxBlur(out, w, h, radius)
	for i := range out {
		out[i] -= blur[i]
	}
	return out
}

type match struct {
	x, y   float64
	dx, dy float64
	score  float64
	// col and row locate the patch on its lattice.
	col, row int
}

type plane struct {
	pix  []float32
	w, h int
}

// matchPatch finds the offset near (gx, gy) at which the patch of a centered on (cx, cy) best
// correlates with b.
func matchPatch(a, b plane, cx, cy, half, gx, gy, search int) (match, bool) {
	if cx-half < 0 || cy-half < 0 || cx+half >= a.w || cy+half >= a.h {
		return match{}, false
	}
	side := 2*half + 1
	n := float64(side * side)
	var sumA, sumAA float64
	for y := cy - half; y <= cy+half; y++ {
		for _, v := range a.pix[y*a.w+cx-half : y*a.w+cx+half+1] {
			sumA += float64(v)
			sumAA += float64(v) * float64(v)
		}
	}
	varA := sumAA - sumA*sumA/n
	if varA/n < 1e-4 {
		return match{}, false
	}

	width := 2*search + 1
	scores := make([]float64, width*width)
	best, bestAt := -2.0, -1
	for oy := -search; oy <= search; oy++ {
		for ox := -search; ox <= search; ox++ {
			bx, by := cx+gx+ox, cy+gy+oy
			at := (oy+search)*width + ox + search
			scores[at] = -2
			if bx-half < 0 || by-half < 0 || bx+half >= b.w || by+half >= b.h {
				continue
			}
			var sumB, sumBB, sumAB float64
			for y := -half; y <= half; y++ {
				ra := a.pix[(cy+y)*a.w+cx-half : (cy+y)*a.w+cx+half+1]
				rb := b.pix[(by+y)*b.w+bx-half : (by+y)*b.w+bx+half+1]
				for i, va := range ra {
					vb := float64(rb[i])
					sumB += vb
					sumBB += vb * vb
					sumAB += float64(va) * vb
				}
			}
			varB := sumBB - sumB*sumB/n
			if varB <= 0 {
				continue
			}
			score := (sumAB - sumA*sumB/n) / math.Sqrt(varA*varB)
			scores[at] = score
			if score > best {
				best, bestAt = score, at
			}
		}
	}
	if bestAt < 0 {
		return match{}, false
	}
	ox, oy := bestAt%width-search, bestAt/width-search
	if ox == -search || ox == search || oy == -search || oy == search {
		return match{}, false
	}
	// A parabola through the peak and its neighbors gives the sub-block offset.
	vertex := func(lo, mid, hi float64) float64 {
		d := lo - 2*mid + hi
		if lo < -1 || hi < -1 || d >= 0 {
			return 0
		}
		return min(max(0.5*(lo-hi)/d, -0.5), 0.5)
	}
	fx := vertex(scores[bestAt-1], best, scores[bestAt+1])
	fy := vertex(scores[bestAt-width], best, scores[bestAt+width])
	return match{
		x: float64(cx), y: float64(cy),
		dx: float64(gx+ox) + fx, dy: float64(gy+oy) + fy,
		score: best,
	}, true
}

// patchGrid lays cols by rows patch centers over an image, each half blocks from the edge at least.
func patchGrid(w, h, cols, rows_, half int) lattice {
	return lattice{
		cols: cols, rows: rows_,
		x0: float64(half), y0: float64(half),
		dx: float64(w-1-2*half) / float64(cols-1), dy: float64(h-1-2*half) / float64(rows_-1),
	}
}

// matchGrid matches a patch at every node of g, each searched around guess.
func matchGrid(a, b plane, g lattice, half, search int, guess func(x, y float64) (float64, float64)) []match {
	found := make([]match, g.cols*g.rows)
	ok := make([]bool, g.cols*g.rows)
	rows(g.rows, func(r0, r1 int) {
		for r := r0; r < r1; r++ {
			for c := range g.cols {
				cx := int(math.Round(g.x0 + float64(c)*g.dx))
				cy := int(math.Round(g.y0 + float64(r)*g.dy))
				gx, gy := guess(float64(cx), float64(cy))
				m, hit := matchPatch(a, b, cx, cy, half, int(math.Round(gx-float64(cx))), int(math.Round(gy-float64(cy))), search)
				m.col, m.row = c, r
				found[r*g.cols+c], ok[r*g.cols+c] = m, hit && m.score > 0.6
			}
		}
	})
	var out []match
	for i, m := range found {
		if ok[i] {
			out = append(out, m)
		}
	}
	return out
}

// leftover builds the smooth field of what the radial model misses at each node of g.
// Each node takes the median of the matches around it, so a mismatched patch has no say.
func leftover(w warp, ms []match, g lattice) lattice {
	n := g.cols * g.rows
	raw := make([][2]float64, n)
	have := make([]bool, n)
	for _, m := range ms {
		qx, qy := w.at(m.x, m.y)
		ex, ey := m.x+m.dx-qx, m.y+m.dy-qy
		if math.Hypot(ex, ey) < 4 {
			raw[m.row*g.cols+m.col], have[m.row*g.cols+m.col] = [2]float64{ex, ey}, true
		}
	}
	median := make([][2]float64, n)
	for r := range g.rows {
		for c := range g.cols {
			for reach := 1; ; reach++ {
				var xs, ys []float64
				for rr := max(r-reach, 0); rr <= min(r+reach, g.rows-1); rr++ {
					for cc := max(c-reach, 0); cc <= min(c+reach, g.cols-1); cc++ {
						if have[rr*g.cols+cc] {
							xs = append(xs, raw[rr*g.cols+cc][0])
							ys = append(ys, raw[rr*g.cols+cc][1])
						}
					}
				}
				if len(xs) >= 5 || reach >= max(g.cols, g.rows) {
					if len(xs) > 0 {
						slices.Sort(xs)
						slices.Sort(ys)
						median[r*g.cols+c] = [2]float64{xs[len(xs)/2], ys[len(ys)/2]}
					}
					break
				}
			}
		}
	}
	g.v = make([]float64, n*2)
	for r := range g.rows {
		for c := range g.cols {
			var sx, sy, sw float64
			for rr := max(r-1, 0); rr <= min(r+1, g.rows-1); rr++ {
				for cc := max(c-1, 0); cc <= min(c+1, g.cols-1); cc++ {
					wgt := 1.0
					if rr == r && cc == c {
						wgt = 2
					}
					sx += wgt * median[rr*g.cols+cc][0]
					sy += wgt * median[rr*g.cols+cc][1]
					sw += wgt
				}
			}
			g.v[(r*g.cols+c)*2], g.v[(r*g.cols+c)*2+1] = sx/sw, sy/sw
		}
	}
	return g
}

// fitWarp solves for the warp by iteratively reweighted least squares. terms is how many of
// the k coefficients to fit.
func fitWarp(ms []match, cx, cy, norm float64, terms int) warp {
	w := warp{cx: cx, cy: cy, norm: norm}
	unknowns := 2 + terms
	weights := make([]float64, len(ms))
	for i, m := range ms {
		weights[i] = m.score
	}
	residual := func(m match) float64 {
		qx, qy := w.at(m.x, m.y)
		return math.Hypot(qx-m.x-m.dx, qy-m.y-m.dy)
	}
	for range 8 {
		// Normal equations over rows [1 0 X Xr² Xr⁴] and [0 1 Y Yr² Yr⁴], X and Y in half diagonals.
		var ata [5][5]float64
		var atb [5]float64
		for i, m := range ms {
			x, y := (m.x-cx)/norm, (m.y-cy)/norm
			r2 := x*x + y*y
			rowX := [5]float64{1, 0, x, x * r2, x * r2 * r2}
			rowY := [5]float64{0, 1, y, y * r2, y * r2 * r2}
			for p := range unknowns {
				for q := range unknowns {
					ata[p][q] += weights[i] * (rowX[p]*rowX[q] + rowY[p]*rowY[q])
				}
				atb[p] += weights[i] * (rowX[p]*m.dx + rowY[p]*m.dy)
			}
		}
		sol, ok := solve(ata, atb, unknowns)
		if !ok {
			break
		}
		w.tx, w.ty = sol[0], sol[1]
		for t := range terms {
			w.k[t] = sol[2+t] / norm
		}

		res := make([]float64, len(ms))
		for i, m := range ms {
			res[i] = residual(m)
		}
		sorted := slices.Sorted(slices.Values(res))
		delta := max(0.15, 2*sorted[len(sorted)/2])
		var sum float64
		w.Patches = 0
		for i, m := range ms {
			weights[i] = m.score
			if res[i] > delta {
				weights[i] *= delta / res[i]
			}
			if res[i] <= 2*delta {
				sum += res[i] * res[i]
				w.Patches++
			}
		}
		w.RMS = math.Sqrt(sum / float64(max(w.Patches, 1)))
	}
	return w
}

// solve does Gaussian elimination with partial pivoting on the leading n by n system.
func solve(a [5][5]float64, b [5]float64, n int) ([5]float64, bool) {
	for col := range n {
		pivot := col
		for r := col + 1; r < n; r++ {
			if math.Abs(a[r][col]) > math.Abs(a[pivot][col]) {
				pivot = r
			}
		}
		if math.Abs(a[pivot][col]) < 1e-12 {
			return b, false
		}
		a[col], a[pivot] = a[pivot], a[col]
		b[col], b[pivot] = b[pivot], b[col]
		for r := col + 1; r < n; r++ {
			f := a[r][col] / a[col][col]
			for c := col; c < n; c++ {
				a[r][c] -= f * a[col][c]
			}
			b[r] -= f * b[col]
		}
	}
	for col := n - 1; col >= 0; col-- {
		for c := col + 1; c < n; c++ {
			b[col] -= a[col][c] * b[c]
		}
		b[col] /= a[col][col]
	}
	return b, true
}

var errAlignment = errors.New("the camera JPEG and RAW could not be aligned")

// crops are the scales tried for the first estimate. The camera enlarges a crop of the frame
// by up to a tenth when it merges several frames, and patches only match at a similar scale.
var crops = [...]float64{0, -0.04, -0.08}

// matchThrough matches patches of the JPEG's structure against the RAW resampled through
// guess, which brings the two to the same scale, and returns the matches as offsets into the
// RAW itself.
func matchThrough(jpeg, rawLum plane, radius int, g lattice, half, search int, guess func(x, y float64) (float64, float64)) []match {
	src := raster{W: rawLum.w, H: rawLum.h, C: 1, Pix: rawLum.pix}
	seen := make([]float32, jpeg.w*jpeg.h)
	rows(jpeg.h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := range jpeg.w {
				qx, qy := guess(float64(x), float64(y))
				seen[y*jpeg.w+x] = src.sample(qx, qy, 0)
			}
		}
	})
	ra := plane{structure(seen, jpeg.w, jpeg.h, radius), jpeg.w, jpeg.h}
	ms := matchGrid(jpeg, ra, g, half, search, func(x, y float64) (float64, float64) { return x, y })
	for i, m := range ms {
		qx, qy := guess(m.x+m.dx, m.y+m.dy)
		ms[i].dx, ms[i].dy = qx-m.x, qy-m.y
	}
	return ms
}

// register finds the warp from the JPEG block grid to the RAW block grid from their luminance.
func register(jpegLum, rawLum plane) (warp, error) {
	w, err := registerGrid(jpegLum, rawLum, false)
	if err != nil && w.Patches < 24 {
		// Small in-focus subjects can fall between the regular sample points.
		return registerGrid(jpegLum, rawLum, true)
	}
	return w, err
}

func registerGrid(jpegLum, rawLum plane, dense bool) (warp, error) {
	const coarse = 4
	cols, lines, fineCols, fineRows := 10, 7, 24, 16
	if dense {
		cols, lines, fineCols, fineRows = 18, 12, 40, 26
	}
	js, jw, jh := shrink(jpegLum.pix, jpegLum.w, jpegLum.h, coarse)
	rs, rw, rh := shrink(rawLum.pix, rawLum.w, rawLum.h, coarse)
	ja := plane{structure(js, jw, jh, 6), jw, jh}
	cx, cy := float64(jw)/2, float64(jh)/2
	shiftX, shiftY := float64(rw-jw)/2, float64(rh-jh)/2
	var ms []match
	for _, k := range crops {
		found := matchThrough(ja, plane{rs, rw, rh}, 6, patchGrid(jw, jh, cols, lines, 20), 20, 10, func(x, y float64) (float64, float64) {
			return x + shiftX + k*(x-cx), y + shiftY + k*(y-cy)
		})
		if len(found) > len(ms) {
			ms = found
		}
	}
	if len(ms) < 8 {
		return warp{}, fmt.Errorf("%w: %d coarse matches", errAlignment, len(ms))
	}
	first := fitWarp(ms, cx, cy, math.Hypot(float64(jw), float64(jh))/2, 2)

	const half = 24
	ja = plane{structure(jpegLum.pix, jpegLum.w, jpegLum.h, 10), jpegLum.w, jpegLum.h}
	fine := patchGrid(jpegLum.w, jpegLum.h, fineCols, fineRows, half)
	ms = matchThrough(ja, rawLum, 10, fine, half, 6, func(x, y float64) (float64, float64) {
		qx, qy := first.at(x/coarse, y/coarse)
		return qx * coarse, qy * coarse
	})
	if len(ms) < 24 {
		return warp{}, fmt.Errorf("%w: %d fine matches", errAlignment, len(ms))
	}
	w := fitWarp(ms, float64(jpegLum.w)/2, float64(jpegLum.h)/2, math.Hypot(float64(jpegLum.w), float64(jpegLum.h))/2, 3)
	w.field = leftover(w, ms, fine)

	// Patches between the lattice nodes had no part in the fit, so they measure it honestly.
	validation := patchGrid(jpegLum.w, jpegLum.h, fineCols-1, fineRows-1, half+20)
	if dense {
		validation = lattice{cols: fine.cols - 1, rows: fine.rows - 1, x0: fine.x0 + fine.dx/2, y0: fine.y0 + fine.dy/2, dx: fine.dx, dy: fine.dy}
	}
	check := matchThrough(ja, rawLum, 10, validation, half, 3, w.at)
	errs := make([]float64, 0, len(check))
	for _, m := range check {
		qx, qy := w.at(m.x, m.y)
		errs = append(errs, math.Hypot(m.x+m.dx-qx, m.y+m.dy-qy))
	}
	slices.Sort(errs)
	errs = errs[:len(errs)*9/10]
	var sum float64
	for _, e := range errs {
		sum += e * e
	}
	w.Patches = len(errs)
	w.RMS = math.Sqrt(sum / float64(max(len(errs), 1)))
	if w.Patches < 24 || w.RMS > 0.8 {
		return w, fmt.Errorf("%w: %d check patches, %.2f px residual", errAlignment, w.Patches, w.RMS*blockSize)
	}
	return w, nil
}

// warpBins resamples RAW blocks onto the JPEG block grid and converts camera RGB to linear
// sRGB primaries. The result has four channels: RGB, then the clipped fraction.
func warpBins(pix []float32, rw, rh int, camToSRGB [9]float64, w warp, jw, jh int) raster {
	src := raster{W: rw, H: rh, C: 4, Pix: pix}
	out := newRaster(jw, jh, 4)
	var m [9]float32
	for i, v := range camToSRGB {
		m[i] = float32(v)
	}
	rows(jh, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := range jw {
				qx, qy := w.at(float64(x), float64(y))
				r, g, b := src.sample(qx, qy, 0), src.sample(qx, qy, 1), src.sample(qx, qy, 2)
				o := out.Pix[(y*jw+x)*4:]
				o[0] = m[0]*r + m[1]*g + m[2]*b
				o[1] = m[3]*r + m[4]*g + m[5]*b
				o[2] = m[6]*r + m[7]*g + m[8]*b
				o[3] = src.sample(qx, qy, 3)
			}
		}
	})
	return out
}
