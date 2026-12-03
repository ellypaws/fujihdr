package photo

import (
	"math"
	"runtime"
	"sync"
	"sync/atomic"
)

// raster is a float32 image with C interleaved channels.
type raster struct {
	W, H, C int
	Pix     []float32
}

func newRaster(w, h, c int) raster {
	return raster{W: w, H: h, C: c, Pix: make([]float32, w*h*c)}
}

// sample reads channel c at a fractional position with bilinear interpolation, clamped to the edge.
func (r raster) sample(x, y float64, c int) float32 {
	x = min(max(x, 0), float64(r.W-1))
	y = min(max(y, 0), float64(r.H-1))
	x0, y0 := int(x), int(y)
	x1, y1 := min(x0+1, r.W-1), min(y0+1, r.H-1)
	fx, fy := float32(x-float64(x0)), float32(y-float64(y0))
	p := func(xx, yy int) float32 { return r.Pix[(yy*r.W+xx)*r.C+c] }
	top := p(x0, y0)*(1-fx) + p(x1, y0)*fx
	bottom := p(x0, y1)*(1-fx) + p(x1, y1)*fx
	return top*(1-fy) + bottom*fy
}

// rows runs fn over [0, h) in spans shared out among the CPUs. The spans are short and handed
// out as workers free up, so rows that cost more than others do not hold one worker back.
func rows(h int, fn func(y0, y1 int)) {
	workers := min(runtime.GOMAXPROCS(0), h)
	span := max(h/(workers*16), 1)
	var next atomic.Int64
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for {
				y0 := int(next.Add(int64(span))) - span
				if y0 >= h {
					return
				}
				fn(y0, min(y0+span, h))
			}
		})
	}
	wg.Wait()
}

// boxBlur averages a single-channel image over a square of the given radius.
func boxBlur(src []float32, w, h, radius int) []float32 {
	tmp := make([]float32, len(src))
	out := make([]float32, len(src))
	rows(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			row := src[y*w : (y+1)*w]
			var sum float32
			var n int
			for x := 0; x < min(radius, w); x++ {
				sum += row[x]
				n++
			}
			for x := range w {
				if x+radius < w {
					sum += row[x+radius]
					n++
				}
				if x-radius-1 >= 0 {
					sum -= row[x-radius-1]
					n--
				}
				tmp[y*w+x] = sum / float32(n)
			}
		}
	})
	rows(w, func(x0, x1 int) {
		for x := x0; x < x1; x++ {
			var sum float32
			var n int
			for y := 0; y < min(radius, h); y++ {
				sum += tmp[y*w+x]
				n++
			}
			for y := range h {
				if y+radius < h {
					sum += tmp[(y+radius)*w+x]
					n++
				}
				if y-radius-1 >= 0 {
					sum -= tmp[(y-radius-1)*w+x]
					n--
				}
				out[y*w+x] = sum / float32(n)
			}
		}
	})
	return out
}

// shrink averages a single-channel image over n by n blocks.
func shrink(src []float32, w, h, n int) ([]float32, int, int) {
	ow, oh := w/n, h/n
	out := make([]float32, ow*oh)
	for y := range oh {
		for x := range ow {
			var sum float32
			for dy := range n {
				for dx := range n {
					sum += src[(y*n+dy)*w+x*n+dx]
				}
			}
			out[y*ow+x] = sum / float32(n*n)
		}
	}
	return out, ow, oh
}

const (
	lumaR = 0.2126
	lumaG = 0.7152
	lumaB = 0.0722
)

func luma(r, g, b float32) float32 {
	return lumaR*r + lumaG*g + lumaB*b
}

func log2f(v float32) float32 {
	return float32(math.Log2(float64(v)))
}
