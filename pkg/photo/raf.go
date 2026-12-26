package photo

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"fujihdr/pkg/worker"
)

// RAFPreview limits JPEG decoders and HTTP range requests to the embedded camera
// preview. These are the two big-endian fields LibRaw reads at byte 84.
func RAFPreview(f *os.File) (*io.SectionReader, error) {
	var header [92]byte
	if _, err := f.ReadAt(header[:], 0); err != nil {
		return nil, err
	}
	start := int64(binary.BigEndian.Uint32(header[84:88]))
	size := int64(binary.BigEndian.Uint32(header[88:]))
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	var soi [2]byte
	if string(header[:8]) != "FUJIFILM" || start < 92 || size < 4 || start+size > info.Size() {
		return nil, errors.New("This RAF has no camera preview.")
	}
	if _, err := f.ReadAt(soi[:], start); err != nil || soi != [2]byte{0xff, 0xd8} {
		return nil, errors.New("Cannot read this RAF's camera preview.")
	}
	return io.NewSectionReader(f, start, size), nil
}

func cameraJPEG(f *os.File) (io.Reader, error) {
	if strings.EqualFold(filepath.Ext(f.Name()), ".raf") {
		return RAFPreview(f)
	}
	return f, nil
}

// The X-T4's 4416-wide preview describes a 6240-wide frame. Match its
// luminance to the sensor grid only for registration and tone fitting.
func (s *sdr) sensorGrid(b *worker.Bins) (width, height int, lum, clip []float32) {
	width, height = b.Width*blockSize, b.Height*blockSize
	if b.InsetWidth > 0 && b.InsetWidth <= width {
		width = b.InsetWidth
	}
	scale := min(float64(width)/float64(s.FullW), float64(height)/float64(s.FullH))
	width, height = 2*int(math.Round(scale*float64(s.FullW)/2)), 2*int(math.Round(scale*float64(s.FullH)/2))
	w, h := width/blockSize, height/blockSize
	if s.RGB.W == 0 || s.RGB.H == 0 || w < 2 || h < 2 {
		return 0, 0, nil, nil
	}
	lum, clip = make([]float32, w*h), make([]float32, w*h)
	gray := raster{W: s.RGB.W, H: s.RGB.H, C: 1, Pix: lumaPlane(s.RGB)}
	mask := raster{W: s.RGB.W, H: s.RGB.H, C: 1, Pix: s.Clip}
	step := float64(blockSize) / float64(s.N) / scale
	rows(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			py := (float64(y)+0.5)*step - 0.5
			for x := range w {
				px := (float64(x)+0.5)*step - 0.5
				lum[y*w+x] = gray.sample(px, py, 0)
				clip[y*w+x] = mask.sample(px, py, 0)
			}
		}
	})
	return
}
