package direct

import "time"

// Limit is how often something may happen that the other end can ask for: so many at once, and then one in each
// Every. It is for one goroutine.
type Limit struct {
	Most  int
	Every time.Duration

	used    int
	counted time.Time // until when what is used has been given back
}

// Take takes one, if there is one.
func (l *Limit) Take() bool {
	now := time.Now()
	if back := int(now.Sub(l.counted) / l.Every); back >= l.used {
		l.used, l.counted = 0, now
	} else {
		l.used -= back
		l.counted = l.counted.Add(time.Duration(back) * l.Every)
	}
	if l.used >= l.Most {
		return false
	}
	l.used++
	return true
}
