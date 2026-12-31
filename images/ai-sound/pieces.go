package main

import (
	"encoding/binary"
	"path/filepath"
	"slices"
	"time"
	"unicode"
	"unicode/utf8"
)

// The model behind transcribe-server hears 35 seconds at once. Its library cuts what is longer by itself, and always as
// late as it can: what is left over may be half a second in which nobody speaks, and there the model writes down a word
// that nobody has said. So the cuts are made here, and the library never gets a sound that it has to cut.
const (
	perStep = perSec / 100 // the loudness is taken for each hundredth of a second
	search  = 10 * perSec  // so much of a sound is looked through for the place of a cut
	// silent is the largest number in a sound in which nobody speaks. Noise is louder, and it is for the model to say
	// whether there is a voice in it: a word too many is better than one that is lost.
	silent = 8
)

// hearsAtOnce is the longest sound that the program behind takes as one; 0 is any. Whisper hears 30 seconds, and writes
// "Thank you." into a silence behind them. Only with --vad does it get nothing but the parts in which somebody speaks.
func hearsAtOnce(engine []string) time.Duration {
	switch name := filepath.Base(engine[0]); {
	case name == "transcribe-server":
		return 35 * time.Second
	case name == "whisper-server" && !slices.Contains(engine, "--vad"):
		return 30 * time.Second
	}
	return 0
}

// pieces cuts a sound so that no piece is longer than longest, each time in the clearest pause of ten seconds. The last
// two are about equally long, so none has less than twelve seconds, or ten where 30 are the longest.
func pieces(pcm []byte, longest int) [][]byte {
	var all [][]byte
	for len(pcm) > longest {
		end := min(longest, (len(pcm)/2+search/2)/perStep*perStep)
		at := end - search + pause(pcm[end-search:end])
		all, pcm = append(all, pcm[:at]), pcm[at:]
	}
	return append(all, pcm)
}

// pause is the quietest tenth of a second in the quietest half second: between two sentences rather than in a word, where
// a letter like t is silent too, but not for so long.
func pause(pcm []byte) int {
	power := make([]int64, len(pcm)/perStep)
	for i := range power {
		for j := i * perStep; j < (i+1)*perStep; j += 2 {
			v := int64(int16(binary.LittleEndian.Uint16(pcm[j:])))
			power[i] += v * v
		}
	}
	half := quietest(power, 50)
	return (half + quietest(power[half:half+50], 10) + 5) * perStep
}

// quietest is where the quietest stretch of this many steps begins. Of several it is the one next to the middle: where
// there is no sound at all, the cut stays away from the end of the last word.
func quietest(power []int64, steps int) int {
	last := len(power) - steps
	best, least := 0, int64(-1)
	for at := range last + 1 {
		var sum int64
		for _, p := range power[at : at+steps] {
			sum += p
		}
		if least < 0 || sum < least || sum == least && max(2*at-last, last-2*at) < max(2*best-last, last-2*best) {
			best, least = at, sum
		}
	}
	return best
}

// nobody says that there is nothing in a sound.
func nobody(pcm []byte) bool {
	for i := 0; i+1 < len(pcm); i += 2 {
		if v := int16(binary.LittleEndian.Uint16(pcm[i:])); v > silent || v < -silent {
			return false
		}
	}
	return true
}

// add puts what was said in the next piece behind what was said before it. from is when it began, in seconds.
func (a *answer) add(b *answer, from float64) {
	if a.Language == "" {
		a.Language = b.Language
	}
	first, _ := utf8.DecodeRuneInString(b.Text)
	if a.Text != "" && b.Text != "" && !unicode.In(first, unicode.Han, unicode.Hiragana, unicode.Katakana) {
		a.Text += " "
	}
	a.Text += b.Text
	for _, w := range b.Words {
		a.Words = append(a.Words, word{w.Word, w.Start + from, w.End + from})
	}
	for _, s := range b.Segments {
		s.ID, s.Start, s.End = len(a.Segments), s.Start+from, s.End+from
		a.Segments = append(a.Segments, s)
	}
}
