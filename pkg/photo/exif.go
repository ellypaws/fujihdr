package photo

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"os"
	"strings"
	"time"
)

// jpegTags are the EXIF fields of a camera JPEG the pipeline acts on.
type jpegTags struct {
	Width, Height int
	// Orientation is the EXIF orientation, 1 when absent.
	Orientation int
	// SRGB is false when the camera tagged the file as anything other than sRGB.
	SRGB bool
	Shot Shot
	// Taken is when the shutter fired, on the camera's own clock. It is zero when the file
	// does not say.
	Taken time.Time
	// thumb is the small JPEG the camera embeds, nil when there is none.
	thumb []byte
}

// Shot is how the camera was set for a photograph, as its JPEG's EXIF and maker note record
// it. Numbers are 0 and strings empty when the file does not say.
type Shot struct {
	LensMake  string `json:"lensMake"`
	LensModel string `json:"lensModel"`
	// FocalLength is in millimetres, as the lens was set, not its 35 mm equivalent.
	FocalLength float64 `json:"focalLength"`
	// Aperture is the f-number.
	Aperture float64 `json:"aperture"`
	ISO      int     `json:"iso"`
	// Shutter is the exposure time in seconds.
	Shutter float64 `json:"shutter"`
	// ExposureBias is the exposure compensation in stops.
	ExposureBias float64 `json:"exposureBias"`
	// Film names the film simulation. It is empty when the file does not say or the code is
	// not a known one.
	Film     string `json:"film"`
	FilmCode int    `json:"filmCode"`
	// DynamicRange is the dynamic range the JPEG was developed with in percent, 0 when the
	// file does not say.
	DynamicRange int `json:"dynamicRange"`
	// HDR is true for the HDR drive mode, where the camera merges several frames.
	HDR bool `json:"hdr"`
	// HDRLevel is the HDR drive mode's setting where the maker note is known to tell it.
	// "PLUS" is the camera's 800%+.
	HDRLevel string `json:"hdrLevel"`
}

// filmNames maps Fujifilm's film mode codes to the simulations' names.
var filmNames = map[uint16]string{
	0x000: "Provia",
	0x120: "Astia",
	0x200: "Velvia",
	0x400: "Velvia",
	0x500: "Pro Neg. Std",
	0x501: "Pro Neg. Hi",
	0x600: "Classic Chrome",
	0x700: "Eterna",
	0x800: "Classic Neg.",
	0x900: "Bleach Bypass",
	0xa00: "Nostalgic Neg.",
	0xb00: "Reala Ace",
}

// pictureModeHDR is the maker note's picture mode for the HDR drive mode.
const pictureModeHDR = 0x30

// Facts are what the head of a camera JPEG tells about a photograph without decoding it.
type Facts struct {
	Width, Height int
	Shot          Shot
	// Taken is when the shutter fired on the camera's clock, zero when the file does not say.
	Taken time.Time
	// Black is true when the photograph is black all over, as one taken with the lens cap on.
	Black bool
}

// ReadFacts reads the head of a camera JPEG file.
func ReadFacts(path string) (Facts, error) {
	tags, err := readJPEGTags(path)
	return Facts{Width: tags.Width, Height: tags.Height, Shot: tags.Shot, Taken: tags.Taken, Black: isBlack(tags.thumb)}, err
}

// blackLevel is the brightness, of 255, that all but the brightest hundredth of a black
// photograph stays under. A night scene has lights well above it.
const blackLevel = 16

// isBlack judges a photograph by the thumbnail its camera embedded.
func isBlack(thumb []byte) bool {
	img, err := jpeg.Decode(bytes.NewReader(thumb))
	if err != nil {
		return false
	}
	ycc, ok := img.(*image.YCbCr)
	if !ok {
		return false
	}
	// The thumbnail is 4:3 with the photograph between black bars, which are left out.
	b := ycc.Bounds()
	bar := b.Dy() / 8
	var levels [256]int
	var total int
	for y := b.Min.Y + bar; y < b.Max.Y-bar; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			levels[ycc.Y[ycc.YOffset(x, y)]]++
			total++
		}
	}
	var dark int
	for _, n := range levels[:blackLevel] {
		dark += n
	}
	return total > 0 && dark*100 >= total*99
}

// readJPEGTags reads the EXIF fields the pipeline acts on from the head of a JPEG file.
func readJPEGTags(path string) (jpegTags, error) {
	tags := jpegTags{Orientation: 1, SRGB: true}
	f, err := os.Open(path)
	if err != nil {
		return tags, err
	}
	defer f.Close()
	reader, err := cameraJPEG(f)
	if err != nil {
		return tags, err
	}
	head := make([]byte, 1<<17)
	n, _ := io.ReadFull(reader, head)
	head = head[:n]
	if config, err := jpeg.DecodeConfig(bytes.NewReader(head)); err == nil {
		tags.Width, tags.Height = config.Width, config.Height
	}
	if len(head) < 4 || head[0] != 0xff || head[1] != 0xd8 {
		return tags, errors.New("not a JPEG file")
	}
	for i := 2; i+4 <= len(head) && head[i] == 0xff; {
		marker, size := head[i+1], int(head[i+2])<<8|int(head[i+3])
		if marker == 0xda {
			break
		}
		end := min(i+2+size, len(head))
		if marker == 0xe1 && end-i > 10 && string(head[i+4:i+10]) == "Exif\x00\x00" {
			parseTIFF(head[i+10:end], &tags)
			if tags.Orientation >= 5 && tags.Orientation <= 8 {
				tags.Width, tags.Height = tags.Height, tags.Width
			}
			break
		}
		i += 2 + size
	}
	return tags, nil
}

func parseTIFF(t []byte, tags *jpegTags) {
	if len(t) < 8 {
		return
	}
	var order binary.ByteOrder = binary.LittleEndian
	if t[0] == 'M' {
		order = binary.BigEndian
	}
	// walk calls visit with each entry's tag and the offset of its value field.
	walk := func(offset int, visit func(tag uint16, value int)) {
		if offset+2 > len(t) {
			return
		}
		count := int(order.Uint16(t[offset:]))
		for e := range count {
			at := offset + 2 + e*12
			if at+12 > len(t) {
				return
			}
			visit(order.Uint16(t[at:]), at+8)
		}
	}
	// rational reads the RATIONAL or SRATIONAL a value field points at.
	rational := func(value int, signed bool) float64 {
		at := int(order.Uint32(t[value:]))
		if at+8 > len(t) {
			return 0
		}
		num, den := order.Uint32(t[at:]), order.Uint32(t[at+4:])
		switch {
		case den == 0:
			return 0
		case signed:
			return float64(int32(num)) / float64(int32(den))
		}
		return float64(num) / float64(den)
	}
	// text reads an ASCII value, which sits in the value field itself when it fits there.
	text := func(value int) string {
		n, at := int(order.Uint32(t[value-4:])), value
		if n > 4 {
			at = int(order.Uint32(t[value:]))
		}
		if at+n > len(t) {
			return ""
		}
		s, _, _ := strings.Cut(string(t[at:at+n]), "\x00")
		return strings.TrimSpace(s)
	}
	first := int(order.Uint32(t[4:]))
	// The directory after the first describes the embedded thumbnail.
	if first+2 <= len(t) {
		if next := first + 2 + int(order.Uint16(t[first:]))*12; next+4 <= len(t) {
			var at, size int
			walk(int(order.Uint32(t[next:])), func(tag uint16, value int) {
				switch tag {
				case tagThumbOffset:
					at = int(order.Uint32(t[value:]))
				case tagThumbLength:
					size = int(order.Uint32(t[value:]))
				}
			})
			if at > 0 && size > 0 && at+size <= len(t) {
				tags.thumb = t[at : at+size]
			}
		}
	}
	walk(first, func(tag uint16, value int) {
		switch tag {
		case 0x0112:
			tags.Orientation = int(order.Uint16(t[value:]))
		case 0x8769:
			walk(int(order.Uint32(t[value:])), func(tag uint16, value int) {
				switch tag {
				case 0xa001:
					tags.SRGB = order.Uint16(t[value:]) == 1
				case 0x9003:
					// The camera writes its own clock's time with no zone.
					const layout = "2006:01:02 15:04:05"
					if at := int(order.Uint32(t[value:])); at+len(layout) <= len(t) {
						tags.Taken, _ = time.ParseInLocation(layout, string(t[at:at+len(layout)]), time.Local)
					}
				case 0x829a:
					tags.Shot.Shutter = rational(value, false)
				case 0x829d:
					tags.Shot.Aperture = rational(value, false)
				case 0x8827:
					tags.Shot.ISO = int(order.Uint16(t[value:]))
				case 0x9204:
					tags.Shot.ExposureBias = rational(value, true)
				case 0x920a:
					tags.Shot.FocalLength = rational(value, false)
				case 0xa433:
					tags.Shot.LensMake = text(value)
				case 0xa434:
					tags.Shot.LensModel = text(value)
				case 0x927c:
					if at := int(order.Uint32(t[value:])); at < len(t) {
						parseFujiNote(t[at:], &tags.Shot)
					}
				}
			})
		}
	})
}

// setDimensions updates the embedded preview's EXIF for the developed frame.
// Keep directory offsets intact for the maker note and thumbnail.
func setDimensions(t []byte, width, height int) {
	if len(t) < 8 {
		return
	}
	var order binary.ByteOrder = binary.LittleEndian
	if t[0] == 'M' {
		order = binary.BigEndian
	}
	at := int(order.Uint32(t[4:]))
	for range 2 {
		if at < 8 || at+2 > len(t) {
			return
		}
		count := int(order.Uint16(t[at:]))
		var next int
		for i := range count {
			pos := at + 2 + i*12
			if pos+12 > len(t) {
				return
			}
			entry := t[pos : pos+12]
			if order.Uint32(entry[4:]) != 1 {
				continue
			}
			var size int
			switch order.Uint16(entry) {
			case 0x8769:
				next = int(order.Uint32(entry[8:]))
				continue
			case 0x100, 0xa002:
				size = width
			case 0x101, 0xa003:
				size = height
			default:
				continue
			}
			switch order.Uint16(entry[2:]) {
			case 3:
				order.PutUint16(entry[8:], uint16(size))
			case 4:
				order.PutUint32(entry[8:], uint32(size))
			}
		}
		at = next
	}
}

// parseFujiNote reads a Fujifilm maker note, which is little endian whatever the file is and
// counts its offsets from its own start.
func parseFujiNote(m []byte, shot *Shot) {
	if len(m) < 14 || string(m[:8]) != "FUJIFILM" {
		return
	}
	order := binary.LittleEndian
	dir := int(order.Uint32(m[8:]))
	if dir+2 > len(m) {
		return
	}
	var plus bool
	for e := range int(order.Uint16(m[dir:])) {
		at := dir + 2 + e*12
		if at+12 > len(m) {
			break
		}
		value := order.Uint16(m[at+8:])
		switch order.Uint16(m[at:]) {
		case 0x1031:
			shot.HDR = value == pictureModeHDR
		case 0x1401:
			shot.Film = filmNames[value]
			shot.FilmCode = int(value)
		case 0x1403:
			shot.DynamicRange = int(value)
		case 0x1444:
			// ExifTool reads this tag as the dynamic range priority, with 3 named Plus.
			plus = value == 3
		}
	}
	if shot.HDR && plus {
		shot.HDRLevel = "PLUS"
	}
}
