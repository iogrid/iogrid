package paint

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"testing"
)

func filled(w, h int, c color.Color) *image.RGBA {
	p := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(p, p.Rect, image.NewUniform(c), image.Point{}, draw.Src)
	return p
}

func TestSmall(t *testing.T) {
	whole := filled(720, 1280, color.RGBA{10, 20, 30, 255})
	if Small(whole, 1280) != whole {
		t.Error("one that is small enough is not the same")
	}
	draw.Draw(whole, image.Rect(0, 0, 360, 640), image.White, image.Point{}, draw.Src)
	small := Small(whole, 1000)
	if small.Rect != image.Rect(0, 0, 562, 1000) {
		t.Fatalf("it is %v", small.Rect)
	}
	for at, want := range map[image.Point]color.RGBA{{0, 0}: {255, 255, 255, 255}, {280, 499}: {255, 255, 255, 255}, {282, 499}: {10, 20, 30, 255}, {280, 500}: {10, 20, 30, 255}, {561, 999}: {10, 20, 30, 255}} {
		if is := small.RGBAAt(at.X, at.Y); is != want {
			t.Errorf("at %v is %v, want %v", at, is, want)
		}
	}
	// Black and white lines of one point become grey, and not one of the two.
	lines := filled(4, 100, color.Black)
	for y := 0; y < 100; y += 2 {
		draw.Draw(lines, image.Rect(0, y, 4, y+1), image.White, image.Point{}, draw.Src)
	}
	if is := Small(lines, 50).RGBAAt(1, 20); is != (color.RGBA{128, 128, 128, 255}) {
		t.Errorf("the lines are %v", is)
	}
	if is := Small(filled(3000, 2, color.White), 1000).Rect; is != image.Rect(0, 0, 1000, 1) {
		t.Errorf("a line is %v", is)
	}
}

func TestClockwise(t *testing.T) {
	p := filled(3, 2, color.Black)
	p.SetRGBA(0, 0, color.RGBA{1, 0, 0, 255}) // the top left one goes to the top right
	p.SetRGBA(2, 1, color.RGBA{2, 0, 0, 255})
	is := Clockwise(p)
	if is.Rect != image.Rect(0, 0, 2, 3) || is.RGBAAt(1, 0).R != 1 || is.RGBAAt(0, 2).R != 2 {
		t.Errorf("%v %v", is.Rect, is.Pix)
	}
}

// What somebody looks at is a copy: the film goes on over the other one.
func TestNow(t *testing.T) {
	p := &Painter{}
	if p.Now() != nil || !p.Since().IsZero() {
		t.Error("there is something before the first picture")
	}
	p.last = filled(4, 4, color.White)
	is := p.Now()
	clear(p.last.Pix)
	if is.RGBAAt(3, 3) != (color.RGBA{255, 255, 255, 255}) {
		t.Error("it has changed")
	}
	data, err := JPEG(is, 80)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := jpeg.Decode(bytes.NewReader(data)); err != nil || back.Bounds() != is.Rect {
		t.Errorf("%v", err)
	}
}
