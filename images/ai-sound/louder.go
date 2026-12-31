package main

import (
	"encoding/binary"
	"math"
	"slices"
)

const (
	// ceiling is the loudest sample of a voice that was made louder. A little stays free above it, for mp3 and opus
	// do not give back every sample as it was.
	ceiling = 0.84
	// back is how long a voice that was held back takes to be nearly as loud as before, in seconds.
	back = 0.05
)

// louder raises a voice by the same factor from its first sample to its last, so that a quiet word stays a quiet one.
// What would come above the ceiling is held back: the factor goes down smoothly in the five milliseconds before it,
// and slowly up again after it. So it gives every sample five milliseconds late, and no filter has to look at the
// sound first. It is here and not in ffmpeg, because the one on a Mac has no filter that could do it
// (images/ai-mac/build.sh).
//
// Nil is a voice that stays as it is.
type louder struct {
	factor float64
	up     float64   // so much of the way back to the full factor in each sample
	at     int       // where the oldest sample stands in the three below
	waits  []float64 // the samples of the last five milliseconds, louder
	needs  []float64 // for each of them, what keeps it under the ceiling: 1 or less
	holds  []float64 // the smallest of these at each moment, which goes up slowly
	least  float64   // of needs
	hold   float64   // the last one of holds
	sum    float64   // of holds
	early  int       // so many samples have to come before the first one goes
	half   []byte    // the first byte of a sample
}

// newLouder makes the voice so many decibels louder.
func newLouder(rate int, decibels float64) *louder {
	if decibels == 0 {
		return nil
	}
	n := max(1, rate/200)
	one := slices.Repeat([]float64{1}, n)
	return &louder{
		factor: math.Pow(10, decibels/20), up: 1 - math.Exp(-1/(back*float64(rate))),
		waits: make([]float64, n), needs: one, holds: slices.Clone(one), least: 1, hold: 1, sum: float64(n), early: n - 1,
	}
}

// hear takes a piece of the sound and gives what can go on.
func (l *louder) hear(sound []byte) []byte {
	if l == nil {
		return sound
	}
	// A piece may end in the middle of a sample.
	sound = append(l.half, sound...)
	whole := len(sound) &^ 1
	l.half = slices.Clone(sound[whole:])
	out := make([]byte, 0, whole)
	for i := 0; i < whole; i += 2 {
		out = l.next(out, float64(int16(binary.LittleEndian.Uint16(sound[i:])))/(1<<15))
	}
	return out
}

// rest gives the last five milliseconds, once the voice is over.
func (l *louder) rest() (out []byte) {
	if l == nil {
		return nil
	}
	for range len(l.waits) - 1 {
		out = l.next(out, 0)
	}
	return out
}

// next takes one sample, and adds the one of five milliseconds ago to out.
func (l *louder) next(out []byte, sample float64) []byte {
	sample *= l.factor
	need := 1.0
	if high := math.Abs(sample); high > ceiling {
		need = ceiling / high
	}
	gone := l.needs[l.at]
	l.waits[l.at], l.needs[l.at] = sample, need
	if need <= l.least {
		l.least = need
	} else if gone == l.least {
		l.least = slices.Min(l.needs)
	}
	// Down at once and up slowly. The middle of the last five milliseconds of that is smooth, and never more than what
	// any sample in them needs, the oldest one too.
	l.hold = min(l.least, l.hold+(1-l.hold)*l.up)
	l.sum += l.hold - l.holds[l.at]
	l.holds[l.at] = l.hold
	l.at = (l.at + 1) % len(l.waits)
	if l.early > 0 {
		l.early--
		return out
	}
	v := l.waits[l.at] * l.sum / float64(len(l.holds))
	return binary.LittleEndian.AppendUint16(out, uint16(int16(math.Round(v*(1<<15)))))
}
