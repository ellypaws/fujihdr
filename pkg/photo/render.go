// Package photo develops a RAF into HDR, optionally matching a camera JPEG.
package photo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"

	"fujihdr/pkg/worker"
)

// blockSize is the side of the pixel blocks the analysis runs on. X-Trans repeats every six
// photosites, and three keeps every block's color mix the same.
const blockSize = 3

// Recipe holds the choices a person makes about one photo's HDR rendition.
type Recipe struct {
	// Strength is how fast highlights keep rising where the camera's tone curve flattens,
	// in stops per stop of scene light. 0 reproduces the JPEG, 1 keeps highlights
	// proportional to the scene.
	Strength float64 `json:"strength"`
	// HeadroomStops caps how far above SDR white the HDR rendition may go.
	HeadroomStops float64 `json:"headroomStops"`
	// Recover rebuilds the SDR rendition with highlights pulled back into range, from 0, which
	// keeps a separate camera JPEG untouched, to 1, which brings sensor detail below
	// white.
	Recover float64 `json:"recover"`
	// Detail takes recovered areas from the RAW demosaiced at full resolution. Without it they
	// come from the analysis blocks, which is quick and a third as sharp.
	Detail bool `json:"detail"`
}

func DefaultRecipe() Recipe {
	return Recipe{Strength: 0.75, HeadroomStops: 2, Recover: 1, Detail: true}
}

// Develops reports whether this recipe needs demosaicing with a camera JPEG.
// A standalone RAF always needs it.
func (r Recipe) Develops() bool {
	return r.Recover > 0 && r.Detail
}

// Validate reports whether the recipe is within the ranges the pipeline handles.
func (r Recipe) Validate() error {
	if r.Strength < 0 || r.Strength > 1 {
		return errors.New("strength must be between 0 and 1")
	}
	if r.HeadroomStops < 0.25 || r.HeadroomStops > 4 {
		return errors.New("headroom must be between 0.25 and 4 stops")
	}
	if r.Recover < 0 || r.Recover > 1 {
		return errors.New("recover must be between 0 and 1")
	}
	return nil
}

// Analysis holds measurements shared by every recipe for a photo.
type Analysis struct {
	JPEG string `json:"-"`
	RAF  string `json:"-"`

	Width  int `json:"width"`
	Height int `json:"height"`
	// AlignmentError is the registration residual in camera JPEG pixels.
	AlignmentError float64 `json:"alignmentError"`
	// ToneSpread is how far JPEG luminance typically sits from the fitted tone curve, in stops.
	ToneSpread float64 `json:"toneSpread"`
	// ClippedJPEG and ClippedRAW are the fractions of the frame clipped in each.
	ClippedJPEG float64 `json:"clippedJPEG"`
	ClippedRAW  float64 `json:"clippedRAW"`
	// SceneHeadroom is how many stops of scene light the RAW holds above the level the JPEG
	// renders as white.
	SceneHeadroom float64      `json:"sceneHeadroom"`
	Camera        *worker.Bins `json:"camera"`

	jw, jh int
	// raw is the RAW aligned to the JPEG's blocks: linear sRGB and the clipped fraction.
	raw        raster
	rawLum     []float32
	resp       *response
	warp       warp
	whiteStops float64
	custom     *look

	// developing serializes the demosaic, and fine holds its result until Trim.
	developing sync.Mutex
	fine       atomic.Pointer[detail]
}

// ErrColorSpace means the camera JPEG is not sRGB. Adobe RGB files need their own profile
// and transfer curve through the whole pipeline.
var ErrColorSpace = errors.New("the camera JPEG is not sRGB, which is the only color space handled so far")

// Analyze uses the embedded preview for calibration when there is no separate JPEG.
func Analyze(ctx context.Context, w worker.Worker, raf, jpegPath, scratch string) (*Analysis, error) {
	if jpegPath == "" {
		jpegPath = raf
	}
	standalone := raf == jpegPath
	tags, err := readJPEGTags(jpegPath)
	if err != nil {
		return nil, err
	}
	if !tags.SRGB {
		return nil, ErrColorSpace
	}
	var s *sdr
	var jpegErr error
	var wg sync.WaitGroup
	n := blockSize
	if standalone {
		n = 2
	}
	wg.Go(func() { s, jpegErr = loadSDR(jpegPath, n) })
	bins, err := w.Bin(ctx, raf, scratch, blockSize)
	wg.Wait()
	if err != nil {
		return nil, err
	}
	if jpegErr != nil {
		return nil, jpegErr
	}
	a := &Analysis{JPEG: jpegPath, RAF: raf, Width: s.FullW, Height: s.FullH, Camera: bins, jw: s.RGB.W, jh: s.RGB.H}
	var jpegLum []float32
	if standalone {
		a.Width, a.Height, jpegLum, s.Clip = s.sensorGrid(bins)
		a.jw, a.jh = a.Width/blockSize, a.Height/blockSize
		if a.jw < 2 || a.jh < 2 {
			return nil, errAlignment
		}
	} else {
		jpegLum = lumaPlane(s.RGB)
	}

	rawLum := make([]float32, bins.Width*bins.Height)
	m := bins.CamToSRGB
	white := [3]float32{float32(bins.WB[0]), float32(bins.WB[1]), float32(bins.WB[2])}
	for i := range rawLum {
		p := bins.Pix[i*4:]
		if p[3] > 0 {
			restoreChannels(p, white)
		}
		r := float32(m[0])*p[0] + float32(m[1])*p[1] + float32(m[2])*p[2]
		g := float32(m[3])*p[0] + float32(m[4])*p[1] + float32(m[5])*p[2]
		b := float32(m[6])*p[0] + float32(m[7])*p[1] + float32(m[8])*p[2]
		rawLum[i] = luma(r, g, b)
	}
	wp, err := register(plane{jpegLum, a.jw, a.jh}, plane{rawLum, bins.Width, bins.Height})
	a.AlignmentError = wp.RMS * blockSize
	if err != nil {
		return a, err
	}
	a.warp = wp

	aligned := warpBins(bins.Pix, bins.Width, bins.Height, bins.CamToSRGB, wp, a.jw, a.jh)
	bins.Pix = nil
	a.raw = aligned
	a.rawLum = lumaPlane(aligned)
	rawClip := make([]float32, a.jw*a.jh)
	var clippedRAW, clippedJPEG float64
	var bright [513]int
	for i := range rawClip {
		rawClip[i] = aligned.Pix[i*4+3]
		clippedRAW += float64(rawClip[i])
		if v := a.rawLum[i]; v > 1 {
			bright[min(int((v-1)*256+0.5), len(bright)-1)]++
		}
		clippedJPEG += float64(s.Clip[i])
	}
	a.ClippedRAW = clippedRAW / float64(len(rawClip))
	a.ClippedJPEG = clippedJPEG / float64(len(rawClip))

	a.resp, err = fitResponse(jpegLum, a.rawLum, rawClip, a.jw, a.jh)
	if err != nil {
		return a, err
	}
	a.ToneSpread = a.resp.spread
	// Extend the shoulder above green saturation only when there is
	// measured signal there. A few hot pixels must not move the white point.
	var count int
	for i := len(bright) - 1; i > 0; i-- {
		count += bright[i]
		if count > len(rawClip)/10000 {
			a.whiteStops = min(math.Log2(1+float64(i)/256), toneMax)
			break
		}
	}
	a.SceneHeadroom = a.whiteStops - a.resp.inverse(math.Log2(0.95))
	return a, nil
}

// Result describes a rendered gain-map JPEG.
type Result struct {
	Recipe Recipe `json:"recipe"`
	// PeakStops is the largest boost in the gain map.
	PeakStops float64 `json:"peakStops"`
	// Boosted is the fraction of the frame lifted by more than a quarter stop.
	Boosted float64 `json:"boosted"`
	Bytes   int64   `json:"bytes"`
}

// ErrNoHighlights means the photo has nothing above what the JPEG already shows.
var ErrNoHighlights = errors.New("the RAW holds no highlights beyond the camera JPEG")

// Render writes the gain-map JPEG for a recipe to out.
func (a *Analysis) Render(ctx context.Context, w worker.Worker, recipe Recipe, out, scratch string) (Result, error) {
	res := Result{Recipe: recipe}
	if err := recipe.Validate(); err != nil {
		return res, err
	}
	curve := a.response(recipe)
	plan := planGain(a.rawLum, a.jw, a.jh, a.Width, a.Height, curve, recipe)
	if plan.Max < 0.1 {
		return res, ErrNoHighlights
	}
	base := a.JPEG
	if a.JPEG == a.RAF || recipe.Recover > 0 {
		var fine *detail
		if a.JPEG == a.RAF || recipe.Detail {
			var err error
			if fine, err = a.develop(ctx, w, scratch); err != nil {
				return res, err
			}
		}
		base = filepath.Join(scratch, "base.jpg")
		defer os.Remove(base)
		if err := a.writeRecovered(curve, float32(recipe.Recover), fine, base); err != nil {
			return res, err
		}
	}
	var boosted int
	for _, v := range plan.Stops {
		if v > 0.25 {
			boosted++
		}
	}
	res.PeakStops = float64(plan.Max)
	res.Boosted = float64(boosted) / float64(len(plan.Stops))

	mapPath := filepath.Join(scratch, "gainmap.jpg")
	defer os.Remove(mapPath)
	if err := plan.write(mapPath); err != nil {
		return res, err
	}
	peak := math.Exp2(float64(plan.Max))
	partial := out + ".partial"
	err := w.Mux(ctx, base, mapPath, partial, worker.GainMap{
		MaxBoost: peak, MinBoost: 1, Gamma: 1,
		CapacityMin: 1, CapacityMax: peak,
	})
	if err != nil {
		return res, err
	}
	if err := sameScan(base, partial); err != nil {
		os.Remove(partial)
		return res, err
	}
	info, err := os.Stat(partial)
	if err != nil {
		return res, err
	}
	res.Bytes = info.Size()
	return res, os.Rename(partial, out)
}

// Check is an independent reading of a rendered file through libultrahdr's decoder.
type Check struct {
	// PlanError is the median difference between the decoded boost and the planned boost
	// over lifted pixels, in stops.
	PlanError float64 `json:"planError"`
	// PeakStops is the decoded 99.99th percentile of HDR luminance over SDR white, in stops.
	PeakStops float64 `json:"peakStops"`
}

// Verify decodes a rendered file at SDR and at full headroom and compares the boost it
// actually produces with the plan for the recipe.
func (a *Analysis) Verify(ctx context.Context, w worker.Worker, recipe Recipe, file, scratch string) (Check, error) {
	var c Check
	plan := planGain(a.rawLum, a.jw, a.jh, a.Width, a.Height, a.response(recipe), recipe)
	sdrImg, err := w.Decode(ctx, file, scratch, 1, gainMapScale)
	if err != nil {
		return c, err
	}
	hdrImg, err := w.Decode(ctx, file, scratch, math.Exp2(float64(plan.Max)), gainMapScale)
	if err != nil {
		return c, err
	}
	if sdrImg.Width != plan.W || sdrImg.Height != plan.H {
		return c, fmt.Errorf("decoded size %dx%d does not match the gain map %dx%d", sdrImg.Width, sdrImg.Height, plan.W, plan.H)
	}
	var diffs, peaks []float64
	for i, want := range plan.Stops {
		s := luma(sdrImg.Pix[i*3], sdrImg.Pix[i*3+1], sdrImg.Pix[i*3+2])
		h := luma(hdrImg.Pix[i*3], hdrImg.Pix[i*3+1], hdrImg.Pix[i*3+2])
		if math.IsNaN(float64(h)) || math.IsInf(float64(h), 0) || h < 0 {
			return c, errors.New("decoded HDR rendition holds invalid values")
		}
		peaks = append(peaks, float64(h))
		// Around small lights the boost changes within one gain map pixel, where an average
		// of the decoded pixels and the plan are not comparable.
		x, y := i%plan.W, i/plan.W
		if want < 0.25 || s < 0.02 || x == 0 || y == 0 || x == plan.W-1 || y == plan.H-1 {
			continue
		}
		flat := true
		for _, n := range [4]int{i - 1, i + 1, i - plan.W, i + plan.W} {
			flat = flat && math.Abs(float64(plan.Stops[n]-want)) < 0.05
		}
		if flat {
			diffs = append(diffs, math.Abs(math.Log2(float64(h/s))-float64(want)))
		}
	}
	slices.Sort(peaks)
	c.PeakStops = math.Log2(max(peaks[len(peaks)-1-len(peaks)/10000], 1e-6))
	if len(diffs) > 0 {
		slices.Sort(diffs)
		c.PlanError = diffs[len(diffs)/2]
	}
	if c.PlanError > 0.15 {
		return c, fmt.Errorf("decoded boost is %.2f stops away from the plan", c.PlanError)
	}
	return c, nil
}

// sameScan reports an error unless the entropy-coded image data of the primary image in
// combined is byte for byte the base JPEG's.
func sameScan(original, combined string) error {
	a, err := os.ReadFile(original)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(combined)
	if err != nil {
		return err
	}
	ao, err := scanStart(a)
	if err != nil {
		return err
	}
	bo, err := scanStart(b)
	if err != nil {
		return err
	}
	scan := a[ao:]
	if len(b)-bo < len(scan) || !bytes.Equal(scan, b[bo:bo+len(scan)]) {
		return errors.New("the base JPEG's image data changed while adding the gain map")
	}
	return nil
}

// scanStart returns the offset of the start-of-scan marker of the first image in a JPEG file.
func scanStart(data []byte) (int, error) {
	i := 2
	for i+4 <= len(data) {
		if data[i] != 0xff {
			break
		}
		marker := data[i+1]
		if marker == 0xda {
			return i, nil
		}
		i += 2 + int(data[i+2])<<8 + int(data[i+3])
	}
	return 0, errors.New("malformed JPEG: no start of scan")
}
