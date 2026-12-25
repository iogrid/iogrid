package direct

import "time"

const (
	// ofUse: whoever touches a phone and sees nothing happen does not want it any more, and touches again. When a line has stood
	// still, all of that would come at once, on whatever is on the glass by then.
	ofUse  = 2 * time.Second
	window = 30 * time.Second
)

// delay says how much longer than others something from the relay was on its way. Each message has the time at which it came there,
// counted from the beginning of this connection. The two clocks need not agree on anything: the message that was fastest in the last half
// minute, or in the one before, is taken for one that nothing has held up. So a clock that runs wrong, or jumps, is no matter after a minute.
type delay struct {
	from          time.Time // any time, for our clock
	begun         time.Time // of this half minute
	least, before time.Duration
}

func (d *delay) of(at int64, now time.Time) time.Duration {
	if d.from.IsZero() {
		d.from = now
	}
	took := now.Sub(d.from) - time.Duration(at)*time.Millisecond
	switch {
	case d.begun.IsZero():
		d.begun, d.least, d.before = now, took, took
	case now.Sub(d.begun) >= window:
		d.begun, d.before, d.least = now, d.least, took
	}
	d.least = min(d.least, took)
	return took - min(d.least, d.before)
}
