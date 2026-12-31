package signinhelp

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

func (l *list) Sit(_ context.Context, phone, seat Hash, newInADay int) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sat++
	if l.seats == nil {
		l.seats = map[Hash][]time.Time{}
	}
	its := l.seats[seat]
	switch _, known := l.came[phone]; {
	case known:
		return good, l.err
	case l.locked[seat]:
		return seatLocked, l.err
	case len(its) >= phonesOfASeat || len(its) > 0 && time.Since(its[len(its)-1]) < 24*time.Hour:
		return seatFull, l.err
	case len(its) == 0 && len(l.seats) >= newInADay:
		return dayFull, l.err
	}
	l.seats[seat] = append(its, time.Now())
	l.came[phone] = Hash{}
	return good, l.err
}

// signer stands for the server of the app.
type signer struct{ ed25519.PrivateKey }

func newSigner() signer {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	return signer{key}
}

func (s signer) key() ed25519.PublicKey { return s.Public().(ed25519.PublicKey) }

func (s signer) pass(seat []byte, until time.Time) string {
	b := binary.BigEndian.AppendUint64([]byte{1}, uint64(until.Unix())) //nolint:gosec // it is not negative
	b = append(b, seat...)
	return b64(append(b, ed25519.Sign(s.PrivateKey, append([]byte("door pass 1"), b...))...))
}

// brings is the question of an iPhone with this text as its ticket.
func (p iPhone) brings(text string) string {
	question := p.looks([]byte{})
	return strings.Replace(question, `"ticket":""`, `"ticket":"`+text+`"`, 1)
}

func aSeat() []byte {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return b
}

// counted is what our own numbers say: "pass time" and how often.
func counted(t *testing.T) map[string]int {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]int{}
	for _, family := range families {
		if family.GetName() != "iogrid_help_find_brought_total" {
			continue
		}
		for _, m := range family.GetMetric() {
			label := map[string]string{}
			for _, l := range m.GetLabel() {
				label[l.GetName()] = l.GetValue()
			}
			all[label["what"]+" "+label["step"]] = int(m.GetCounter().GetValue())
		}
	}
	return all
}

// counts says what one call of do adds to our numbers.
func counts(t *testing.T, do func()) (more []string) {
	t.Helper()
	before := counted(t)
	do()
	for what, n := range counted(t) {
		for range n - before[what] {
			more = append(more, what)
		}
	}
	slices.Sort(more)
	return more
}

func TestThePassesOfTheOtherEnd(t *testing.T) {
	file, err := os.ReadFile("testdata/passes.json")
	if err != nil {
		t.Fatal(err)
	}
	var all struct {
		Now    int64
		Public []string
		Passes []struct {
			What, Pass string
			Seat       *string
		}
	}
	if err := json.Unmarshal(file, &all); err != nil {
		t.Fatal(err)
	}
	// What our numbers say of the bad ones.
	steps := map[string]string{
		"over since this second":                  "pass time",
		"over for an hour":                        "pass time",
		"signed with a key that nobody has named": "pass signature",
		"good for more than two hours":            "pass time",
		"good for ever":                           "pass time",
		"made longer by somebody else":            "pass signature",
		"for another seat":                        "pass signature",
		"with another signature":                  "pass signature",
		"of another form, and signed":             "pass form",
		"with the signature of a stamp":           "pass signature",
		"signed without the words in front":       "pass signature",
		"a stamp, which only the app and we know": "pass length",
		"one letter too few":                      "pass length",
		"one letter too many":                     "pass length",
		"four letters too many":                   "pass length",
		"with padding":                            "pass length",
		"with the end of a line":                  "pass length",
		"in the other alphabet of base64":         "pass length",
		"a ticket of the old kind":                "ticket refused",
		"nothing":                                 "",
	}
	if len(all.Passes) != len(steps)+3 {
		t.Fatalf("there are %d passes, and %d bad ones here", len(all.Passes), len(steps))
	}
	if !slices.Equal(all.Public, testKeys) {
		t.Fatalf("the file has the keys %q, and the setting refuses %q", all.Public, testKeys)
	}
	var keys []ed25519.PublicKey
	for _, text := range all.Public {
		keys = append(keys, raw(text, ed25519.PublicKeySize))
	}
	for _, p := range all.Passes {
		t.Run(p.What, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				time.Sleep(time.Until(time.Unix(all.Now, 0)))
				w := newSeeker(1)
				w.door.finder.passes = Passes{Keys: keys, NewSeats: 9}
				text, _ := json.Marshal(p.Pass)
				question := newIPhone().brings(string(text[1 : len(text)-1]))
				if p.Seat != nil {
					if got := counts(t, func() { w.wants(t, p.What, question, at(1)) }); !slices.Equal(got, []string{"pass good"}) {
						t.Errorf("counted: %q", got)
					}
					seat, err := base64.RawURLEncoding.DecodeString(*p.Seat)
					if err != nil || len(w.seats) != 1 || len(w.seats[sha256.Sum256(seat)]) != 1 {
						t.Errorf("it counts by %x, %v", w.seats, err)
					}
					return
				}
				got := counts(t, func() {
					// The same in every byte as after a wrong ticket.
					a, b := w.answer(question), w.answer(newIPhone().looks(bytes.Repeat([]byte{1}, 32)))
					if a.Code != 503 || a.Body.String() != string(noneFree.body) || a.Code != b.Code || a.Body.String() != b.Body.String() || !reflect.DeepEqual(a.Header(), b.Header()) {
						t.Errorf("%d %s %v, and a wrong ticket: %d %s %v", a.Code, a.Body, a.Header(), b.Code, b.Body, b.Header())
					}
				})
				want := []string{"ticket refused"}
				if step := steps[p.What]; step != "" {
					want = append(want, step)
				}
				slices.Sort(want)
				if !slices.Equal(got, want) {
					t.Errorf("counted: %q, want %q", got, want)
				}
				if len(w.came) != 0 || len(w.seats) != 0 || w.asked(at(1))[0] != 0 {
					t.Error("somebody is on the list, or a Mac was asked")
				}
			})
		})
	}
}

// Its last second, and not one more, however the clock stands within it. And two hours, and not one second more.
func TestWhenAPassIsGood(t *testing.T) {
	s := newSigner()
	passes := Passes{Keys: []ed25519.PublicKey{s.key()}}
	until := time.Unix(1_800_000_000, 0)
	for _, c := range []struct {
		now  time.Duration // before until
		step string
	}{
		{0, badTime}, {-time.Nanosecond, badTime}, {time.Nanosecond, good}, {time.Second, good}, {time.Hour, good},
		{2 * time.Hour, good}, {2*time.Hour + time.Nanosecond, badTime}, {2*time.Hour + time.Second, badTime},
	} {
		if seat, step := passes.seat(s.pass(aSeat(), until), until.Add(-c.now)); step != c.step || (seat != nil) != (step == good) {
			t.Errorf("%v before its end: %s, want %s", c.now, step, c.step)
		}
	}
}

// The day on which the passes begin, and the day on which the old ticket goes.
func TestBothKinds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(1)
		s := newSigner()
		pass := func() string { return s.pass(aSeat(), time.Now().Add(time.Hour)) }
		early, old, young := newIPhone(), newIPhone(), newIPhone()
		w.wants(t, "a good pass before there is a key", early.brings(pass()), "none_free")
		w.door.finder.passes = Passes{Keys: []ed25519.PublicKey{s.key()}, NewSeats: 9}
		w.wants(t, "with the old ticket", old.looks(ticket), at(1))
		w.wants(t, "with a pass", early.brings(pass()), at(1))
		if got := counts(t, func() { w.wants(t, "of the list, with a bad pass", old.brings("x"), at(1)) }); !slices.Equal(got, []string{"pass length"}) {
			t.Errorf("counted: %q", got)
		}

		w.door.finder.tickets = Tickets{}
		w.wants(t, "with the old ticket, which has gone", young.looks(ticket), "none_free")
		w.wants(t, "with a pass, without the ticket", young.brings(pass()), at(1))
		w.wants(t, "who came with the old ticket", old.looks(ticket), at(1))
		w.door.finder.passes.Keys = nil
		w.wants(t, "without any ticket and key", young.brings(pass()), "none_free")

		// While the key changes both count, and then the new one alone.
		next := newSigner()
		its := func(s signer) string { return newIPhone().brings(s.pass(aSeat(), time.Now().Add(time.Hour))) }
		w.door.finder.passes.Keys = []ed25519.PublicKey{next.key(), s.key()}
		w.wants(t, "of the key before", its(s), at(1))
		w.wants(t, "of the new key", its(next), at(1))
		w.door.finder.passes.Keys = []ed25519.PublicKey{next.key()}
		w.wants(t, "of the key that has gone", its(s), "none_free")

		for _, q := range w.there[at(1)].asked {
			if strings.Contains(q, "ticket") {
				t.Errorf("the Mac got a pass: %s", q)
			}
		}
	})
}

func TestWhatASeatTakes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(1)
		s := newSigner()
		w.door.finder.passes = Passes{Keys: []ed25519.PublicKey{s.key()}, NewSeats: 2}
		one, two, three := aSeat(), aSeat(), aSeat()
		// Each pass has another end, and the same seat.
		its := func(seat []byte) string { return s.pass(seat, time.Now().Add(time.Hour)) }
		first, second := newIPhone(), newIPhone()
		w.wants(t, "the first", first.brings(its(one)), at(1))
		time.Sleep(23 * time.Hour)
		w.wants(t, "the second on the same day", second.brings(its(one)), "none_free")
		time.Sleep(time.Hour)
		w.wants(t, "the second a day later", second.brings(its(one)), at(1))
		time.Sleep(24 * time.Hour)
		pass := its(one)
		got := counts(t, func() {
			w.wants(t, "the third", newIPhone().brings(pass), "none_free")
			w.wants(t, "of the list, while its seat is refused", first.brings(pass), at(1))
			w.wants(t, "the second seat", newIPhone().brings(its(two)), at(1))
			w.wants(t, "the third seat", newIPhone().brings(its(three)), "none_free")
			time.Sleep(time.Minute + time.Second)
			w.wants(t, "of the list, a minute later", first.brings(pass), at(1))
		})
		if want := []string{"pass day", "pass good", "pass good", "pass seat", "pass seat"}; !slices.Equal(got, want) {
			t.Errorf("counted: %q", got)
		}
		w.err = errors.New("no database")
		if got := counts(t, func() { w.wants(t, "without a database", newIPhone().brings(pass), "mac_failed") }); !slices.Equal(got, []string{"pass failed"}) {
			t.Errorf("counted: %q", got)
		}
		w.err = nil

		log := w.log.String()
		if !strings.Contains(log, `"ended":"answered"}`) {
			t.Errorf("the log: %s", log)
		}
		sum := sha256.Sum256(one)
		for _, not := range []string{pass, b64(one), string(one), b64(sum[:]), fmt.Sprintf("%x", sum), fmt.Sprintf("%x", one), at(1)} {
			if strings.Contains(log, not) {
				t.Errorf("%q is in the log", not)
			}
		}
	})
}

// The shared entrance may give every caller the same address.
func TestAFloodOfBadPassesShutsNoGoodOneOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(1)
		s, stranger := newSigner(), newSigner()
		w.door.finder.passes = Passes{Keys: []ed25519.PublicKey{s.key()}, NewSeats: 9}
		for range mostOfOne {
			w.wants(t, "a bad one", newIPhone().brings(stranger.pass(aSeat(), time.Now().Add(time.Hour))), "none_free")
		}
		w.wants(t, "one more", newIPhone().brings(stranger.pass(aSeat(), time.Now().Add(time.Hour))), "enough")
		w.wants(t, "a good one", newIPhone().brings(s.pass(aSeat(), time.Now().Add(time.Hour))), at(1))
	})
}

// from asks from this address.
func (w *seeker) from(address, question string) string {
	r := httptest.NewRequest(http.MethodPost, "/v1/sign-in-help/find", strings.NewReader(question))
	r.Header.Set("X-Forwarded-For", address)
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, r)
	return rec.Body.String()
}

// Whoever has one pass sends it from several addresses as often as he can. One of them is that of many others, as in the
// net of a carrier.
func TestOneSeatShutsNobodyOut(t *testing.T) {
	for _, c := range []struct {
		when string
		// flood is the question that he sends, after what has to be there before.
		flood func(w *seeker, seat Hash, brings func(iPhone) string) string
		step  string
		sat   int // so often the database is asked for a seat
	}{
		{"not signed", func(_ *seeker, _ Hash, brings func(iPhone) string) string {
			return strings.Replace(brings(newIPhone()), `"time":`, `"time":1`, 1)
		}, "", 0},
		{"of a locked seat", func(w *seeker, seat Hash, brings func(iPhone) string) string {
			w.locked = map[Hash]bool{seat: true}
			return brings(newIPhone())
		}, "pass locked", 1},
		{"of a seat that is full", func(w *seeker, _ Hash, brings func(iPhone) string) string {
			w.find(brings(newIPhone()))
			time.Sleep(time.Minute + time.Second)
			return brings(newIPhone())
		}, "pass seat", 1},
		{"of an iPhone with a Mac", func(w *seeker, _ Hash, brings func(iPhone) string) string {
			his := newIPhone()
			w.find(brings(his))
			time.Sleep(time.Minute + time.Second)
			return brings(his)
		}, "pass often", 0},
	} {
		t.Run(c.when, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newSeeker(1)
				s := newSigner()
				w.door.finder.passes = Passes{Keys: []ed25519.PublicKey{s.key()}, NewSeats: 9}
				seat := aSeat()
				pass := s.pass(seat, time.Now().Add(time.Hour))
				question := c.flood(w, sha256.Sum256(seat), func(p iPhone) string { return p.brings(pass) })
				before := w.sat
				got := counts(t, func() {
					for home := range 3 {
						for range mostOfOne {
							w.from(fmt.Sprintf("198.51.100.%d", home), question)
						}
					}
				})
				steps := slices.Compact(slices.Clone(got))
				if c.step == "" && len(got) != 0 || c.step != "" && !slices.Contains(steps, c.step) {
					t.Errorf("counted: %q", steps)
				}
				if n := w.sat - before; n != c.sat {
					t.Errorf("the database was asked for his seat %d times, want %d", n, c.sat)
				}
				if n := w.door.finder.limit.all; n > mostOfASeat {
					t.Errorf("he has used %d of the %d questions for all with a good pass", n, mostInAll)
				}
				for when, q := range map[string]string{
					"another one with a good pass": newIPhone().brings(s.pass(aSeat(), time.Now().Add(time.Hour))), "one with the old ticket": newIPhone().looks(ticket),
				} {
					if said := w.from("198.51.100.0", q); !strings.Contains(said, at(1)) {
						t.Errorf("%s hears %s", when, said)
					}
				}
			})
		})
	}
}

// One iPhone alone, and two of one seat, never come near the limit of a seat.
func TestASeatHasEnoughForItsIPhones(t *testing.T) {
	if honest := phonesOfASeat * mostInARow * int(time.Minute/pause); honest*2 > mostOfASeat {
		t.Errorf("%d questions a minute, and a seat has %d", honest, mostOfASeat)
	}
}

// The numbers of the program on the Mac, as they stand there.
func TestASeatLeavesRoomAtAMac(t *testing.T) {
	file, err := os.ReadFile("../../../../../daemon/crates/sign-in-help/src/help.rs")
	if err != nil {
		t.Fatal(err)
	}
	of := func(name string) (n int) {
		t.Helper()
		found := regexp.MustCompile(`const ` + name + `: \w+ = (\d+);`).FindSubmatch(file)
		if found == nil {
			t.Fatalf("%s is not there any more", name)
		}
		n, _ = strconv.Atoi(string(found[1]))
		return n
	}
	if places := of("MOST_PHONES"); 2*phonesOfASeat >= places {
		t.Errorf("one seat takes %d of the %d places of a Mac", phonesOfASeat, places)
	}
	if aDay := of("NEW_A_DAY"); aDay < 2 {
		t.Errorf("one seat takes the only new place of a day: a Mac takes %d", aDay)
	}
}

// forged is a pass that nobody has signed, for a public key of small order.
func forged(key ed25519.PublicKey, until time.Time) string {
	point := func(first, middle, last byte) []byte {
		b := bytes.Repeat([]byte{middle}, 32)
		b[0], b[31] = first, last
		return b
	}
	for range 10_000 {
		b := binary.BigEndian.AppendUint64([]byte{1}, uint64(until.Unix())) //nolint:gosec // it is not negative
		b = append(b, aSeat()...)
		for _, r := range [][]byte{point(1, 0, 0), point(0xec, 0xff, 0x7f), point(0, 0, 0), point(0, 0, 0x80)} {
			sig := append(r, make([]byte, 32)...)
			if ed25519.Verify(key, append([]byte("door pass 1"), b...), sig) {
				return b64(append(b, sig...))
			}
		}
	}
	return ""
}

func TestKeysWithWhichAnybodyCanSign(t *testing.T) {
	refuses := func(setting string) {
		t.Helper()
		if keys, err := ReadPassKeys(setting); err == nil || keys != nil {
			t.Errorf("%q is taken", setting)
		} else if text := strings.Fields(setting)[0]; strings.Contains(err.Error(), text) {
			t.Errorf("it says what stands there: %v", err)
		}
	}
	refuses(strings.Repeat("A", 43))
	for _, text := range testKeys {
		refuses(text)
		refuses(text + " " + b64(newSigner().key()))
	}
	// The eight points have five different y, and those of two of them, 0 and 1, also fit in as y + p.
	if len(slices.Compact(slices.Clone(smallOrder))) != 5+2 {
		t.Errorf("%d texts", len(smallOrder))
	}
	now := time.Now()
	for _, point := range smallOrder {
		for _, bit := range []byte{0, 0x80} {
			key, err := hex.DecodeString(point)
			if err != nil || len(key) != 32 {
				t.Fatal(point, err)
			}
			key[31] |= bit
			refuses(b64(key))
			// It is one of them: this pass is good, and nobody has signed it.
			passes := Passes{Keys: []ed25519.PublicKey{key}}
			if _, step := passes.seat(forged(key, now.Add(time.Hour)), now); step != good {
				t.Errorf("%x is no key with which anybody can sign", key)
			}
		}
	}
}

func TestReadPassKeys(t *testing.T) {
	one, two, three := b64(newSigner().key()), b64(newSigner().key()), b64(newSigner().key())
	for setting, want := range map[string]int{"": 0, " \n": 0, one: 1, " " + one + "\n" + two + " ": 2} {
		if got, err := ReadPassKeys(setting); err != nil || len(got) != want {
			t.Errorf("%q: %d keys, %v", setting, len(got), err)
		}
	}
	for _, wrong := range []string{
		one + " " + one, one + " " + two + " " + three, one[1:], one + "A", one + "=", one + "," + two, strings.Repeat("+", 43),
		// 43 letters have two bits more than a key, and the F sets one of them.
		strings.Repeat("AQEB", 10) + "AQF",
		// Its private half is longer.
		b64(newSigner().PrivateKey), one + " a-word-of-its-owner",
	} {
		got, err := ReadPassKeys(wrong)
		if err == nil || got != nil {
			t.Errorf("%q: %d keys", wrong, len(got))
			continue
		}
		for _, text := range strings.Fields(wrong) {
			if strings.Contains(err.Error(), text) {
				t.Errorf("it says what stands there: %v", err)
			}
		}
	}
}

func TestReadNewSeats(t *testing.T) {
	for setting, want := range map[string]int{"": 100, "1": 1, "250": 250} {
		if got, err := ReadNewSeats(setting); err != nil || got != want {
			t.Errorf("%q: %d, %v", setting, got, err)
		}
	}
	for _, wrong := range []string{"0", "-1", "1O0", "100 ", "1.5", "99999999999999999999"} {
		if got, err := ReadNewSeats(wrong); err == nil || got != 0 || strings.Contains(err.Error(), wrong) {
			t.Errorf("%q: %d, %v", wrong, got, err)
		}
	}
}
