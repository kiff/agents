package attach

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
)

// PictureSide is the most pixels a side of a picture a tool gave may have as
// the model reads it. A phone's photo has twice that, and the model scales it
// down itself; past its own limit it refuses the whole turn, and every later
// one of the chat that carries it.
const PictureSide = 2000

// maxUnpacked is the most memory a picture may take while it's opened, beside a
// run in the 512 MB these processes have: a phone's largest photos fit, and a
// small file that unpacks to more is never opened.
const maxUnpacked = 150 << 20

// opening holds the one picture being unpacked: maxUnpacked is for one at a time.
var opening = make(chan struct{}, 1)

var errPicture = errors.New("it couldn't be opened: it may be damaged, or too large")

// fitPicture is a picture as the model can read it: as it came when it's small
// enough and stands the right way up, else drawn again, smaller, upright, as a
// JPEG. It's decoded either way, so one that can't be read is never kept.
func fitPicture(ctx context.Context, mediaType string, data []byte) ([]byte, string, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		if w, h, ok := webpSize(data); ok && mediaType == "image/webp" && max(w, h) <= PictureSide {
			return data, mediaType, nil // read by the model, not by Go: its size is what's held here
		}
		return nil, "", errPicture
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxUnpacked/cfg.Height || unpacked(cfg, format, data) > maxUnpacked {
		return nil, "", errPicture
	}
	select {
	case opening <- struct{}{}:
		defer func() { <-opening }()
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
	var img image.Image
	switch format {
	case "jpeg":
		img, err = jpeg.Decode(bytes.NewReader(data))
	case "png":
		img, err = png.Decode(bytes.NewReader(data))
	case "gif":
		img, err = gif.Decode(bytes.NewReader(data)) // its first picture
	default:
		return nil, "", errPicture
	}
	if err != nil {
		return nil, "", errPicture
	}
	turn := 1
	if format == "jpeg" {
		turn = orientation(data)
	}
	if max(cfg.Width, cfg.Height) <= PictureSide && turn == 1 {
		return data, mediaType, nil
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, drawn(img, turn), &jpeg.Options{Quality: 88}); err != nil {
		return nil, "", errPicture
	}
	return out.Bytes(), "image/jpeg", nil
}

// unpacked is how many bytes Go takes to decode a picture of cfg, read from its header alone.
func unpacked(cfg image.Config, format string, data []byte) int64 {
	pixels := int64(cfg.Width) * int64(cfg.Height)
	if format == "jpeg" {
		samples, progressive := jpegSamples(data)
		if progressive {
			samples *= 5 // each sample's coefficient, 4 bytes, kept until the last scan
		}
		return pixels * samples / 4
	}
	size := int64(4)
	switch cfg.ColorModel {
	case color.Gray16Model:
		size = 2
	case color.RGBA64Model, color.NRGBA64Model:
		size = 8
	}
	if format == "png" && len(data) > 28 && data[28] != 0 {
		size *= 2 // interlaced: each pass is drawn beside the whole
	}
	return pixels * size
}

// jpegSamples is how many samples a JPEG keeps for each 4 of its pixels, from its frame's header, and whether it's
// progressive. One whose header can't be read counts as the most a JPEG has.
func jpegSamples(data []byte) (int64, bool) {
	for i := 2; i+4 <= len(data) && data[i] == 0xff; {
		marker, size := data[i+1], int(binary.BigEndian.Uint16(data[i+2:]))
		if marker == 0xff { // a fill byte
			i++
			continue
		}
		if marker >= 0xc0 && marker <= 0xc2 {
			frame := data[i+4:]
			if len(frame) < 6 || len(frame) < 6+3*int(frame[5]) {
				break
			}
			var top, all int64
			for c := range int(frame[5]) {
				hv := int64(frame[6+3*c+1])
				n := (hv >> 4) * (hv & 15)
				top, all = max(top, n), all+n
			}
			if top == 0 {
				break
			}
			return (4*all + top - 1) / top, marker == 0xc2
		}
		if size < 2 {
			break
		}
		i += 2 + size
	}
	return 16, true
}

// pixelsOf reads img's pixels as At does: straight from its bytes for what a photo or a screenshot decodes to, since a
// large one has tens of millions.
func pixelsOf(img image.Image) func(x, y int) (r, g, b, a uint32) {
	switch m := img.(type) {
	case *image.YCbCr:
		return func(x, y int) (uint32, uint32, uint32, uint32) {
			c := m.COffset(x, y)
			r, g, b := color.YCbCrToRGB(m.Y[m.YOffset(x, y)], m.Cb[c], m.Cr[c])
			return uint32(r) * 0x101, uint32(g) * 0x101, uint32(b) * 0x101, 0xffff
		}
	case *image.NRGBA:
		return func(x, y int) (uint32, uint32, uint32, uint32) {
			p := m.Pix[m.PixOffset(x, y):]
			a := uint32(p[3]) * 0x101
			return uint32(p[0]) * 0x101 * a / 0xffff, uint32(p[1]) * 0x101 * a / 0xffff, uint32(p[2]) * 0x101 * a / 0xffff, a
		}
	}
	return func(x, y int) (uint32, uint32, uint32, uint32) { return img.At(x, y).RGBA() }
}

// drawn is img at most PictureSide a side, each pixel the mean of those it
// stands for, on white, turned as its camera says (EXIF's orientation, 1 to 8).
func drawn(img image.Image, turn int) image.Image {
	b, at := img.Bounds(), pixelsOf(img)
	w, h := b.Dx(), b.Dy()
	nw, nh := w, h
	if side := max(w, h); side > PictureSide {
		nw, nh = max(1, w*PictureSide/side), max(1, h*PictureSide/side)
	}
	outW, outH := nw, nh
	if turn >= 5 {
		outW, outH = nh, nw
	}
	out := image.NewRGBA(image.Rect(0, 0, outW, outH))
	for y := range nh {
		y0, y1 := y*h/nh, max((y+1)*h/nh, y*h/nh+1)
		for x := range nw {
			x0, x1 := x*w/nw, max((x+1)*w/nw, x*w/nw+1)
			var r, g, bl, n uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					cr, cg, cb, ca := at(b.Min.X+sx, b.Min.Y+sy)
					white := uint64(0xffff - ca)
					r, g, bl, n = r+uint64(cr)+white, g+uint64(cg)+white, bl+uint64(cb)+white, n+1
				}
			}
			px, py := x, y
			switch turn {
			case 2:
				px = nw - 1 - x
			case 3:
				px, py = nw-1-x, nh-1-y
			case 4:
				py = nh - 1 - y
			case 5:
				px, py = y, x
			case 6:
				px, py = nh-1-y, x
			case 7:
				px, py = nh-1-y, nw-1-x
			case 8:
				px, py = y, nw-1-x
			}
			out.SetRGBA(px, py, color.RGBA{uint8(r / n >> 8), uint8(g / n >> 8), uint8(bl / n >> 8), 0xff})
		}
	}
	return out
}

// orientation is how a JPEG's camera says it was held (EXIF tag 0x0112), or 1.
func orientation(data []byte) int {
	for at := 2; at+4 <= len(data) && data[at] == 0xff; {
		marker, size := data[at+1], int(binary.BigEndian.Uint16(data[at+2:]))
		if marker == 0xda || size < 2 || at+2+size > len(data) {
			break
		}
		seg := data[at+4 : at+2+size]
		at += 2 + size
		tiff, ok := bytes.CutPrefix(seg, []byte("Exif\x00\x00"))
		if marker != 0xe1 || !ok || len(tiff) < 8 {
			continue
		}
		var order binary.ByteOrder = binary.BigEndian
		if tiff[0] == 'I' {
			order = binary.LittleEndian
		}
		dir := int64(order.Uint32(tiff[4:]))
		if dir+2 > int64(len(tiff)) {
			break
		}
		for i := range int64(order.Uint16(tiff[dir:])) {
			e := dir + 2 + 12*i
			if e+12 > int64(len(tiff)) {
				break
			}
			if order.Uint16(tiff[e:]) == 0x0112 {
				if o := int(order.Uint16(tiff[e+8:])); o >= 1 && o <= 8 {
					return o
				}
			}
		}
		break
	}
	return 1
}

// webpSize is a WebP picture's size, from its header.
func webpSize(d []byte) (w, h int, ok bool) {
	if len(d) < 30 || string(d[:4]) != "RIFF" || string(d[8:12]) != "WEBP" {
		return 0, 0, false
	}
	switch string(d[12:16]) {
	case "VP8X":
		return 1 + int(d[24]) + int(d[25])<<8 + int(d[26])<<16, 1 + int(d[27]) + int(d[28])<<8 + int(d[29])<<16, true
	case "VP8 ":
		return int(binary.LittleEndian.Uint16(d[26:])) & 0x3fff, int(binary.LittleEndian.Uint16(d[28:])) & 0x3fff, true
	case "VP8L":
		v := binary.LittleEndian.Uint32(d[21:])
		return 1 + int(v&0x3fff), 1 + int(v>>14&0x3fff), true
	}
	return 0, 0, false
}
