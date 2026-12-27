package paint

import (
	"bytes"
	"image"
	"image/jpeg"
	"time"
)

// Now is a copy of what is on the glass, nil before the first picture. It takes a millisecond, and the film waits for nothing else.
func (p *Painter) Now() *image.RGBA {
	p.glass.Lock()
	defer p.glass.Unlock()
	if p.last == nil {
		return nil
	}
	return &image.RGBA{Pix: bytes.Clone(p.last.Pix), Stride: p.last.Stride, Rect: p.last.Rect}
}

// Since is when something on the glass has changed last.
func (p *Painter) Since() time.Time {
	p.glass.Lock()
	defer p.glass.Unlock()
	return p.moved
}

// JPEG packs one picture.
func JPEG(picture *image.RGBA, quality int) ([]byte, error) {
	var out bytes.Buffer
	err := jpeg.Encode(&out, picture, &jpeg.Options{Quality: quality})
	return out.Bytes(), err
}

// Small makes a picture smaller until its longer side has this many points: each new one is the middle of all that lie under it, so thin lines
// and small letters stay. One that is small enough stays as it is.
func Small(from *image.RGBA, longest int) *image.RGBA {
	w, h := from.Rect.Dx(), from.Rect.Dy()
	if max(w, h) <= longest {
		return from
	}
	wide, high := max(w*longest/max(w, h), 1), max(h*longest/max(w, h), 1)
	to := image.NewRGBA(image.Rect(0, 0, wide, high))
	sum := make([]uint64, 4*wide) // of one row
	for y := range high {
		clear(sum)
		// In parts of a point: rows top to bottom of the picture before lie under this one.
		top, bottom := y*h, (y+1)*h
		for row := top / high; row*high < bottom; row++ {
			tall := uint64(min(bottom, (row+1)*high) - max(top, row*high))
			line := from.Pix[row*from.Stride:]
			for x := range wide {
				left, right := x*w, (x+1)*w
				var r, g, b, a uint64
				for column := left / wide; column*wide < right; column++ {
					part := uint64(min(right, (column+1)*wide) - max(left, column*wide))
					at := line[4*column:][:4]
					r, g, b, a = r+part*uint64(at[0]), g+part*uint64(at[1]), b+part*uint64(at[2]), a+part*uint64(at[3])
				}
				one := sum[4*x:][:4]
				one[0], one[1], one[2], one[3] = one[0]+tall*r, one[1]+tall*g, one[2]+tall*b, one[3]+tall*a
			}
		}
		all := uint64(w) * uint64(h)
		row := to.Pix[y*to.Stride:]
		for i, s := range sum {
			row[i] = uint8((s + all/2) / all)
		}
	}
	return to
}

// Clockwise turns a picture by a quarter.
func Clockwise(from *image.RGBA) *image.RGBA {
	w, h := from.Rect.Dx(), from.Rect.Dy()
	to := image.NewRGBA(image.Rect(0, 0, h, w))
	for y := range h {
		for x := range w {
			copy(to.Pix[x*to.Stride+4*(h-1-y):][:4], from.Pix[y*from.Stride+4*x:][:4])
		}
	}
	return to
}
