package direct

import "time"

// What a call for AI costs, in units: docs/contracts/programs-v1.md, section 7. The door, the computer and our server
// count with the same rules. What is begun counts in full, and a call is at least 1.

// ChatUnits is what an answer costs, by its tokens.
func ChatUnits(in, out int) int { return max(begun(in, 1000)+2*begun(out, 1000), 1) }

// TranscriptUnits is what a transcript costs, by the length of its sound in whole milliseconds.
func TranscriptUnits(sound time.Duration) int {
	return max(5*begun(int(sound/time.Millisecond), 60_000), 1)
}

// SpeechUnits is what speech costs, by the characters of its text.
func SpeechUnits(characters int) int { return max(10*begun(characters, 1000), 1) }

func begun(n, of int) int { return (max(n, 0) + of - 1) / of }
