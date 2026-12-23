package attach

import (
	"encoding/binary"
	"image"
	"image/color"
	"testing"
)

// frame is a JPEG up to its frame's header, all that's read of it before it's opened: its kind, its size, and each
// colour's sampling.
func frame(marker byte, w, h uint16, sampling ...byte) []byte {
	out := []byte{0xff, 0xd8, 0xff, 0xe0, 0, 4, 1, 2, 0xff, marker, 0, byte(8 + 3*len(sampling)), 8}
	out = binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(out, h), w)
	out = append(out, byte(len(sampling)))
	for i, s := range sampling {
		out = append(out, byte(i+1), s, 0)
	}
	return out
}

// What a picture takes is what Go keeps while it decodes it, for each kind that takes more than it looks.
func TestWhatAPictureUnpacksToIsCounted(t *testing.T) {
	png := func(interlaced byte) []byte { return append(make([]byte, 28), interlaced) }
	const mp = 1000 * 1000
	for name, c := range map[string]struct {
		format string
		model  color.Model
		data   []byte
		want   int64
	}{
		"8 bits a channel":               {"png", color.NRGBAModel, png(0), 4 * mp},
		"16 bits a channel":              {"png", color.NRGBA64Model, png(0), 8 * mp},
		"16 bits, no transparency":       {"png", color.RGBA64Model, png(0), 8 * mp},
		"16 bits of grey":                {"png", color.Gray16Model, png(0), 2 * mp},
		"interlaced":                     {"png", color.NRGBAModel, png(1), 8 * mp},
		"a phone's photo":                {"jpeg", color.YCbCrModel, frame(0xc0, 1000, 1000, 0x22, 0x11, 0x11), 3 * mp / 2},
		"its colours whole":              {"jpeg", color.YCbCrModel, frame(0xc0, 1000, 1000, 0x11, 0x11, 0x11), 3 * mp},
		"a photo for the web":            {"jpeg", color.YCbCrModel, frame(0xc2, 1000, 1000, 0x22, 0x11, 0x11), 15 * mp / 2},
		"for the web, its colours whole": {"jpeg", color.YCbCrModel, frame(0xc2, 1000, 1000, 0x11, 0x11, 0x11), 15 * mp},
		"a header that can't be read":    {"jpeg", color.YCbCrModel, []byte{0xff, 0xd8, 0xff}, 20 * mp},
		"no sampling":                    {"jpeg", color.YCbCrModel, frame(0xc0, 1000, 1000, 0), 20 * mp},
	} {
		if got := unpacked(image.Config{Width: 1000, Height: 1000, ColorModel: c.model}, c.format, c.data); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}
