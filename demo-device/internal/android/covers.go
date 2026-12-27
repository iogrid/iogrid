package android

// What lies over what. The box that Android names for a thing is where the thing would be if nothing lay over it: a finger on its middle can hit
// the keyboard, the bar with Copy and Paste, or another thing of the same app.

// box is left, top, right and bottom in points.
type box [4]int

func (b box) empty() bool { return b[2] <= b[0] || b[3] <= b[1] }

func (b box) size() int { return (b[2] - b[0]) * (b[3] - b[1]) }

// in is its middle and its size as parts of the glass.
func (b box) in(glass [2]int) (x, y, w, h float64) {
	return part(b[0]+b[2], 2*glass[0]), part(b[1]+b[3], 2*glass[1]), part(b[2]-b[0], glass[0]), part(b[3]-b[1], glass[1])
}

// free is the largest part of a box that none of the others lies over.
func (b box) free(over []box) (most box) {
	parts := []box{b}
	for _, o := range over {
		var left []box
		for _, p := range parts {
			left = append(left, p.beside(o)...)
		}
		parts = left
	}
	for _, p := range parts {
		if p.size() > most.size() {
			most = p
		}
	}
	return most
}

// beside is what is left of a box when another one lies over it.
func (b box) beside(o box) (left []box) {
	both := box{max(b[0], o[0]), max(b[1], o[1]), min(b[2], o[2]), min(b[3], o[3])}
	if both.empty() {
		return []box{b}
	}
	for _, p := range []box{{b[0], b[1], b[2], both[1]}, {b[0], both[3], b[2], b[3]}, {b[0], both[1], both[0], both[3]}, {both[2], both[1], b[2], both[3]}} {
		if !p.empty() {
			left = append(left, p)
		}
	}
	return left
}

// around is the smallest box with all of these in it.
func around(all []box) (one box) {
	for i, b := range all {
		if i == 0 {
			one = b
		}
		one = box{min(one[0], b[0]), min(one[1], b[1]), max(one[2], b[2]), max(one[3], b[3])}
	}
	return one
}

// covered says whether a finger on the middle of a thing is for another one of the same window that is drawn later. What takes no finger, as a
// white ground, lets it through to the thing below, as Android does; one that is switched off keeps it.
func covered(all []node, i int, at box) bool {
	x, y := (at[0]+at[2])/2, (at[1]+at[3])/2
	for j, o := range all {
		if j != i && o.touched() && o.Box[0] <= x && x < o.Box[2] && o.Box[1] <= y && y < o.Box[3] && later(all, j, i) {
			return true
		}
	}
	return false
}

// later says whether a is drawn after b, and neither is in the other. Where Android does not say in which order, nothing is.
func later(all []node, a, b int) bool {
	wayOf := func(i int) (way []int) {
		for ; i >= 0; i = all[i].In {
			way = append(way, i)
		}
		return way
	}
	of, to := wayOf(a), wayOf(b)
	i, j := len(of)-1, len(to)-1
	for i >= 0 && j >= 0 && of[i] == to[j] {
		i, j = i-1, j-1
	}
	if i < 0 || j < 0 {
		return false
	}
	first, second := all[to[j]], all[of[i]]
	return first.Order > 0 && second.Order > first.Order
}
