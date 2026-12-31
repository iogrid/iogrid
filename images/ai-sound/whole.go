package main

import (
	"context"
	"encoding/binary"
	"errors"
	"log"
	"strings"
	"time"
	"unicode"
)

// A voice ends where its model says so. ZONOS3 says it by chance too: at the end of a sentence with others behind it, or
// in the middle of one, and the engine calls both a good end. So a text goes to it sentence by sentence, and how long
// each one took is compared with how long this voice usually needs for as many letters. Of 1600 whole sentences (20
// different ones, two voices) 4 were below 0.75 of that. Those are said once more for nothing, and at most a pause is heard.
const (
	tooShort = 0.75
	differ   = 1.25 // two whole sounds of the same sentence differ by less than this
	attempts = 3
	ahead    = 2 * time.Second // so long the listener has something to hear, whatever happens to the sentence
	fastest  = 0.05            // seconds for a letter: nobody speaks faster, so a first sentence that was cut off is noticed
)

// listener hears a text while it is made, so it is known how long he still has something to hear. As long as that is
// enough, a sentence waits for its end, and one that breaks off is said again before he hears any of it.
type listener struct {
	hear  func(rate int, sound []byte) error
	rate  int
	speed float64
	until time.Time // when he has heard all that he has got
}

func (l *listener) give(sound []byte) error {
	if len(sound) == 0 {
		return nil
	}
	if now := time.Now(); l.until.Before(now) {
		l.until = now
	}
	l.until = l.until.Add(time.Duration(float64(len(sound)/2) / float64(l.rate) / l.speed * float64(time.Second)))
	return l.hear(l.rate, sound)
}

// needs says how much of a sentence that may still break off he has to get now.
func (l *listener) needs() int {
	missing := ahead - max(0, time.Until(l.until))
	return 2 * max(0, int(missing.Seconds()*l.speed*float64(l.rate)))
}

func (s *spoken) say(ctx context.Context, voice, text string, speed float64, hear func(int, []byte) error) error {
	to := &listener{hear: hear, rate: s.rate, speed: speed}
	// A line of a text is not a sentence here: many texts have their lines cut at 80 letters.
	for _, one := range sentences(readable(strings.Join(strings.Fields(text), " "))) {
		if err := s.whole(ctx, voice, one, to); err != nil {
			return err
		}
	}
	return nil
}

// whole says a sentence to its end. When the listener has nothing left to hear, he gets what there is of it. If that
// turns out to be cut off, there is a short pause and the sentence begins again, as a person does it.
func (s *spoken) whole(ctx context.Context, voice, sentence string, to *listener) error {
	usual := s.pace[voice] * letters(sentence)
	seconds := func(sound []byte) float64 { return float64(len(sound)/2) / float64(s.rate) }
	var heard, shortest, longest float64 // seconds of the earlier ones: of the last that he heard some of, and of all
	for n := range attempts {
		var sound []byte
		given := 0
		err := s.once(ctx, voice, sentence, func(piece []byte) error {
			sound = append(sound, piece...)
			// Only when this one gets longer than the one he has heard, that one was cut off.
			if seconds(sound) <= differ*heard {
				return nil
			}
			next := sound[given:min(len(sound), given+to.needs())]
			given += len(next)
			return to.give(next)
		})
		if err != nil {
			return err
		}
		took, end := seconds(sound), tail(s.rate, int(int16(binary.LittleEndian.Uint16(sound[len(sound)-2:]))))
		// Two of the same length are whole, this text is short for its letters. Below half of the usual it takes three.
		again := alike(took, longest) && (took >= usual/2 || n == attempts-1 && alike(took, shortest))
		if took >= tooShort*usual || again {
			if s.pace[voice] == 0 {
				s.pace[voice] = max(fastest, took/letters(sentence))
			}
			if given == 0 && alike(took, heard) {
				return nil // he has heard all of it already
			}
			return to.give(append(sound[given:], end...))
		}
		// Nothing of what the customer wrote stands there, only how often it happens.
		log.Printf("%s: a sentence was over after %.1f s and usually takes %.1f s", voice, took, usual)
		if given > 0 {
			if err := to.give(append(sound[given:], end...)); err != nil {
				return err
			}
			heard = took
		}
		if n == 0 || took < shortest {
			shortest = took
		}
		longest = max(longest, took)
	}
	return errors.New("the voice stops again and again before the sentence is over")
}

func alike(a, b float64) bool { return a <= differ*b && b <= differ*a }

// letters is how much there is to say, counted in letters. A number is said in words: a digit is about four letters,
// and a zero is often silent.
func letters(text string) (n float64) {
	runes := []rune(text)
	for i, r := range runes {
		switch {
		case r == '0', unicode.IsLetter(r), unicode.IsSpace(r):
			n++
		case unicode.IsNumber(r):
			n += 4
		case strings.ContainsRune("$€£%", r): // dollars, percent
			n += 7
		case r == '.' && i > 0 && i < len(runes)-1 && unicode.IsNumber(runes[i-1]) && unicode.IsNumber(runes[i+1]): // point
			n += 6
		}
	}
	return max(1, n)
}
