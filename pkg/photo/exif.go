package photo

import (
	"encoding/binary"
	"errors"
	"os"
	"strings"
	"time"
)

// jpegTags are the EXIF fields of a camera JPEG the pipeline acts on.
type jpegTags struct {
	// Orientation is the EXIF orientation, 1 when absent.
	Orientation int
	// SRGB is false when the camera tagged the file as anything other than sRGB.
	SRGB bool
	Shot Shot
	// Taken is when the shutter fired, on the camera's own clock. It is zero when the file
	// does not say.
	Taken time.Time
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
	Film string `json:"film"`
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

// ReadShot reads the camera settings a JPEG file records and when it was taken. The time is
// zero when the file does not say.
func ReadShot(path string) (Shot, time.Time, error) {
	tags, err := readJPEGTags(path)
	return tags.Shot, tags.Taken, err
}

// readJPEGTags reads the EXIF fields the pipeline acts on from the head of a JPEG file.
func readJPEGTags(path string) (jpegTags, error) {
	tags := jpegTags{Orientation: 1, SRGB: true}
	f, err := os.Open(path)
	if err != nil {
		return tags, err
	}
	defer f.Close()
	head := make([]byte, 1<<17)
	n, _ := f.Read(head)
	head = head[:n]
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
	walk(int(order.Uint32(t[4:])), func(tag uint16, value int) {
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
