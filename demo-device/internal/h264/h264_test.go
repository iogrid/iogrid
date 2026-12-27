package h264

import (
	"fmt"
	"image"
	"math"
	"os"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// lib is the library of fetch.sh. check.sh fetches it; a run without it says that it has not looked.
func lib(t testing.TB) string {
	file := os.Getenv("OPENH264")
	if file == "" {
		t.Skip("NOT RUN: OPENH264 names no library (check.sh does)")
	}
	return file
}

const wide, high = 720, 1280

// glass is a picture like one of an app: areas, lines of something like text, and a part that moves.
func glass(n int) *image.YCbCr {
	p := image.NewYCbCr(image.Rect(0, 0, wide, high), image.YCbCrSubsampleRatio420)
	for y := range high {
		for x := range wide {
			v := byte(210)
			if (y+4*n)/16%3 == 0 && (x*7+(y+4*n)/16*13)%11 < 5 {
				v = 40
			}
			p.Y[y*p.YStride+x] = v
		}
	}
	for i := range p.Cb {
		p.Cb[i], p.Cr[i] = byte(100+i/p.CStride/16), byte(150-i%p.CStride/16)
	}
	return p
}

func same(a, b *image.YCbCr) float64 {
	sum := 0.0
	for y := range high {
		for x := range wide {
			d := float64(a.Y[y*a.YStride+x]) - float64(b.Y[y*b.YStride+x])
			sum += d * d
		}
	}
	return 10 * math.Log10(255*255/(sum/(wide*high)+1e-9)) // PSNR
}

// units gives the kinds of the NAL units.
func units(data []byte) (all []byte) {
	for i := 0; i+4 < len(data); i++ {
		if data[i] == 0 && data[i+1] == 0 && data[i+2] == 1 {
			all = append(all, data[i+3]&0x1f)
		}
	}
	return all
}

func TestStream(t *testing.T) {
	e, err := Open(lib(t), wide, high, 30, 2500)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	d := decode(t)
	size, keys, left := 0, 0, 0
	var longest time.Duration
	for n := range 90 {
		picture := glass(n)
		from := time.Now()
		data, isKey, err := e.Encode(picture, n == 40, time.Duration(n)*time.Second/30)
		longest = max(longest, time.Since(from))
		if err != nil {
			t.Fatal(err)
		}
		if len(data) == 0 {
			left++
			continue
		}
		if size += len(data); isKey {
			keys++
			if u := units(data); len(u) != 3 || u[0] != 7 || u[1] != 8 || u[2] != 5 {
				t.Errorf("a key frame has the units %v", u)
			}
		} else if u := units(data); len(u) != 1 || u[0] != 1 {
			t.Errorf("picture %d has the units %v", n, u)
		}
		if out := d.next(data); out == nil {
			t.Fatalf("picture %d is not decoded at once", n)
		} else if like := same(picture, out); like < 25 {
			t.Errorf("picture %d is not like what went in: %.1f dB", n, like)
		}
	}
	if keys != 2 {
		t.Errorf("%d key frames, and there should be the first one and the one that was asked for", keys)
	}
	if e.Codec() != "avc1.42c01f" {
		t.Errorf("the codec is %s", e.Codec())
	}
	if kbps := size * 8 / 3 / 1000; kbps > 3200 {
		t.Errorf("%d kbit/s, and 2500 were allowed", kbps)
	}
	t.Logf("%d KB in 3 s, %d left out, longest %v", size>>10, left, longest)
}

func TestRate(t *testing.T) {
	e, err := Open(lib(t), wide, high, 30, 400)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	second := func(from int) (size int) {
		for n := range 60 {
			data, _, err := e.Encode(glass(5*(from+n)), false, time.Duration(from+n)*time.Second/30)
			if err != nil {
				t.Fatal(err)
			}
			size += len(data)
		}
		return size
	}
	second(0)
	few := second(60)
	if err := e.Rate(30, 6000); err != nil {
		t.Fatal(err)
	}
	many := second(120)
	if err := e.Rate(30, 400); err != nil {
		t.Fatal(err)
	}
	second(180)
	again := second(240)
	if many < 2*few || again > many/2 || few > 2*400*1000/8*3/2 {
		t.Errorf("400 kbit/s: %d bytes in 2 s, 6000: %d, 400 again: %d", few, many, again)
	}
}

// Told that fewer pictures come, it gives each of them more: what is left out for want of room is what the visitor sees as a stop.
func TestFewer(t *testing.T) {
	left := func(told int) (out int) {
		e, err := Open(lib(t), wide, high, told, 1500)
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		if err := e.Rate(told, 1500); err != nil {
			t.Fatal(err)
		}
		for n := range 40 {
			data, _, err := e.Encode(glass(n), false, time.Duration(n)*time.Second/10)
			if err != nil {
				t.Fatal(err)
			}
			if len(data) == 0 {
				out++
			}
		}
		return out
	}
	thirty, ten := left(30), left(10)
	t.Logf("of 40 pictures, 10 a second: %d are left out when it expects 30 a second, and %d when it knows", thirty, ten)
	if ten > 2 || ten > thirty {
		t.Error("it leaves pictures out")
	}
}

func TestNotOurs(t *testing.T) {
	lib(t)
	if _, err := Open("/no/such/library.so", wide, high, 30, 2500); err == nil || !strings.Contains(err.Error(), "library.so") {
		t.Errorf("a library that is not there: %v", err)
	}
	if _, err := Open("libc.so.6", wide, high, 30, 2500); err == nil {
		t.Error("another library is taken")
	}
}

func BenchmarkEncode(b *testing.B) {
	e, err := Open(lib(b), wide, high, 30, 2500)
	if err != nil {
		b.Fatal(err)
	}
	defer e.Close()
	var pictures [16]*image.YCbCr
	for i := range pictures {
		pictures[i] = glass(i)
	}
	n := 0
	for b.Loop() {
		if _, _, err := e.Encode(pictures[n%16], false, time.Duration(n)*time.Second/30); err != nil {
			b.Fatal(err)
		}
		n++
	}
}

// decoder is the other half of the library, for these tests.
type decoder struct {
	t     *testing.T
	self  unsafe.Pointer
	table *[10]uintptr
}

func decode(t *testing.T) *decoder {
	handle, err := purego.Dlopen(lib(t), purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		t.Fatal(err)
	}
	create, err := purego.Dlsym(handle, "WelsCreateDecoder")
	if err != nil {
		t.Fatal(err)
	}
	d := &decoder{t: t}
	purego.SyscallN(create, uintptr(unsafe.Pointer(&d.self)))
	d.table = *(**[10]uintptr)(d.self)
	how := &struct { // SDecodingParam
		name        *byte
		load        uint32
		layer       uint8
		concealment int32
		parse       bool
		size, kind  uint32
	}{size: 8}
	if code, _, _ := purego.SyscallN(d.table[0], uintptr(d.self), uintptr(unsafe.Pointer(how))); int32(code) != 0 {
		t.Fatalf("the decoder does not begin: %d", int32(code))
	}
	return d
}

func (d *decoder) next(data []byte) *image.YCbCr {
	planes := new([3]*byte)
	info := new(struct { // SBufferInfo
		ready                 int32
		in, out               uint64
		width, height, format int32
		stride                [2]int32
		planes                [3]*byte
	})
	const decodeFrameNoDelay = 3
	if code, _, _ := purego.SyscallN(d.table[decodeFrameNoDelay], uintptr(d.self), uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)),
		uintptr(unsafe.Pointer(planes)), uintptr(unsafe.Pointer(info))); int32(code) != 0 {
		d.t.Fatalf("not decoded: %d", int32(code))
	}
	if info.ready != 1 {
		return nil
	}
	if info.width != wide || info.height != high {
		d.t.Fatal(fmt.Sprintf("a picture of %d x %d", info.width, info.height))
	}
	p := &image.YCbCr{YStride: int(info.stride[0]), CStride: int(info.stride[1]), Rect: image.Rect(0, 0, wide, high)}
	p.Y = unsafe.Slice(planes[0], p.YStride*high)
	p.Cb, p.Cr = unsafe.Slice(planes[1], p.CStride*high/2), unsafe.Slice(planes[2], p.CStride*high/2)
	return p
}
