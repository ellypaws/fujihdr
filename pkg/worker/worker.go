// Package worker runs image-worker, the native process that reads RAW files with LibRaw
// and writes and reads gain-map JPEGs with libultrahdr.
package worker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

type Worker struct {
	path string
}

// Find locates image-worker beside the running executable or under bin in the working directory.
func Find() (Worker, error) {
	name := "image-worker"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	var dirs []string
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	dirs = append(dirs, "bin")
	for _, dir := range dirs {
		p := filepath.Join(dir, name)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			abs, err := filepath.Abs(p)
			if err != nil {
				return Worker{}, err
			}
			return Worker{path: abs}, nil
		}
	}
	return Worker{}, fmt.Errorf("%s not found in %s, build it with `bun run native`", name, strings.Join(dirs, " or "))
}

func (w Worker) run(ctx context.Context, reply any, args ...string) error {
	cmd := exec.CommandContext(ctx, w.path, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("%s: %s", args[0], msg)
		}
		return fmt.Errorf("%s: %w", args[0], err)
	}
	if err := json.Unmarshal(out, reply); err != nil {
		return fmt.Errorf("%s reply: %w", args[0], err)
	}
	return nil
}

type Capabilities struct {
	LibRaw   string `json:"libraw"`
	UltraHDR string `json:"ultrahdr"`
	// HEIF is the libheif version.
	HEIF string `json:"heif"`
}

func (w Worker) Capabilities(ctx context.Context) (Capabilities, error) {
	var c Capabilities
	return c, w.run(ctx, &c, "capabilities")
}

// Fuji holds the maker note fields that describe how the camera rendered its JPEG.
type Fuji struct {
	FilmMode                int     `json:"filmMode"`
	DynamicRange            int     `json:"dynamicRange"`
	DynamicRangeSetting     int     `json:"dynamicRangeSetting"`
	DevelopmentDynamicRange int     `json:"developmentDynamicRange"`
	ExpoMidPointShift       float64 `json:"expoMidPointShift"`
}

// Bins is a RAW file averaged over Bin by Bin photosites across the sensor's active area.
// Pix holds four values per block: white-balanced camera RGB where 1 is sensor saturation in
// green, then the fraction of the block's photosites that were clipped.
type Bins struct {
	Width           int        `json:"width"`
	Height          int        `json:"height"`
	Bin             int        `json:"bin"`
	InsetWidth      int        `json:"insetWidth"`
	InsetLeft       int        `json:"insetLeft"`
	InsetTop        int        `json:"insetTop"`
	LeftMargin      int        `json:"leftMargin"`
	TopMargin       int        `json:"topMargin"`
	Flip            int        `json:"flip"`
	Black           float64    `json:"black"`
	White           int        `json:"white"`
	MaxSeen         int        `json:"maxSeen"`
	ClippedFraction float64    `json:"clippedFraction"`
	WB              [3]float64 `json:"wb"`
	CamToSRGB       [9]float64 `json:"camToSRGB"`
	Make            string     `json:"make"`
	Model           string     `json:"model"`
	XTrans          bool       `json:"xtrans"`
	ISO             float64    `json:"iso"`
	Shutter         float64    `json:"shutter"`
	Aperture        float64    `json:"aperture"`
	FocalLength     float64    `json:"focalLength"`
	Timestamp       int64      `json:"timestamp"`
	Lens            string     `json:"lens"`
	Fuji            Fuji       `json:"fuji"`

	Pix []float32 `json:"-"`
}

// Bin reads a RAW file. Of the exposures the camera's HDR drive mode writes into one file, it
// reads the darkest. scratch is a directory the call may write temporary files into.
func (w Worker) Bin(ctx context.Context, raf, scratch string, n int) (*Bins, error) {
	tmp := filepath.Join(scratch, "bins.f32")
	defer os.Remove(tmp)
	b := new(Bins)
	if err := w.run(ctx, b, "bin", "--raf", raf, "--out", tmp, "--bin", strconv.Itoa(n)); err != nil {
		return nil, err
	}
	pix, err := readFloats(tmp, b.Width*b.Height*4)
	if err != nil {
		return nil, err
	}
	b.Pix = pix
	return b, nil
}

// Developed is a RAW file demosaiced over the sensor's active area, the area Bins covers.
type Developed struct {
	Width  int `json:"width"`
	Height int `json:"height"`
	// GreenWhite is the value of sensor saturation in green.
	GreenWhite float64 `json:"greenWhite"`

	// Pix holds white-balanced camera RGB, three little-endian uint16 per photosite.
	Pix []byte `json:"-"`
}

// Develop demosaics a RAW file, which takes several seconds.
func (w Worker) Develop(ctx context.Context, raf, scratch string) (*Developed, error) {
	tmp := filepath.Join(scratch, "developed.rgb16")
	defer os.Remove(tmp)
	d := new(Developed)
	if err := w.run(ctx, d, "develop", "--raf", raf, "--out", tmp); err != nil {
		return nil, err
	}
	pix, err := os.ReadFile(tmp)
	if err != nil {
		return nil, err
	}
	if len(pix) != d.Width*d.Height*6 {
		return nil, errors.New("worker wrote an image of unexpected size")
	}
	d.Pix = pix
	return d, nil
}

// GainMap describes how a gain map image converts to linear gain, in ISO 21496-1 terms.
type GainMap struct {
	MaxBoost    float64 `json:"maxBoost"`
	MinBoost    float64 `json:"minBoost"`
	Gamma       float64 `json:"gamma"`
	OffsetSDR   float64 `json:"offsetSDR"`
	OffsetHDR   float64 `json:"offsetHDR"`
	CapacityMin float64 `json:"capacityMin"`
	CapacityMax float64 `json:"capacityMax"`
}

// Mux combines a base JPEG and a gain map JPEG into one gain-map JPEG at out.
// The base image's compressed scan is carried over unchanged.
func (w Worker) Mux(ctx context.Context, base, gainMap, out string, m GainMap) error {
	f := func(v float64) string { return strconv.FormatFloat(v, 'g', 9, 64) }
	var reply struct {
		Bytes int `json:"bytes"`
	}
	return w.run(ctx, &reply, "mux", "--base", base, "--gainmap", gainMap, "--out", out,
		"--max-boost", f(m.MaxBoost), "--min-boost", f(m.MinBoost), "--gamma", f(m.Gamma),
		"--offset-sdr", f(m.OffsetSDR), "--offset-hdr", f(m.OffsetHDR),
		"--capacity-min", f(m.CapacityMin), "--capacity-max", f(m.CapacityMax))
}

func (w Worker) Preview(ctx context.Context, in, out string) error {
	return w.run(ctx, new(struct{ Bytes int }), "preview", "--in", in, "--out", out)
}

// HEIC rewrites a gain-map JPEG made by Mux as a gain-map HEIC at out, with the same base
// rendition, gain map and metadata. quality runs from 0 to 100.
func (w Worker) HEIC(ctx context.Context, in, out string, quality int) error {
	var reply struct {
		Bytes int `json:"bytes"`
	}
	return w.run(ctx, &reply, "heif", "--in", in, "--out", out, "--quality", strconv.Itoa(quality))
}

// Decoded is a gain-map image rendered by libultrahdr for a display headroom.
type Decoded struct {
	Width         int `json:"width"`
	Height        int `json:"height"`
	GainMapWidth  int `json:"gainMapWidth"`
	GainMapHeight int `json:"gainMapHeight"`
	ICCBytes      int `json:"iccBytes"`
	EXIFBytes     int `json:"exifBytes"`
	GainMap

	// Pix is linear RGB in the base image's gamut, three values per pixel.
	Pix []float32 `json:"-"`
}

// Decode renders a gain-map JPEG at the given display boost, where 1 is SDR, averaged over
// shrink by shrink pixel blocks.
func (w Worker) Decode(ctx context.Context, in, scratch string, boost float64, shrink int) (*Decoded, error) {
	tmp := filepath.Join(scratch, "decoded.f32")
	defer os.Remove(tmp)
	d := new(Decoded)
	err := w.run(ctx, d, "decode", "--in", in, "--out", tmp, "--shrink", strconv.Itoa(shrink),
		"--boost", strconv.FormatFloat(boost, 'g', 9, 64))
	if err != nil {
		return nil, err
	}
	d.Width /= shrink
	d.Height /= shrink
	pix, err := readFloats(tmp, d.Width*d.Height*3)
	if err != nil {
		return nil, err
	}
	d.Pix = pix
	return d, nil
}

// Base extracts the primary JPEG of a gain-map image to out.
func (w Worker) Base(ctx context.Context, in, out string) error {
	return w.run(ctx, new(Decoded), "decode", "--in", in, "--base-out", out)
}

func readFloats(path string, want int) ([]float32, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(raw) != want*4 {
		return nil, errors.New("worker wrote an image of unexpected size")
	}
	out := make([]float32, want)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
	}
	return out, nil
}
