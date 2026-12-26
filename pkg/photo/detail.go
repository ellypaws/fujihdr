package photo

import (
	"context"
	"errors"

	"fujihdr/pkg/worker"
)

// detail is the RAW demosaiced at full resolution, over the sensor area the analysis blocks
// cover. Block x spans photosites 3x to 3x+2.
type detail struct {
	w, h int
	// pix holds white-balanced camera RGB, three little-endian uint16 per photosite.
	pix []byte
	// m takes stored values to linear sRGB where 1 is sensor saturation in green.
	m     [9]float32
	white [3]float32
}

// develop returns the demosaiced RAW, making it on first use, which takes several seconds.
func (a *Analysis) develop(ctx context.Context, w worker.Worker, scratch string) (*detail, error) {
	a.developing.Lock()
	defer a.developing.Unlock()
	if d := a.fine.Load(); d != nil {
		return d, nil
	}
	dev, err := w.Develop(ctx, a.RAF, scratch)
	if err != nil {
		return nil, err
	}
	if dev.Width < a.Camera.Width*blockSize || dev.Height < a.Camera.Height*blockSize {
		return nil, errors.New("the developed RAW does not cover the analysed area")
	}
	d := &detail{w: dev.Width, h: dev.Height, pix: dev.Pix}
	for i, v := range a.Camera.CamToSRGB {
		d.m[i] = float32(v / dev.GreenWhite)
	}
	for i, v := range a.Camera.WB {
		d.white[i] = float32(v * dev.GreenWhite)
	}
	a.fine.Store(d)
	return d, nil
}

// Develop demosaics the RAW ahead of rendering a recipe with Detail.
func (a *Analysis) Develop(ctx context.Context, w worker.Worker, scratch string) error {
	_, err := a.develop(ctx, w, scratch)
	return err
}

// Developed reports whether the demosaiced RAW is in memory.
func (a *Analysis) Developed() bool {
	return a.fine.Load() != nil
}

// Trim releases the demosaiced RAW, about 150 MB. It is made again when next needed.
func (a *Analysis) Trim() {
	a.fine.Store(nil)
}

// at returns linear sRGB at a fractional photosite position. It interpolates with a
// Catmull-Rom kernel and keeps the result within the four nearest photosites, so edges stay
// sharp without ringing.
func (d *detail) at(x, y float32) [3]float32 {
	x = min(max(x, 1), float32(d.w-3))
	y = min(max(y, 1), float32(d.h-3))
	x0, y0 := int(x), int(y)
	wx, wy := catmullRom(x-float32(x0)), catmullRom(y-float32(y0))

	var sum, lo, hi [3]float32
	lo = [3]float32{65535, 65535, 65535}
	for j := range 4 {
		at := ((y0-1+j)*d.w + x0 - 1) * 6
		p := d.pix[at : at+24]
		inner := j == 1 || j == 2
		for i := range 4 {
			weight := wx[i] * wy[j]
			for c := range 3 {
				v := float32(uint16(p[i*6+c*2]) | uint16(p[i*6+c*2+1])<<8)
				sum[c] += weight * v
				if inner && (i == 1 || i == 2) {
					lo[c], hi[c] = min(lo[c], v), max(hi[c], v)
				}
			}
		}
	}
	for c := range sum {
		sum[c] = min(max(sum[c], lo[c]), hi[c])
	}
	restoreChannels(sum[:], d.white)
	return [3]float32{
		d.m[0]*sum[0] + d.m[1]*sum[1] + d.m[2]*sum[2],
		d.m[3]*sum[0] + d.m[4]*sum[1] + d.m[5]*sum[2],
		d.m[6]*sum[0] + d.m[7]*sum[1] + d.m[8]*sum[2],
	}
}

// Green can saturate while the other white-balanced channels still measure
// changes in light. As in the X-T4 recovery path, use only surviving samples
// to estimate missing brightness, never lowering a saturated measurement.
// Taper confidence near each channel's own ceiling to avoid a hard contour.
func restoreChannels(rgb []float32, white [3]float32) {
	if rgb[0] < 0.97*white[0] && rgb[1] < 0.97*white[1] && rgb[2] < 0.97*white[2] {
		return
	}
	var lost [3]float32
	var sum, n float32
	for k, w := range white {
		if w <= 0 {
			return
		}
		lost[k] = min(max((rgb[k]/w-0.97)/0.025, 0), 1)
		sum += rgb[k] * (1 - lost[k])
		n += 1 - lost[k]
	}
	if n == 0 {
		// No unsaturated sample remains. Keep this region neutral at white.
		rgb[0] = max(white[0], white[1], white[2])
		rgb[1], rgb[2] = rgb[0], rgb[0]
		return
	}
	level := sum / n
	for k, v := range lost {
		rgb[k] += v * max(level-rgb[k], 0)
	}
}

// catmullRom returns the weights of the four samples around a position t of the way from the
// second to the third.
func catmullRom(t float32) [4]float32 {
	t2, t3 := t*t, t*t*t
	return [4]float32{
		(-t3 + 2*t2 - t) / 2,
		(3*t3 - 5*t2 + 2) / 2,
		(-3*t3 + 4*t2 + t) / 2,
		(t3 - t2) / 2,
	}
}
