package photo

import (
	"bufio"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
)

// Thumbnail decodes a camera JPEG to an upright image whose long side is at most maxSide pixels.
func Thumbnail(path string, maxSide int) (image.Image, error) {
	tags, err := readJPEGTags(path)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, err := jpeg.Decode(bufio.NewReaderSize(f, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("decode jpeg: %w", err)
	}
	ycc, ok := img.(*image.YCbCr)
	if !ok {
		return nil, fmt.Errorf("unsupported jpeg pixel layout %T", img)
	}
	b := ycc.Bounds()
	n := max((max(b.Dx(), b.Dy())+maxSide-1)/maxSide, 1)
	w, h := b.Dx()/n, b.Dy()/n

	// place maps a pixel of the stored raster to its upright position.
	ow, oh := w, h
	place := func(x, y int) (int, int) { return x, y }
	switch tags.Orientation {
	case 3:
		place = func(x, y int) (int, int) { return w - 1 - x, h - 1 - y }
	case 6:
		ow, oh = h, w
		place = func(x, y int) (int, int) { return h - 1 - y, x }
	case 8:
		ow, oh = h, w
		place = func(x, y int) (int, int) { return y, w - 1 - x }
	}
	out := image.NewRGBA(image.Rect(0, 0, ow, oh))
	rows(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := range w {
				var r, g, bl int
				for dy := range n {
					py := b.Min.Y + y*n + dy
					for dx := range n {
						px := b.Min.X + x*n + dx
						r8, g8, b8 := color.YCbCrToRGB(ycc.Y[ycc.YOffset(px, py)], ycc.Cb[ycc.COffset(px, py)], ycc.Cr[ycc.COffset(px, py)])
						r, g, bl = r+int(r8), g+int(g8), bl+int(b8)
					}
				}
				ox, oy := place(x, y)
				o := out.Pix[out.PixOffset(ox, oy):]
				o[0], o[1], o[2], o[3] = uint8(r/(n*n)), uint8(g/(n*n)), uint8(bl/(n*n)), 255
			}
		}
	})
	return out, nil
}
