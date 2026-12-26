package photo

import (
	"embed"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"path"
	"strconv"
	"strings"
	"sync"
)

// The looks folder holds one fitted look per Fujifilm film mode code, written by FitLook.
//
//go:embed looks/*.look
var lookFiles embed.FS

// lookSize is the number of nodes along each axis of a look's color cube.
const lookSize = 17

const lookMagic = "LOOK"

// look is a film simulation's color rendering measured from RAW and JPEG pairs. Its input is a
// color that has been through the camera's tone curve channel by channel, and its output is
// the color the camera JPEG shows for it. Both are sRGB-encoded. The cube stores the
// difference between the two at each node, so an empty cube changes nothing.
type look struct {
	delta []float32
}

var looks = sync.OnceValue(func() map[int]*look {
	out := map[int]*look{}
	entries, _ := lookFiles.ReadDir("looks")
	for _, e := range entries {
		film, err := strconv.Atoi(strings.TrimSuffix(e.Name(), ".look"))
		if err != nil {
			continue
		}
		data, err := lookFiles.ReadFile(path.Join("looks", e.Name()))
		if err != nil {
			continue
		}
		if l, err := parseLook(data); err == nil {
			out[film] = l
		}
	}
	return out
})

// lookFor returns the look for a film mode code, or nil when none has been fitted. A nil look
// leaves colors as the tone curve made them.
func lookFor(filmMode int) *look {
	return looks()[filmMode]
}

// UseColors selects a fitted camera profile before the analysis is shared.
func (a *Analysis) UseColors(data []byte) {
	a.custom, _ = parseLook(data)
}

func ValidColors(data []byte) bool {
	_, err := parseLook(data)
	return err == nil
}

func parseLook(data []byte) (*look, error) {
	values := lookSize * lookSize * lookSize * 3
	if len(data) != 8+values*4 || string(data[:4]) != lookMagic || binary.LittleEndian.Uint32(data[4:]) != lookSize {
		return nil, errors.New("not a look file of the current size")
	}
	l := &look{delta: make([]float32, values)}
	for i := range l.delta {
		l.delta[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[8+i*4:]))
		if !(l.delta[i] >= -1 && l.delta[i] <= 1) {
			return nil, errors.New("invalid color adjustment")
		}
	}
	return l, nil
}

func (l *look) encode() []byte {
	data := make([]byte, 8+len(l.delta)*4)
	copy(data, lookMagic)
	binary.LittleEndian.PutUint32(data[4:], lookSize)
	for i, v := range l.delta {
		binary.LittleEndian.PutUint32(data[8+i*4:], math.Float32bits(v))
	}
	return data
}

// lookCorners calls fn with the index and weight of each of the eight nodes around a color.
func lookCorners(c [3]float32, fn func(node int, weight float32)) {
	var base [3]int
	var frac [3]float32
	for k := range 3 {
		p := min(max(c[k], 0), 1) * (lookSize - 1)
		base[k] = min(int(p), lookSize-2)
		frac[k] = p - float32(base[k])
	}
	for corner := range 8 {
		weight := float32(1)
		node, stride := 0, 1
		for k := range 3 {
			if corner>>k&1 == 1 {
				weight *= frac[k]
				node += (base[k] + 1) * stride
			} else {
				weight *= 1 - frac[k]
				node += base[k] * stride
			}
			stride *= lookSize
		}
		fn(node, weight)
	}
}

// apply maps an sRGB-encoded color through the look.
func (l *look) apply(c [3]float32) [3]float32 {
	if l == nil {
		return c
	}
	out := c
	lookCorners(c, func(node int, weight float32) {
		d := l.delta[node*3:]
		out[0] += weight * d[0]
		out[1] += weight * d[1]
		out[2] += weight * d[2]
	})
	for k := range out {
		out[k] = min(max(out[k], 0), 1)
	}
	return out
}

var linearToSRGB = func() (lut [65536]float32) {
	for i := range lut {
		v := float64(i) / 65535
		if v <= 0.0031308 {
			lut[i] = float32(v * 12.92)
		} else {
			lut[i] = float32(1.055*math.Pow(v, 1/2.4) - 0.055)
		}
	}
	return lut
}()

func encodeSRGB(v float32) float32 {
	return linearToSRGB[int(min(max(v, 0), 1)*65535+0.5)]
}

var encodedToLinear = func() (lut [4097]float32) {
	for i := range lut {
		v := float64(i) / 4096
		if v <= 0.04045 {
			lut[i] = float32(v / 12.92)
		} else {
			lut[i] = float32(math.Pow((v+0.055)/1.055, 2.4))
		}
	}
	return lut
}()

func decodeSRGB(v float32) float32 {
	p := min(max(v, 0), 1) * 4096
	i := min(int(p), 4095)
	return encodedToLinear[i] + (encodedToLinear[i+1]-encodedToLinear[i])*(p-float32(i))
}

// toned puts a linear RAW color through the tone curve one channel at a time and returns it
// sRGB-encoded, which is the form a look takes. stops shifts the exposure first.
func (r *response) toned(c [3]float32, stops float64) [3]float32 {
	var out [3]float32
	for k, v := range c {
		x := toneMin
		if v > 0 {
			x = max(math.Log2(float64(v))+stops, toneMin)
		}
		out[k] = encodeSRGB(float32(math.Exp2(r.at(x))))
	}
	return out
}

// lookMinSamples is how much evidence a node needs before it stops leaning on its neighbors.
const lookMinSamples = 50

// LookFit gathers pairs shot with one film simulation into that simulation's look.
type LookFit struct {
	mu     sync.Mutex
	sum    []float64
	weight []float64
	pairs  int
	// held are blocks kept out of the fit, used to measure how well it predicts the JPEG.
	held [][2][3]float32
}

func NewLookFit() *LookFit {
	nodes := lookSize * lookSize * lookSize
	return &LookFit{sum: make([]float64, nodes*3), weight: make([]float64, nodes)}
}

// Add feeds one analysed pair into the fit.
func (f *LookFit) Add(a *Analysis) error {
	if a.JPEG == a.RAF {
		return errors.New("fitting a film look needs a separate camera JPEG")
	}
	if a.resp == nil {
		return errors.New("the pair has no tone curve")
	}
	s, err := loadSDR(a.JPEG, blockSize)
	if err != nil {
		return err
	}
	jpegLum := lumaPlane(s.RGB)
	w, h := a.jw, a.jh
	cx, cy := float64(w)/2, float64(h)/2
	norm2 := cx*cx + cy*cy

	nodes := lookSize * lookSize * lookSize
	sum, weight := make([]float64, nodes*3), make([]float64, nodes)
	var held [][2][3]float32
	for y := 1; y < h-1; y++ {
		for x := 1; x < w-1; x++ {
			i := y*w + x
			lum := jpegLum[i]
			if a.raw.Pix[i*4+3] > 0 || s.Clip[i] > 0 || lum < 0.003 {
				continue
			}
			// A block that averages across an edge mixes colors the camera rendered separately.
			flat := true
			for _, n := range [4]int{i - 1, i + 1, i - w, i + w} {
				flat = flat && math.Abs(float64(jpegLum[n]-lum)) < 0.1*float64(lum)
			}
			if !flat {
				continue
			}
			dx, dy := float64(x)-cx, float64(y)-cy
			r2 := (dx*dx + dy*dy) / norm2
			vignette := a.resp.vignette[0]*r2 + a.resp.vignette[1]*r2*r2
			in := a.resp.toned([3]float32(a.raw.Pix[i*4:i*4+3]), vignette)
			want := [3]float32{encodeSRGB(s.RGB.Pix[i*3]), encodeSRGB(s.RGB.Pix[i*3+1]), encodeSRGB(s.RGB.Pix[i*3+2])}
			if i%499 == 0 {
				held = append(held, [2][3]float32{in, want})
				continue
			}
			lookCorners(in, func(node int, wgt float32) {
				weight[node] += float64(wgt)
				for k := range 3 {
					sum[node*3+k] += float64(wgt * (want[k] - in[k]))
				}
			})
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	for i, v := range sum {
		f.sum[i] += v
	}
	for i, v := range weight {
		f.weight[i] += v
	}
	f.held = append(f.held, held...)
	f.pairs++
	return nil
}

// LookReport says how well a fitted look predicts camera JPEGs it has not seen.
type LookReport struct {
	Pairs int
	// Covered is the fraction of the cube's nodes that pairs reached.
	Covered float64
	// Before and After are the mean absolute error in 8-bit levels on held-out blocks, with
	// the tone curve alone and with the look applied.
	Before, After float64
}

func (r LookReport) String() string {
	return fmt.Sprintf("%d pairs, %.0f%% of the cube covered, error %.2f levels with the tone curve alone, %.2f with the look",
		r.Pairs, r.Covered*100, r.Before, r.After)
}

// Finish turns what was gathered into a look file.
func (f *LookFit) Finish() ([]byte, LookReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	report := LookReport{Pairs: f.pairs}
	if f.pairs == 0 || len(f.held) == 0 {
		return nil, report, errors.New("no usable pairs")
	}
	nodes := lookSize * lookSize * lookSize
	mean := make([]float64, nodes*3)
	var covered int
	for n := range nodes {
		if f.weight[n] >= 1 {
			covered++
			for k := range 3 {
				mean[n*3+k] = f.sum[n*3+k] / f.weight[n]
			}
		}
	}
	report.Covered = float64(covered) / float64(nodes)

	// Nodes with little evidence lean toward their neighbors, and nodes with none take the
	// neighbors' average, which spreads the measured rendering into colors no pair contained.
	value := make([]float64, nodes*3)
	copy(value, mean)
	next := make([]float64, nodes*3)
	strides := [3]int{1, lookSize, lookSize * lookSize}
	for range 300 {
		for n := range nodes {
			pos := [3]int{n % lookSize, n / lookSize % lookSize, n / (lookSize * lookSize)}
			var around [3]float64
			var count float64
			for axis := range 3 {
				for _, step := range [2]int{-1, 1} {
					if p := pos[axis] + step; p < 0 || p >= lookSize {
						continue
					}
					m := n + step*strides[axis]
					for k := range 3 {
						around[k] += value[m*3+k]
					}
					count++
				}
			}
			wgt := f.weight[n]
			for k := range 3 {
				next[n*3+k] = (wgt*mean[n*3+k] + lookMinSamples*around[k]/count) / (wgt + lookMinSamples)
			}
		}
		value, next = next, value
	}

	l := &look{delta: make([]float32, nodes*3)}
	for i, v := range value {
		l.delta[i] = float32(v)
	}
	for _, sample := range f.held {
		in, want := sample[0], sample[1]
		got := l.apply(in)
		for k := range 3 {
			report.Before += math.Abs(float64(in[k]-want[k])) * 255
			report.After += math.Abs(float64(got[k]-want[k])) * 255
		}
	}
	report.Before /= float64(len(f.held) * 3)
	report.After /= float64(len(f.held) * 3)
	return l.encode(), report, nil
}
