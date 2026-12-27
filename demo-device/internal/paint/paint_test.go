package paint

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// scribe stands for the encoder: what it was asked is what comes out.
type scribe struct {
	mu     sync.Mutex
	form   [2]int
	rates  []int
	closed bool
	skips  int // so many pictures are left out
	saw    []*image.YCbCr
	first  bool
}

func (s *scribe) Encode(p *image.YCbCr, key bool, _ time.Duration) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.skips > 0 {
		s.skips--
		return nil, false, nil
	}
	mine := *p
	mine.Y = bytes.Clone(p.Y)
	s.saw = append(s.saw, &mine)
	key, s.first = key || !s.first, true
	return []byte("a picture"), key, nil
}
func (s *scribe) Rate(fps, kbps int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rates = append(s.rates, fps, kbps)
	return nil
}
func (s *scribe) Codec() string { return "avc1.42c01f" }
func (s *scribe) Close()        { s.mu.Lock(); defer s.mu.Unlock(); s.closed = true }

type shown struct {
	form wire.Form
	kind byte
	key  bool
	data []byte
	at   time.Time
}

type easel struct {
	*Painter
	t    *testing.T
	out  chan shown
	mu   sync.Mutex
	made []*scribe
}

func newEasel(t *testing.T) *easel {
	e := &easel{t: t, out: make(chan shown, 100)}
	var form wire.Form
	e.Painter = &Painter{New: func(width, height, _, _ int) (Encoder, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.made = append(e.made, &scribe{form: [2]int{width, height}})
		return e.made[len(e.made)-1], nil
	}, Form: func(f wire.Form) { form = f }, Picture: func(kind byte, key bool, data []byte) { e.out <- shown{form, kind, key, data, time.Now()} }}
	e.Start(2500)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return e
}

func (e *easel) scribe(n int) *scribe { e.mu.Lock(); defer e.mu.Unlock(); return e.made[n] }

// show gives a picture of one colour, with room behind each row as Android has it.
func (e *easel) show(width, height int, c color.RGBA, change ...int) {
	stride := 4*width + 32
	pixels := make([]byte, stride*(height-1)+4*width)
	for y := range height {
		for x := range width {
			copy(pixels[y*stride+4*x:], []byte{c.R, c.G, c.B, 255})
		}
	}
	for _, y := range change {
		copy(pixels[y*stride:], []byte{255, 255, 255, 255})
	}
	e.Take(width, height, stride, pixels)
}

func (e *easel) next(what string) shown {
	e.t.Helper()
	select {
	case s := <-e.out:
		return s
	case <-time.After(5 * time.Second):
		e.t.Fatalf("never came: %s", what)
		return shown{}
	}
}

func (e *easel) nothing(long time.Duration) {
	e.t.Helper()
	select {
	case s := <-e.out:
		e.t.Errorf("a picture that nobody needs: %+v", s)
	case <-time.After(long):
	}
}

var green = color.RGBA{0, 160, 80, 255}

func TestVideo(t *testing.T) {
	e := newEasel(t)
	e.show(64, 128, green)
	e.nothing(100 * time.Millisecond) // the visitor has no phone yet
	e.Show()
	first := e.next("the first picture")
	if !first.key || first.kind != wire.H264 || first.form != (wire.Form{Width: 64, Height: 128, Codec: "avc1.42c01f"}) {
		t.Errorf("the first one: %+v", first)
	}
	before := first.at
	for i := range sharper {
		s := e.next("the same one, sharper")
		if wait := s.at.Sub(before); s.key || wait < sharper[i]-5*time.Millisecond {
			t.Errorf("after %v came %+v", wait, s)
		}
		before = s.at
	}
	e.nothing(300 * time.Millisecond)
	e.show(64, 128, green) // the same
	e.nothing(100 * time.Millisecond)
	e.Key()
	if s := e.next("a key frame"); !s.key {
		t.Error("what was asked for is no key frame")
	}
	e.nothing(300 * time.Millisecond)

	e.Rate(900)
	e.show(64, 128, green, 70)
	e.next("a point")
	if saw := e.scribe(0).saw; saw[len(saw)-1].Y[70*64] != 235 || saw[len(saw)-1].Y[72*64] != saw[0].Y[0] {
		t.Error("the encoder does not see what has changed, or sees more")
	}
	if rates := e.scribe(0).rates; !slices.Equal(rates, []int{18, 900}) {
		t.Errorf("rates: %v", rates)
	}

	e.show(128, 64, green)
	turned := e.next("the phone on its side")
	for turned.form.Width == 64 {
		turned = e.next("the phone on its side")
	}
	if !turned.key || turned.form != (wire.Form{Width: 128, Height: 64, Codec: "avc1.42c01f"}) || !e.scribe(0).closed {
		t.Errorf("after a turn: %+v", turned)
	}
}

// What the encoder leaves out is still owed, and so is a key frame.
func TestLeftOut(t *testing.T) {
	e := newEasel(t)
	e.show(64, 128, green)
	e.Show()
	for range 1 + len(sharper) {
		e.next("the beginning")
	}
	s := e.scribe(0)
	s.mu.Lock()
	s.skips = 3
	s.mu.Unlock()
	from := time.Now()
	e.Key()
	e.show(64, 128, green, 10)
	got := e.next("the picture that was left out")
	if long := got.at.Sub(from); !got.key || long < 60*time.Millisecond || long > time.Second {
		t.Errorf("after %v: %+v", long, got)
	}
}

func TestStillPicturesInJPEG(t *testing.T) {
	e := newEasel(t)
	e.JPEG(true)
	e.show(64, 128, green)
	e.Show()
	first := e.next("the first picture")
	if !first.key || first.kind != wire.JPEG || first.form.Codec != "jpeg" {
		t.Errorf("the first one: %+v", first)
	}
	picture, err := jpeg.Decode(bytes.NewReader(first.data))
	if err != nil {
		t.Fatal(err)
	}
	if r, g, b, _ := picture.At(30, 30).RGBA(); r>>8 > 8 || g>>8 < 152 || g>>8 > 168 || b>>8 < 72 || b>>8 > 88 {
		t.Errorf("the colour is %d %d %d", r>>8, g>>8, b>>8)
	}
	e.nothing(300 * time.Millisecond) // it is as sharp as it gets
	e.show(64, 128, green, 1)
	e.show(64, 128, green, 2)
	e.next("another")
	e.JPEG(false)
	if s := e.next("video"); !s.key || s.kind != wire.H264 || s.form.Codec != "avc1.42c01f" {
		t.Errorf("after the change: %+v", s)
	}
}

// The colours as BT.709 writes them, and only the rows that were asked for.
func TestColours(t *testing.T) {
	for _, one := range []struct {
		c         color.RGBA
		y, cb, cr byte
	}{
		{color.RGBA{0, 0, 0, 255}, 16, 128, 128}, {color.RGBA{255, 255, 255, 255}, 235, 128, 128}, {color.RGBA{255, 0, 0, 255}, 63, 102, 240},
		{color.RGBA{0, 255, 0, 255}, 173, 42, 26}, {color.RGBA{0, 0, 255, 255}, 32, 240, 118}, {color.RGBA{128, 128, 128, 255}, 126, 128, 128},
	} {
		from, to := image.NewRGBA(image.Rect(0, 0, 4, 8)), image.NewYCbCr(image.Rect(0, 0, 4, 8), image.YCbCrSubsampleRatio420)
		for i := range 32 {
			from.SetRGBA(i%4, i/4, one.c)
		}
		toYUV(to, from, 3, 5)
		at := to.YOffset(1, 3)
		if c := to.COffset(1, 3); to.Y[at] != one.y || to.Cb[c] != one.cb || to.Cr[c] != one.cr {
			t.Errorf("%v is %d %d %d, and not %d %d %d", one.c, to.Y[at], to.Cb[c], to.Cr[c], one.y, one.cb, one.cr)
		}
		if to.Y[to.YOffset(0, 1)] != 0 || to.Y[to.YOffset(0, 6)] != 0 {
			t.Error("rows were converted that nobody has asked for")
		}
	}
}

func BenchmarkTake(b *testing.B) {
	p := &Painter{}
	p.Start(2500)
	const stride = 4*720 + 64
	pixels := [2][]byte{make([]byte, stride*1280), bytes.Repeat([]byte{200}, stride*1280)}
	yuv := image.NewYCbCr(image.Rect(0, 0, 720, 1280), image.YCbCrSubsampleRatio420)
	n := 0
	for b.Loop() {
		p.Take(720, 1280, stride, pixels[n%2])
		toYUV(yuv, p.last, 0, 1280)
		n++
	}
}

// On a slow line there are fewer pictures, one as far from the other, and on a very slow one still enough to follow.
func TestSmooth(t *testing.T) {
	for kbps, fps := range map[int]int{200: 8, 700: 14, 1500: 30, 6000: 30} {
		if got := smooth(kbps); got != fps {
			t.Errorf("%d kbit/s: %d pictures a second, want %d", kbps, got, fps)
		}
	}
}
