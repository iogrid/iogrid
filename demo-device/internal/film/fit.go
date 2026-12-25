package film

// Fit draws a picture of any form into one of a fixed form, as large as it goes, in the middle of black. A film has one form from its
// beginning to its end, and a phone can be turned. All are RGBA.
func Fit(to []byte, width, height int, from []byte, w, h, stride int) {
	clear(to)
	wide, high := width, h*width/w
	if high > height {
		wide, high = w*height/h, height
	}
	left, top := (width-wide)/2, (height-high)/2
	for y := range high {
		// Between two rows and two columns, 8 bits behind the point.
		fromY := y * (h - 1) * 256 / max(1, high-1)
		row, below, down := fromY>>8, min(fromY>>8+1, h-1), fromY&255
		up, low := from[row*stride:][:4*w], from[below*stride:][:4*w]
		line := to[4*((top+y)*width+left):][:4*wide]
		for x := range wide {
			fromX := x * (w - 1) * 256 / max(1, wide-1)
			column, next, right := 4*(fromX>>8), 4*min(fromX>>8+1, w-1), fromX&255
			for c := range 3 {
				above := int(up[column+c])*(256-right) + int(up[next+c])*right
				under := int(low[column+c])*(256-right) + int(low[next+c])*right
				line[4*x+c] = byte((above*(256-down) + under*down) >> 16)
			}
			line[4*x+3] = 255
		}
	}
}
