// Package paint makes what a visitor sees from what is on the glass of a phone: raw pictures go in, H.264 or JPEG comes out. The
// phone with Android has no encoder of its own (ADR 0007), so it is done here, beside it.
package paint

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"sync"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// Encoder makes H.264, Constrained Baseline, Annex B. Only one goroutine uses it.
type Encoder interface {
	// Encode gives an access unit, with the parameter sets in front of a key frame. Without data the picture was left out,
	// so that the rate holds.
	Encode(picture *image.YCbCr, key bool, at time.Duration) (data []byte, isKey bool, err error)
	Rate(fps, kbps int) error
	// Codec is its name for a browser, as in avc1.42c01f, from the parameter sets that came out.
	Codec() string
	Close()
}

const (
	h264FPS  = 30
	leastFPS = 8
	jpegFPS  = 10 // each picture is a whole one
	// jpegMost is for one second of JPEG. The relay takes 2 MiB.
	jpegMost = 1_800_000
)

// When nothing moves the same picture goes out again after these times, each time sharper: the rate leaves no room for that while
// something moves.
var sharper = []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond}

// Painter is for one phone.
type Painter struct {
	New func(width, height, fps, kbps int) (Encoder, error)
	// Form comes before the first picture of a new form.
	Form func(wire.Form)
	// Picture gets each one. Nobody changes the data after that.
	Picture func(kind byte, key bool, data []byte)

	glass       sync.Mutex // around the picture as it came
	last        *image.RGBA
	top, bottom int // the rows that have changed since the last one was made
	moved       time.Time

	mu      sync.Mutex // around the orders
	open    bool
	key     bool
	jpeg    bool
	kbps    int
	changed chan struct{}

	// Only Run has these.
	owes    bool // something has changed, and the visitor does not see it yet
	owesKey bool
	sent    time.Time // the last picture
	again   int       // how often it went out while nothing moved
	encoder Encoder
	rate    int
	yuv     *image.YCbCr // what the encoder has seen
	form    wire.Form
	quality int
	begun   time.Time
}

// Start makes it ready to take pictures. The visitor sees nothing before Show.
func (p *Painter) Start(kbps int) {
	p.kbps, p.quality, p.begun, p.changed = kbps, 75, time.Now(), make(chan struct{}, 1)
}

func (p *Painter) order(change func()) {
	p.mu.Lock()
	change()
	p.mu.Unlock()
	p.wake()
}

func (p *Painter) wake() {
	select {
	case p.changed <- struct{}{}:
	default:
	}
}

// Show lets the visitor see the glass from now on.
func (p *Painter) Show() { p.order(func() { p.open = true }) }

// Key asks for a key frame, also when nothing moves.
func (p *Painter) Key() { p.order(func() { p.key = true }) }

// smooth is how many pictures a second go into so many kbit/s. The encoder would leave out one after the other until there are only a few, and
// each of them is large then, because much has moved since the one before.
func smooth(kbps int) int { return min(h264FPS, max(leastFPS, kbps/50)) }

// Rate is in kbit/s.
func (p *Painter) Rate(kbps int) { p.order(func() { p.kbps = kbps }) }

// JPEG or, with false, H.264.
func (p *Painter) JPEG(yes bool) {
	p.order(func() {
		p.key = p.key || p.jpeg != yes
		p.jpeg = yes
	})
}

// Take gets a raw picture and copies what is new in it.
func (p *Painter) Take(width, height, stride int, pixels []byte) {
	width, height = width&^1, height&^1
	p.glass.Lock()
	defer p.glass.Unlock()
	if p.last == nil || p.last.Rect.Dx() != width || p.last.Rect.Dy() != height {
		p.last = image.NewRGBA(image.Rect(0, 0, width, height))
		p.top, p.bottom = 0, height
	}
	first, end := height, 0
	for y := range height {
		mine, new := p.last.Pix[y*p.last.Stride:][:4*width], pixels[y*stride:][:4*width]
		if !bytes.Equal(mine, new) {
			copy(mine, new)
			first, end = min(first, y), y+1
		}
	}
	if first < end {
		p.top, p.bottom = min(p.top, first), max(p.bottom, end)
		p.moved = time.Now()
	}
	if p.top < p.bottom {
		p.wake()
	}
}

// Run makes the pictures until ctx is over.
func (p *Painter) Run(ctx context.Context) error {
	defer p.forget()
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for ctx.Err() == nil {
		left, err := p.next()
		if err != nil {
			return err
		}
		timer.Reset(left)
		select {
		case <-ctx.Done():
		case <-p.changed:
		case <-timer.C:
		}
	}
	return nil
}

// next makes one picture, when it is time for one, and says after which time it is to be called again at the latest.
func (p *Painter) next() (time.Duration, error) {
	const long = time.Hour
	p.mu.Lock()
	open, isJPEG, kbps := p.open, p.jpeg, p.kbps
	p.owesKey = p.owesKey || p.key
	p.key = false
	p.mu.Unlock()
	p.glass.Lock()
	some, fresh := p.last != nil, p.top < p.bottom
	p.glass.Unlock()
	if !open || !some {
		return long, nil
	}
	p.owes = p.owes || fresh
	fps := smooth(kbps)
	if isJPEG {
		fps = jpegFPS
	}
	due := p.sent.Add(time.Second/time.Duration(fps) - time.Millisecond)
	if still := !p.owes && !p.owesKey; still {
		if isJPEG || p.again == len(sharper) {
			return long, nil
		}
		due = p.sent.Add(sharper[p.again])
		if time.Until(due) <= 0 {
			p.again++
		}
	}
	if left := time.Until(due); left > 0 {
		return left, nil
	}
	p.sent = time.Now()
	if p.owes {
		p.again = 0
	}
	if isJPEG {
		p.owes, p.owesKey = false, false
		return 0, p.asJPEG()
	}
	out, isKey, err := p.asH264(p.owesKey, kbps)
	p.owes, p.owesKey = p.owes && !out, p.owesKey && !isKey
	return 0, err
}

func (p *Painter) forget() {
	if p.encoder != nil {
		p.encoder.Close()
	}
	p.encoder, p.yuv = nil, nil
}

func (p *Painter) asJPEG() error {
	p.glass.Lock()
	var out bytes.Buffer
	err := jpeg.Encode(&out, p.last, &jpeg.Options{Quality: p.quality})
	form := wire.Form{Width: p.last.Rect.Dx(), Height: p.last.Rect.Dy(), Codec: "jpeg"}
	p.top, p.bottom = form.Height, 0
	p.glass.Unlock()
	if err != nil {
		return err
	}
	p.forget() // it does not know these rows
	switch size := out.Len(); {
	case size > jpegMost/jpegFPS && p.quality > 30:
		p.quality -= 10
		if size > wire.MaxPicture-1024 {
			return p.asJPEG()
		}
	case size < jpegMost/jpegFPS/2 && p.quality < 75:
		p.quality += 5
	}
	p.out(form, wire.JPEG, true, out.Bytes())
	return nil
}

// asH264 says whether a picture went out, and whether it was a key frame. The encoder may leave one out.
func (p *Painter) asH264(key bool, kbps int) (out, isKey bool, err error) {
	p.glass.Lock()
	width, height := p.last.Rect.Dx(), p.last.Rect.Dy()
	if p.yuv == nil || p.yuv.Rect != p.last.Rect {
		p.forget()
		p.yuv = image.NewYCbCr(p.last.Rect, image.YCbCrSubsampleRatio420)
		p.top, p.bottom = 0, height
	}
	toYUV(p.yuv, p.last, p.top, p.bottom)
	p.top, p.bottom = height, 0
	p.glass.Unlock()
	if p.encoder == nil {
		e, err := p.New(width, height, smooth(kbps), kbps)
		if err != nil {
			return false, false, fmt.Errorf("no encoder for video: %w", err)
		}
		p.encoder, p.rate, key = e, kbps, true
	}
	if p.rate != kbps {
		if err := p.encoder.Rate(smooth(kbps), kbps); err != nil {
			return false, false, err
		}
		p.rate = kbps
	}
	data, isKey, err := p.encoder.Encode(p.yuv, key, time.Since(p.begun))
	if err != nil || len(data) == 0 {
		return false, false, err
	}
	p.out(wire.Form{Width: width, Height: height, Codec: p.encoder.Codec()}, wire.H264, isKey, data)
	return true, isKey, nil
}

func (p *Painter) out(form wire.Form, kind byte, key bool, data []byte) {
	if form != p.form {
		p.form = form
		p.Form(form)
	}
	p.Picture(kind, key, data)
}
