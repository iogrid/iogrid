package main

import (
	"encoding/binary"
	"math"
	"slices"
)

// A silence is counted in pieces of 10 ms. At each end of it up to one of them is voice too, so these are two less than
// what nobody shall ever hear: 0.8 s inside a text, and 0.3 s after it.
const (
	longPause  = 78
	shortPause = 50 // what is made of a longer one
	lastPause  = 28
)

// quiet is so much of the power of the voice, 40 decibels below it: a breath is louder than that, and so is the end of a
// word. It is measured against the voice, because one voice is ten times as loud as another.
const quiet = 1e-4

// shorter makes a natural pause of a long one. ZONOS3 sometimes says nothing for more than a second between two
// sentences. The beginning and the end of such a silence stay as they are, for a word fades out into the one and comes
// out of the other. What is too much is taken out of its middle.
//
// The voice itself goes on at once. Only what comes after the first quarter of a second of a silence waits until the
// next word, or until the end.
type shorter struct {
	piece  int     // the samples in 10 ms
	n      int     // of them in the piece that is not full yet
	power  float64 // of these, summed up
	voice  float64 // the power of all pieces with a voice, summed up
	voiced float64 // the number of these pieces
	silent int     // the number of pieces since then
	waits  []byte  // the silence after its first quarter of a second
	half   []byte  // the first byte of a sample
}

func newShorter(rate int) *shorter { return &shorter{piece: max(1, rate/100)} }

// hear takes a piece of the sound and gives what can go on.
func (s *shorter) hear(sound []byte) []byte {
	// A piece may end in the middle of a sample.
	sound = append(s.half, sound...)
	whole := len(sound) &^ 1
	s.half = slices.Clone(sound[whole:])
	out := make([]byte, 0, whole)
	for i := 0; i < whole; i += 2 {
		if s.silent < shortPause/2 {
			out = append(out, sound[i:i+2]...)
		} else {
			s.waits = append(s.waits, sound[i:i+2]...)
		}
		v := float64(int16(binary.LittleEndian.Uint16(sound[i:])))
		s.power += v * v
		if s.n++; s.n == s.piece {
			out = append(out, s.judge()...)
		}
	}
	return out
}

// rest gives what still waits, once the voice is over.
func (s *shorter) rest() []byte {
	var out []byte
	if s.n > 0 {
		out = s.judge()
	}
	return append(out, s.release(lastPause, lastPause)...)
}

// judge says whether there is a voice in the last piece. If so, all that waits can go on. What comes before the first
// voice is never a silence, so it goes on too.
func (s *shorter) judge() []byte {
	power := s.power / float64(s.n)
	s.power, s.n = 0, 0
	if power*s.voiced < quiet*s.voice {
		s.silent++
		return nil
	}
	s.voice, s.voiced = s.voice+power, s.voiced+1
	return s.release(longPause, shortPause)
}

// release ends a silence and gives what has waited. One that is longer than long becomes short.
func (s *shorter) release(long, short int) []byte {
	sound, over := s.waits, 2*s.piece*(s.silent-short)
	if s.silent > long {
		// The sound before the cut goes down in 10 ms while the one after it comes up, so that nobody hears a click.
		before := sound
		sound = sound[over:]
		for i := range s.piece {
			at := func(b []byte) float64 { return float64(int16(binary.LittleEndian.Uint16(b[2*i:]))) }
			part := (float64(i) + 0.5) / float64(s.piece)
			binary.LittleEndian.PutUint16(sound[2*i:], uint16(int16(math.Round(at(before)*(1-part)+at(sound)*part))))
		}
	}
	s.silent, s.waits = 0, nil
	return sound
}
