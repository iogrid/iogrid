package film

import (
	"bytes"
	"encoding/binary"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/h264"
)

// boxes reads the parts of a file, or of a part.
func boxes(t *testing.T, raw []byte) map[string][]byte {
	t.Helper()
	all := map[string][]byte{}
	for len(raw) > 0 {
		if len(raw) < 8 {
			t.Fatalf("%d bytes are left", len(raw))
		}
		size, head := uint64(binary.BigEndian.Uint32(raw)), uint64(8)
		if size == 1 {
			size, head = binary.BigEndian.Uint64(raw[8:]), 16
		}
		if size < head || size > uint64(len(raw)) {
			t.Fatalf("the part %q has %d bytes, and %d are there", raw[4:8], size, len(raw))
		}
		all[string(raw[4:8])] = raw[head:size]
		raw = raw[size:]
	}
	return all
}

func numbers(raw []byte) (all []uint32) {
	for ; len(raw) >= 4; raw = raw[4:] {
		all = append(all, binary.BigEndian.Uint32(raw))
	}
	return all
}

func TestFilm(t *testing.T) {
	library := os.Getenv("OPENH264")
	if library == "" {
		t.Skip("NOT RUN: OPENH264 names no library (check.sh does)")
	}
	const wide, high = 320, 240
	e, err := h264.Open(library, wide, high, 30, 1000)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	name := filepath.Join(t.TempDir(), "film.mp4")
	if keep := os.Getenv("KEEP_FILM"); keep != "" {
		name = keep
	}
	w, err := Create(name, wide, high)
	if err != nil {
		t.Fatal(err)
	}
	picture := image.NewYCbCr(image.Rect(0, 0, wide, high), image.YCbCrSubsampleRatio420)
	for i := range picture.Cb {
		picture.Cb[i], picture.Cr[i] = 90, 160
	}
	var whole bytes.Buffer
	n := 0
	at := time.Second // somebody has begun to look before there was a picture
	for i := range 30 {
		for k := range picture.Y {
			picture.Y[k] = byte(60 + (k%wide+4*i)/8%2*120)
		}
		data, key, err := e.Encode(picture, i == 20, at)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) > 0 {
			n++
			if err := w.Add(data, key, at); err != nil {
				t.Fatal(err)
			}
			for unit := range units(data) {
				if k := unit[0] & 31; k != 7 && k != 8 {
					whole.Write(u32(uint32(len(unit))))
					whole.Write(unit)
				}
			}
		}
		at += time.Second / 30
		if i == 25 {
			at += 2 * time.Second // nothing moves
		}
	}
	if err := w.Close(at); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	file := boxes(t, raw)
	if !bytes.Equal(file["mdat"], whole.Bytes()) {
		t.Error("the pictures are not what went in")
	}
	movie := boxes(t, file["moov"])
	if long := binary.BigEndian.Uint64(movie["mvhd"][24:]); long < 2.95*clock || long > 3.05*clock {
		t.Errorf("the film is %.2f s long", float64(long)/clock)
	}
	table := boxes(t, boxes(t, boxes(t, boxes(t, movie["trak"])["mdia"])["minf"])["stbl"])
	sizes, places := numbers(table["stsz"])[3:], table["co64"][8:]
	if len(sizes) != n || len(places) != 8*n {
		t.Fatalf("%d sizes and %d places for %d pictures", len(sizes), len(places)/8, n)
	}
	for i, size := range sizes {
		at := binary.BigEndian.Uint64(places[8*i:])
		if one := binary.BigEndian.Uint32(raw[at:]); one+4 != size {
			t.Errorf("picture %d is not at its place", i)
		}
	}
	count := uint32(0)
	for i, times := range numbers(table["stts"])[2:] {
		if i%2 == 0 {
			count += times
		}
	}
	if keys := numbers(table["stss"]); count != uint32(n) || keys[1] != 2 || keys[2] != 1 {
		t.Errorf("times for %d of %d pictures, key frames %v", count, n, keys)
	}
}

func TestNoPicture(t *testing.T) {
	name := filepath.Join(t.TempDir(), "film.mp4")
	w, err := Create(name, 320, 240)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Add([]byte{0, 0, 0, 1, 0x41, 1, 2, 3}, false, 0); err != nil { // no key frame
		t.Error(err)
	}
	if err := w.Close(time.Second); err == nil {
		t.Error("a film without a picture is one")
	}
	if _, err := os.Stat(name); err == nil {
		t.Error("a file that is no film is left")
	}
}

func TestFit(t *testing.T) {
	const w, h, stride = 128, 72, 4*128 + 16
	from := make([]byte, stride*h)
	for y := range h {
		for x := range w {
			copy(from[y*stride+4*x:], []byte{200, 100, 50, 255})
		}
	}
	to := bytes.Repeat([]byte{9}, 4*72*128)
	Fit(to, 72, 128, from, w, h, stride)
	at := func(x, y int) [4]byte { return [4]byte(to[4*(y*72+x):]) }
	if at(36, 64) != [4]byte{200, 100, 50, 255} || at(0, 64) != [4]byte{200, 100, 50, 255} || at(71, 64) != [4]byte{200, 100, 50, 255} {
		t.Errorf("the picture is not in the middle: %v", at(36, 64))
	}
	if at(36, 10) != [4]byte{} || at(36, 120) != [4]byte{} {
		t.Error("above and below is something")
	}
	Fit(to, 72, 128, from, w, h, stride)
	big := make([]byte, 4*200*400)
	Fit(big, 200, 400, to, 72, 128, 4*72) // larger, too
}
