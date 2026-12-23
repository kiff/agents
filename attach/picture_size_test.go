package attach

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// peak is the most heap f takes at once, in MB, read while it runs.
func peak(f func()) int64 {
	heap := func() int64 {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int64(m.HeapInuse)
	}
	runtime.GC()
	was := heap()
	var top atomic.Int64
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
				top.Store(max(top.Load(), heap()))
			}
		}
	}()
	f()
	close(stop)
	<-done
	return (top.Load() - was) >> 20
}

// The limit is held by what opening a picture takes, measured: the worst of each kind just under it takes little more
// than it, decoded and drawn smaller; one past it takes nothing. A phone's 48 megapixels stay well under.
func TestOpeningAPictureStaysUnderItsLimit(t *testing.T) {
	encoded := func(img image.Image) []byte {
		var b bytes.Buffer
		if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	deep := func(side int) []byte {
		img := image.NewNRGBA64(image.Rect(0, 0, side, side))
		img.Pix[7] = 1 // not opaque, so it's kept whole
		return encoded(img)
	}
	clear := image.NewNRGBA(image.Rect(0, 0, 5600, 5600))
	clear.Pix[3] = 1
	photo := func(r image.Rectangle, ratio image.YCbCrSubsampleRatio) []byte {
		var b bytes.Buffer
		if err := jpeg.Encode(&b, image.NewYCbCr(r, ratio), nil); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	const limit = maxUnpacked >> 20
	for name, c := range map[string]struct {
		mediaType string
		data      []byte
		kept      bool
		most      int64
	}{
		"16 bits, just under":   {"image/png", deep(3960), true, limit + 40},
		"16 bits, past it":      {"image/png", deep(4400), false, 10},
		"8 bits, just under":    {"image/png", encoded(clear), true, limit + 40},
		"in RGB, just under":    {"image/jpeg", blank(4000, 4400, "RGB"), true, limit + 40},
		"in RGB, past it":       {"image/jpeg", blank(6000, 6600, "RGB"), false, 10},
		"for print, just under": {"image/jpeg", blank(4000, 3900, "CMYK"), true, limit + 40},
		"for print, past it":    {"image/jpeg", blank(5000, 6000, "CMYK"), false, 10},
		"a phone's largest":     {"image/jpeg", photo(image.Rect(0, 0, 8064, 6048), image.YCbCrSubsampleRatio420), true, limit},
	} {
		var err error
		took := peak(func() { _, _, err = fitPicture(context.Background(), c.mediaType, c.data) })
		if (err == nil) != c.kept || took > c.most {
			t.Errorf("%s: %v, %d MB at its most, want at most %d", name, err, took, c.most)
		}
	}
}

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

// blank is a whole JPEG of that size whose colours are all kept at full size, every block of it empty: a few hundred KB.
func blank(w, h uint16, ids string) []byte {
	out := []byte{0xff, 0xd8, 0xff, 0xee, 0, 14}
	out = append(append(out, "Adobe"...), 0, 100, 0, 0, 0, 0, 0) // no transform: RGB, or CMYK
	out = append(out, 0xff, 0xdb, 0, 67, 0)
	out = append(out, bytes.Repeat([]byte{1}, 64)...)
	out = append(out, 0xff, 0xc0, 0, byte(8+3*len(ids)), 8)
	out = binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(out, h), w)
	out = append(out, byte(len(ids)))
	for _, id := range []byte(ids) {
		out = append(out, id, 0x11, 0)
	}
	for _, class := range []byte{0x00, 0x10} { // one code, one bit long: nothing here
		out = append(append(out, 0xff, 0xc4, 0, 20, class, 1), make([]byte, 16)...)
	}
	out = append(out, 0xff, 0xda, 0, byte(6+2*len(ids)), byte(len(ids)))
	for _, id := range []byte(ids) {
		out = append(out, id, 0)
	}
	out = append(out, 0, 63, 0)
	blocks := (int(w) + 7) / 8 * ((int(h) + 7) / 8) * len(ids)
	return append(append(out, make([]byte, (2*blocks+7)/8)...), 0xff, 0xd9)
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
		"its colours whole":              {"jpeg", color.YCbCrModel, frame(0xc0, 1000, 1000, 0x11, 0x11, 0x11), 7 * mp},
		"for print":                      {"jpeg", color.CMYKModel, frame(0xc0, 1000, 1000, 0x11, 0x11, 0x11, 0x11), 8 * mp},
		"a photo for the web":            {"jpeg", color.YCbCrModel, frame(0xc2, 1000, 1000, 0x22, 0x11, 0x11), 15 * mp / 2},
		"for the web, its colours whole": {"jpeg", color.YCbCrModel, frame(0xc2, 1000, 1000, 0x11, 0x11, 0x11), 19 * mp},
		"a header that can't be read":    {"jpeg", color.YCbCrModel, []byte{0xff, 0xd8, 0xff}, 24 * mp},
		"no sampling":                    {"jpeg", color.YCbCrModel, frame(0xc0, 1000, 1000, 0), 24 * mp},
	} {
		if got := unpacked(image.Config{Width: 1000, Height: 1000, ColorModel: c.model}, c.format, c.data); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}
