package builds

import (
	"fmt"
	"math/rand/v2"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The same cases are in the program for the Mac (every_value_of_a_secret_is_replaced
// in daemon/crates/workload-ios/src/logs.rs): each side masks, so both have to find the
// same places.
func TestMasker_EveryValueOfASecretIsReplaced(t *testing.T) {
	m := newMasker(map[string]string{
		"A": "hunter22", "B": "hunter22-long", "C": " one line\n  second line\nab\n", "D": " spaces around ",
		"E": "abcdefgh", "F": "efghijkl", "G": "aaaa",
	})
	for text, want := range map[string]string{
		"a hunter22 b hunter22":     "a *** b ***",
		"x=hunter22-long":           "x=***",
		"got second line here":      "got *** here",
		"ab stays, it is too short": "ab stays, it is too short",
		"<spaces around>":           "<***>",
		"x abcdefghijkl y":          "x *** y",
		"aaaaaaa, aaa":              "***, aaa",
		"":                          "",
	} {
		if got := m.mask(text); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
	if got := newMasker(nil).mask("nothing to hide"); got != "nothing to hide" {
		t.Errorf("without secrets: %q", got)
	}
}

// What mask finds with its tables is what the simple way finds: every byte that belongs
// to a place of a secret is hidden, and no other.
func TestMasker_FindsWhatTheSimpleWayFinds(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	word := func(n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = "ab"[random.IntN(2)]
		}
		return string(b)
	}
	for range 20_000 {
		secrets := map[string]string{}
		for i := range 1 + random.IntN(4) {
			secrets[fmt.Sprint(i)] = word(4 + random.IntN(5))
		}
		text := word(random.IntN(40))
		hidden := make([]bool, len(text))
		for _, s := range secrets {
			for at := range text {
				if strings.HasPrefix(text[at:], s) {
					for i := range s {
						hidden[at+i] = true
					}
				}
			}
		}
		var want strings.Builder
		for i := range text {
			if !hidden[i] {
				want.WriteByte(text[i])
			} else if i == 0 || !hidden[i-1] {
				want.WriteString("***")
			}
		}
		if got := newMasker(secrets).mask(text); got != want.String() {
			t.Fatalf("%q without %v: %q, want %q", text, secrets, got, want.String())
		}
	}
}

// Every place of every secret used to be noted: this line took 7 GB.
func TestMasker_OverlappingSecretsTakeLittleMemory(t *testing.T) {
	secrets := map[string]string{}
	for n := range 702 {
		secrets[fmt.Sprint(n)] = " " + strings.Repeat("a", 4+n)
	}
	m := newMasker(secrets)
	line := strings.Repeat("a", 65_000)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	got := m.mask(line)
	took := time.Since(start)
	runtime.ReadMemStats(&after)
	if got != "***" {
		t.Fatalf("%.80q", got)
	}
	if used := after.TotalAlloc - before.TotalAlloc; used > 4<<20 || took > 20*time.Second {
		t.Fatalf("%d bytes and %s for one line", used, took)
	}
}
