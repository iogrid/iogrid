package wire

import (
	"cmp"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

var (
	deviceEnd = End{Ufrag: "dEv1", Pwd: "deviceDeviceDevice1234", Fingerprint: strings.TrimSuffix(strings.Repeat("0A:", 32), ":")}
	direct    = map[string]bool{"touch": true, "text": true, "key": true, "button": true, "rotate": true, "restart": true, "link": true}
)

// What comes over the direct way is understood exactly as if the relay had read it.
func TestReadDirect_AsTheRelay(t *testing.T) {
	seen := 0
	for _, v := range readContract(t).Vectors {
		if v.From != "visitor" || v.Text == "" {
			continue
		}
		var kind struct {
			T string
			N any
		}
		_ = json.Unmarshal([]byte(v.Text), &kind)
		if kind.T != "" && !direct[kind.T] {
			if _, ok, err := ReadDirect([]byte(v.Text)); kind.T != "alive" && (ok || err != nil) {
				t.Errorf("%s: this one goes through the relay only: %t, %v", v.Name, ok, err)
			}
			continue
		}
		in, want := v.Text, cmp.Or(v.Out, v.Text)
		if v.Does != "close" && kind.N == nil { // over the direct way each has its number
			if _, _, err := ReadDirect([]byte(in)); err == nil {
				t.Errorf("%s: taken without a number", v.Name)
			}
			number := func(s string) string {
				s = strings.TrimSpace(s)
				return strings.TrimSuffix(s, "}") + `,"n":7}`
			}
			in, want = number(in), number(want)
		}
		m, ok, err := ReadDirect([]byte(in))
		got := "pass"
		if err != nil {
			got = "close"
		} else if !ok {
			got = "drop"
		}
		if got != v.Does {
			t.Errorf("%s: %s, want %s", v.Name, got, v.Does)
			continue
		}
		if got == "pass" {
			if relay, err := Read([]byte(want)); err != nil || !reflect.DeepEqual(m, relay) {
				t.Errorf("%s:\ndirectly          %+v\nthrough the relay %+v %v", v.Name, m, relay, err)
			}
		}
		seen++
	}
	if seen < 25 {
		t.Errorf("only %d examples", seen)
	}
}

func TestReadDirect_Alive(t *testing.T) {
	if m, ok, err := ReadDirect(Alive(12)); !ok || err != nil || m.T != "alive" || m.N != 12 {
		t.Errorf("%+v %t %v", m, ok, err)
	}
	for _, raw := range []string{"", "{", "[]", `{"t":"alive"}`, `{"t":"alive","n":0}`, `{"t":"alive","n":1,"n":2}`, `{"t":"key","key":"enter","n":-1}`,
		`{"t":"key","key":"enter","n":1.5}`, `{"t":"text","n":1,"text":"` + strings.Repeat("x", MaxMessage) + `"}`} {
		if _, ok, err := ReadDirect([]byte(raw)); ok || err == nil {
			t.Errorf("%.40q was taken", raw)
		}
	}
}

func TestDescriptions(t *testing.T) {
	c := readContract(t)
	text := map[string]string{}
	for _, v := range c.Vectors {
		text[v.Name] = cmp.Or(v.Out, v.Text)
	}
	lines := func(all []string) string { return strings.Join(all, "\r\n") + "\r\n" }

	answer, err := Read([]byte(text[c.SDP.Answer.From]))
	if err != nil {
		t.Fatal(err)
	}
	if got := AnswerSDP(End{answer.Ufrag, answer.Pwd, answer.Fingerprint}); got != lines(c.SDP.Answer.SDP) {
		t.Errorf("the answer:\n%s", got)
	}
	if got := OfferSDP(deviceEnd); got != lines(c.SDP.Offer.SDP) {
		t.Errorf("the offer:\n%s", got)
	}
	candidate, err := Read([]byte(text[c.SDP.Candidate.From]))
	if err != nil || CandidateLine(candidate) != c.SDP.Candidate.Line {
		t.Errorf("the candidate: %q %v", CandidateLine(candidate), err)
	}
}

// The relay and this side drop the same candidates.
func TestReachable(t *testing.T) {
	seen := map[string]int{}
	for _, v := range readContract(t).Vectors {
		m, err := Read([]byte(v.Text))
		if err != nil || m.T != "candidate" || v.Does == "close" {
			continue
		}
		seen[v.Does]++
		if got := map[bool]string{true: "pass", false: "drop"}[Reachable(m)]; got != v.Does {
			t.Errorf("%s: %s, want %s", v.Name, got, v.Does)
		}
	}
	if seen["pass"] < 3 || seen["drop"] < 8 {
		t.Errorf("too few examples: %v", seen)
	}
}

func TestOrder(t *testing.T) {
	for _, o := range readContract(t).Order {
		var row Order
		var got []int
		for _, a := range o.Arrives {
			way, number, _ := strings.Cut(a, " ")
			n, err := strconv.ParseUint(number, 10, 32)
			if err != nil {
				t.Fatal(o.Name, err)
			}
			take := map[string]func(Message) []Message{"relay": row.Relay, "direct": row.Direct}[way]
			for _, m := range take(Message{T: "key", Key: "enter", N: uint32(n)}) {
				got = append(got, int(m.N))
			}
		}
		if !slices.Equal(got, o.Does) {
			t.Errorf("%s: %v, want %v", o.Name, got, o.Does)
		}
	}
}

func TestOrder_Fingers(t *testing.T) {
	touch := func(phase string, id int, n uint32) Message {
		return Message{T: "touch", Phase: phase, ID: id, N: n, X: float64(n) / 100}
	}
	var o Order
	o.Begin()
	if got := o.Direct(touch("down", 0, 1)); len(got) != 1 {
		t.Fatal(got)
	}
	o.Direct(touch("move", 0, 2))
	o.Direct(touch("down", 1, 3))
	o.Direct(touch("up", 1, 4))
	// The relay has heard only of the first finger that went down, and of the second one going down.
	o.Relay(touch("down", 0, 1))
	if got := o.Relay(touch("up", 1, 0)); got != nil {
		t.Errorf("a finger that is up goes up again: %+v", got)
	}
	want := []Message{{T: "touch", Phase: "up", X: 0.02}}
	if got := o.Gone(); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, want %+v", got, want)
	}
	if got := o.Gone(); got != nil {
		t.Errorf("twice: %+v", got)
	}
	// A copy that was on its way for long does not put the finger down again.
	for _, late := range []Message{touch("down", 0, 1), touch("down", 1, 3)} {
		if got := append(o.Direct(late), o.Relay(late)...); len(got) != 0 {
			t.Errorf("a late copy: %+v", got)
		}
	}
	// The next visitor's page numbers nothing, or begins anew.
	if got := o.Relay(touch("down", 0, 0)); len(got) != 1 {
		t.Error("a touch without a number is lost")
	}
	o.Begin()
	if got := o.Relay(touch("up", 0, 1)); len(got) != 1 {
		t.Error("the first number of a new try is lost")
	}
}

// What had to wait for one before it is not done when that took too long, and neither is that one. Its number counts all the same.
func TestOrder_TooLate(t *testing.T) {
	long, soon := time.Now().Add(-time.Millisecond), time.Now().Add(time.Hour)
	key := func(n uint32, till time.Time) Message { return Message{T: "key", Key: "tab", N: n, Till: till} }
	var o Order
	o.Begin()
	o.Direct(key(2, long))
	o.Direct(key(3, soon))
	if got := o.Relay(key(1, long)); len(got) != 1 || got[0].N != 3 {
		t.Errorf("%+v", got)
	}
	for n := range uint32(3) {
		if got := o.Relay(key(n+1, soon)); got != nil {
			t.Errorf("a copy: %+v", got)
		}
	}
	o.Relay(Message{T: "touch", Phase: "down", N: 4})
	if got := o.Relay(Message{T: "touch", Phase: "move", N: 5, Till: long}); got != nil {
		t.Errorf("%+v", got)
	}
	if got := o.Relay(Message{T: "touch", Phase: "up", N: 6, Till: long}); len(got) != 1 {
		t.Error("his finger stays down")
	}
}

// Whatever is lost or late on the direct way: all is done once, in its order.
func TestOrder_AnyLoss(t *testing.T) {
	const all = 40
	for seed := range uint64(500) {
		x := seed*0x9E3779B97F4A7C15 + 1
		next := func(n uint64) uint64 { x ^= x << 13; x ^= x >> 7; x ^= x << 17; return x % n }
		var o Order
		var got []uint32
		take := func(ms []Message) {
			for _, m := range ms {
				got = append(got, m.N)
			}
		}
		relay, ahead := uint32(1), uint32(1)
		for relay <= all {
			if ahead <= all && next(3) > 0 {
				if next(4) > 0 { // else it is lost
					take(o.Direct(Message{T: "restart", N: ahead}))
				}
				if back := uint32(next(6)); back > 0 && ahead > back { // an old one comes late
					take(o.Direct(Message{T: "restart", N: ahead - back}))
				}
				ahead++
			} else if relay < ahead || next(2) == 0 {
				take(o.Relay(Message{T: "restart", N: relay}))
				relay++
			}
		}
		for i, n := range got {
			if n != uint32(i)+1 {
				t.Fatalf("seed %d: %v", seed, got)
			}
		}
		if len(got) != all || len(o.early) != 0 {
			t.Fatalf("seed %d: %d of %d, %d wait", seed, len(got), all, len(o.early))
		}
	}
}

// A visitor who sends anything at all costs a few hundred messages of memory at most.
func TestOrder_IsBounded(t *testing.T) {
	var o Order
	for n := uint32(2); n < 100_000; n++ {
		o.Direct(Message{T: "restart", N: n})
	}
	o.Direct(Message{T: "restart", N: 1<<32 - 1})
	if len(o.early) > most {
		t.Errorf("%d wait", len(o.early))
	}
	if got := o.Relay(Message{T: "restart", N: 1<<32 - 1}); len(got) != most {
		t.Errorf("%d done", len(got))
	}
}

func FuzzReadDirect(f *testing.F) {
	f.Add([]byte(`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0,"n":1}`))
	f.Add([]byte(`{"t":"text","text":"a\u2028","n":1}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		if m, ok, err := ReadDirect(raw); ok && (err != nil || m.N == 0 || m.X < 0 || m.X > 1 || m.Y < 0 || m.Y > 1 || m.ID < 0 || m.ID > 1) {
			t.Errorf("%q: %+v %v", raw, m, err)
		}
	})
}
