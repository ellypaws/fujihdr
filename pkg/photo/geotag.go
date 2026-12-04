package photo

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
)

// ErrNoRoom is returned when a file's EXIF has no embedded thumbnail to make room for a location.
var ErrNoRoom = errors.New("the photograph's EXIF has no room for a location")

const (
	tagGPS         = 0x8825
	tagThumbOffset = 0x0201
	tagThumbLength = 0x0202
)

// exifBlock returns the TIFF data of a JPEG file's EXIF segment, or nil.
func exifBlock(file []byte) []byte {
	if len(file) < 4 || file[0] != 0xff || file[1] != 0xd8 {
		return nil
	}
	for i := 2; i+4 <= len(file) && file[i] == 0xff; {
		marker, size := file[i+1], int(file[i+2])<<8|int(file[i+3])
		if marker == 0xda {
			return nil
		}
		end := i + 2 + size
		if marker == 0xe1 && end <= len(file) && size > 16 && bytes.HasPrefix(file[i+4:end], []byte("Exif\x00\x00")) {
			return file[i+10 : end]
		}
		i = end
	}
	return nil
}

// Geotag writes a place into the EXIF of a JPEG file held in memory. The file keeps its size
// and nothing in it moves, so the offsets a gain-map JPEG holds stay right. Cameras fill the
// EXIF segment to its limit, so the new fields take the place of the embedded thumbnail. A
// file that already records a place keeps it.
func Geotag(file []byte, lat, lon float64) error {
	t := exifBlock(file)
	if len(t) < 14 {
		return ErrNoRoom
	}
	var order binary.ByteOrder = binary.LittleEndian
	if t[0] == 'M' {
		order = binary.BigEndian
	}
	// entries returns an IFD's entries and the offset of the IFD after it.
	entries := func(at int) ([]byte, int) {
		if at < 8 || at+2 > len(t) {
			return nil, 0
		}
		end := at + 2 + int(order.Uint16(t[at:]))*12
		if end+4 > len(t) {
			return nil, 0
		}
		return t[at+2 : end], int(order.Uint32(t[end:]))
	}
	first, second := entries(int(order.Uint32(t[4:])))
	if first == nil {
		return ErrNoRoom
	}
	for e := 0; e < len(first); e += 12 {
		if order.Uint16(first[e:]) == tagGPS {
			return nil
		}
	}
	thumb, _ := entries(second)
	var room, size int
	for e := 0; e < len(thumb); e += 12 {
		switch order.Uint16(thumb[e:]) {
		case tagThumbOffset:
			room = int(order.Uint32(thumb[e+8:]))
		case tagThumbLength:
			size = int(order.Uint32(thumb[e+8:]))
		}
	}
	// TIFF wants its directories on even offsets.
	if room%2 == 1 {
		room, size = room+1, size-1
	}
	const gpsFields = 5
	firstSize := 2 + len(first) + 12 + 4
	gpsSize := 2 + gpsFields*12 + 4
	need := firstSize + gpsSize + 48
	if room < 8 || size < need || room+size > len(t) {
		return ErrNoRoom
	}

	// The first directory moves into the thumbnail's room with the pointer to the place added,
	// and no longer leads on to the thumbnail's directory.
	out := t[room : room+size]
	clear(out)
	gpsAt := room + firstSize
	order.PutUint16(out, uint16(len(first)/12+1))
	at, placed := 2, false
	pointer := func() {
		order.PutUint16(out[at:], tagGPS)
		order.PutUint16(out[at+2:], 4)
		order.PutUint32(out[at+4:], 1)
		order.PutUint32(out[at+8:], uint32(gpsAt))
		at, placed = at+12, true
	}
	for e := 0; e < len(first); e += 12 {
		if !placed && order.Uint16(first[e:]) > tagGPS {
			pointer()
		}
		at += copy(out[at:], first[e:e+12])
	}
	if !placed {
		pointer()
	}

	gps := out[firstSize:]
	values := gpsAt + gpsSize
	order.PutUint16(gps, gpsFields)
	field := func(i int, tag, kind uint16, count uint32) []byte {
		e := gps[2+i*12:]
		order.PutUint16(e, tag)
		order.PutUint16(e[2:], kind)
		order.PutUint32(e[4:], count)
		return e[8:12]
	}
	// angle writes degrees, minutes and seconds as three rationals.
	angle := func(e []byte, degrees float64, at int) {
		order.PutUint32(e, uint32(at))
		whole, rest := math.Modf(math.Abs(degrees))
		minutes, rest := math.Modf(rest * 60)
		v := t[at:]
		for i, part := range [3][2]uint32{{uint32(whole), 1}, {uint32(minutes), 1}, {uint32(math.Round(rest * 60 * 10000)), 10000}} {
			order.PutUint32(v[i*8:], part[0])
			order.PutUint32(v[i*8+4:], part[1])
		}
	}
	half := func(negative bool, plus, minus byte) byte {
		if negative {
			return minus
		}
		return plus
	}
	copy(field(0, 0x0000, 1, 4), []byte{2, 3, 0, 0})
	field(1, 0x0001, 2, 2)[0] = half(lat < 0, 'N', 'S')
	angle(field(2, 0x0002, 5, 3), lat, values)
	field(3, 0x0003, 2, 2)[0] = half(lon < 0, 'E', 'W')
	angle(field(4, 0x0004, 5, 3), lon, values+24)

	order.PutUint32(t[4:], uint32(room))
	return nil
}
