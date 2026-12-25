package paint

import "image"

// The colours of video as BT.709 has them, in the narrow range: that is what each browser and each decoder knows, and what the encoder
// writes into its stream. Fixed point, 16 bits behind the point.
const (
	yr, yg, yb = 11966, 40254, 4064
	ur, ug, ub = -6596, -22188, 28784
	vr, vg, vb = 28784, -26145, -2639
	half       = 1 << 15
	black      = 16<<16 + half
	grey       = 128<<16 + half
)

// toYUV converts the rows from top to bottom. Two rows have one row of colours, so it begins and ends at even ones.
func toYUV(to *image.YCbCr, from *image.RGBA, top, bottom int) {
	width := from.Rect.Dx()
	for y := top &^ 1; y < bottom; y += 2 {
		row0, row1 := from.Pix[y*from.Stride:][:4*width], from.Pix[(y+1)*from.Stride:][:4*width]
		y0, y1 := to.Y[y*to.YStride:][:width], to.Y[(y+1)*to.YStride:][:width]
		cb, cr := to.Cb[y/2*to.CStride:][:width/2], to.Cr[y/2*to.CStride:][:width/2]
		for x := range cb {
			up, low := (*[8]byte)(row0[8*x:]), (*[8]byte)(row1[8*x:])
			r0, g0, b0 := int32(up[0]), int32(up[1]), int32(up[2])
			r1, g1, b1 := int32(up[4]), int32(up[5]), int32(up[6])
			r2, g2, b2 := int32(low[0]), int32(low[1]), int32(low[2])
			r3, g3, b3 := int32(low[4]), int32(low[5]), int32(low[6])
			y0[2*x] = byte((yr*r0 + yg*g0 + yb*b0 + black) >> 16)
			y0[2*x+1] = byte((yr*r1 + yg*g1 + yb*b1 + black) >> 16)
			y1[2*x] = byte((yr*r2 + yg*g2 + yb*b2 + black) >> 16)
			y1[2*x+1] = byte((yr*r3 + yg*g3 + yb*b3 + black) >> 16)
			r, g, b := (r0+r1+r2+r3+2)>>2, (g0+g1+g2+g3+2)>>2, (b0+b1+b2+b3+2)>>2
			cb[x] = byte((ur*r + ug*g + ub*b + grey) >> 16)
			cr[x] = byte((vr*r + vg*g + vb*b + grey) >> 16)
		}
	}
}
