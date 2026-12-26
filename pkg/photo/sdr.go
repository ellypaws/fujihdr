package photo

import (
	"bufio"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"os"
)

// jpegClip is the 8-bit level at or above which a camera JPEG channel is treated as clipped.
const jpegClip = 251

var srgbToLinear = func() (lut [256]float32) {
	for i := range lut {
		v := float64(i) / 255
		if v <= 0.04045 {
			lut[i] = float32(v / 12.92)
		} else {
			lut[i] = float32(math.Pow((v+0.055)/1.055, 2.4))
		}
	}
	return lut
}()

// sdr is the camera JPEG averaged in linear light over N by N pixel blocks.
type sdr struct {
	FullW, FullH int
	N            int
	// RGB is linear sRGB where 1 is SDR white.
	RGB raster
	// Clip is the fraction of each block's pixels that have a clipped channel.
	Clip []float32
}

func decodeJPEG(path string) (*image.YCbCr, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	reader, err := cameraJPEG(f)
	if err != nil {
		return nil, err
	}
	img, err := jpeg.Decode(bufio.NewReaderSize(reader, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("decode jpeg: %w", err)
	}
	ycc, ok := img.(*image.YCbCr)
	if !ok {
		return nil, fmt.Errorf("unsupported jpeg pixel layout %T", img)
	}
	return ycc, nil
}

func loadSDR(path string, n int) (*sdr, error) {
	ycc, err := decodeJPEG(path)
	if err != nil {
		return nil, err
	}
	return blockSDR(ycc, n), nil
}

// blockSDR averages a decoded camera JPEG in linear light over n by n pixel blocks.
func blockSDR(ycc *image.YCbCr, n int) *sdr {
	b := ycc.Bounds()
	s := &sdr{FullW: b.Dx(), FullH: b.Dy(), N: n}
	s.RGB = newRaster(s.FullW/n, s.FullH/n, 3)
	s.Clip = make([]float32, s.RGB.W*s.RGB.H)
	scale := 1 / float32(n*n)
	rows(s.RGB.H, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := range s.RGB.W {
				var r, g, bl float32
				var clipped int
				for dy := range n {
					py := b.Min.Y + y*n + dy
					for dx := range n {
						px := b.Min.X + x*n + dx
						yi, ci := ycc.YOffset(px, py), ycc.COffset(px, py)
						r8, g8, b8 := color.YCbCrToRGB(ycc.Y[yi], ycc.Cb[ci], ycc.Cr[ci])
						r += srgbToLinear[r8]
						g += srgbToLinear[g8]
						bl += srgbToLinear[b8]
						if r8 >= jpegClip || g8 >= jpegClip || b8 >= jpegClip {
							clipped++
						}
					}
				}
				i := y*s.RGB.W + x
				s.RGB.Pix[i*3], s.RGB.Pix[i*3+1], s.RGB.Pix[i*3+2] = r*scale, g*scale, bl*scale
				s.Clip[i] = float32(clipped) * scale
			}
		}
	})
	return s
}

// lumaPlane returns the luminance of a three-channel linear RGB raster.
func lumaPlane(r raster) []float32 {
	out := make([]float32, r.W*r.H)
	for i := range out {
		out[i] = luma(r.Pix[i*r.C], r.Pix[i*r.C+1], r.Pix[i*r.C+2])
	}
	return out
}
