package way

import (
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"
)

const ms = time.Millisecond

func at(s string) netip.AddrPort { return netip.MustParseAddrPort(s) }

// The home's end reads the same file: both make the same bytes and understand each other's.
func TestSealsAsTheContractSays(t *testing.T) {
	text, err := os.ReadFile("../../docs/contracts/vpn-way-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		HomePrivate   string `json:"home_private"`
		DevicePrivate string `json:"device_private"`
		HomePublic    string `json:"home_public"`
		DevicePublic  string `json:"device_public"`
		Secret        string `json:"secret"`
		Messages      []struct {
			Name, From, Nonce, Sealed string
			Long                      int
		} `json:"messages"`
	}
	if err := json.Unmarshal(text, &v); err != nil {
		t.Fatal(err)
	}
	h := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	home, err := newKeys(true, h(v.HomePrivate), h(v.DevicePublic), h(v.Secret))
	if err != nil {
		t.Fatal(err)
	}
	device, err := newKeys(false, h(v.DevicePrivate), h(v.HomePublic), h(v.Secret))
	if err != nil {
		t.Fatal(err)
	}
	q := question{1, 2, 3, 4, 5, 6, 7, 8}
	all := map[string]words{
		"ask":                     {kind: kindAsk, question: q, since: 1_800_000_000, number: 258},
		"ask, long":               {kind: kindAsk, question: q, since: 1_800_000_000, number: 258},
		"yes":                     {kind: kindYes, question: q, seen: at("203.0.113.9:41641")},
		"yes, through the server": {kind: kindYes, question: q},
		"here":                    {kind: kindHere, since: 1_800_000_001, number: 7, hard: true, addresses: []netip.AddrPort{at("192.0.2.44:51820"), at("[2001:db8::7]:4242")}},
		"here, many sockets":      {kind: kindHere, since: 1_800_000_001, number: 7, hard: true, many: true, addresses: []netip.AddrPort{at("192.0.2.44:51820"), at("[2001:db8::7]:4242")}},
		"bye":                     {kind: kindBye},
	}
	if len(v.Messages) != len(all) {
		t.Fatal(len(v.Messages))
	}
	for _, m := range v.Messages {
		from, to := device, home
		if m.From == "home" {
			from, to = home, device
		}
		sealed := h(m.Sealed)
		if got := from.sealWith(all[m.Name], m.Long, h(m.Nonce)); !slices.Equal(got, sealed) {
			t.Errorf("%s: %x", m.Name, got)
		}
		if size := map[string]int{"ask": askSize, "yes": yesSize}[m.Name]; size > 0 && size != len(sealed) {
			t.Errorf("%s: %d bytes", m.Name, len(sealed))
		}
		if got, ok := to.open(sealed); !ok || !reflect.DeepEqual(got, all[m.Name]) {
			t.Errorf("%s: %+v", m.Name, got)
		}
		if _, ok := from.open(sealed); ok {
			t.Errorf("%s: the end that wrote it reads it", m.Name)
		}
		for i := range sealed {
			if _, ok := to.open(sealed[:i]); ok {
				t.Errorf("%s: cut after %d", m.Name, i)
			}
			changed := slices.Clone(sealed)
			changed[i] ^= 1
			if _, ok := to.open(changed); ok {
				t.Errorf("%s: byte %d", m.Name, i)
			}
		}
	}
	if _, err := newKeys(false, h(v.DevicePrivate), make([]byte, 32), h(v.Secret)); err == nil {
		t.Error("a key that fits everybody")
	}
}

func FuzzNothingFromOutsideBreaksIt(f *testing.F) {
	_, q := stunQuestion()
	f.Add(q)
	f.Add([]byte{kindHere, 0, 0, 0, 1, 1, 32})
	f.Fuzz(func(_ *testing.T, b []byte) {
		readWords(b)
		readSTUN(b)
		isWireGuard(b)
	})
}

// The example of RFC 5769, section 2.2 and 2.3, without what is not read here.
func TestReadsAnAnswerOfSTUN(t *testing.T) {
	id := "b7e7a701bc34d686fa87dfae"
	for want, attribute := range map[string]string{
		"192.0.2.1:32853": "002000080001a147e112a643",
		"[2001:db8:1234:5678:11:2233:4455:6677]:32853": "002000140002a1470113a9faa5d3f179bc25f4b5bed2b9d9",
	} {
		text, _ := hex.DecodeString("0101" + "00" + hex.EncodeToString([]byte{byte(len(attribute)/2 + 8)}) + "2112a442" + id + "80220004" + "74657374" + attribute)
		got, seen, ok := readSTUN(text)
		if !ok || hex.EncodeToString(got[:]) != id || seen.String() != want {
			t.Errorf("%v %x %v", ok, got, seen)
		}
		if _, _, ok := readSTUN(text[:len(text)-3]); ok {
			t.Error("a cut one")
		}
	}
	if _, q := stunQuestion(); !isSTUN(q) || len(q) != 20 {
		t.Errorf("%x", q)
	}
}

// play runs the rules for d; answer says how long the way to a place is, or 0 when it is closed.
func play(p *paths, now *time.Duration, d time.Duration, answer func(place) time.Duration) (all []todo) {
	type back struct {
		at   time.Duration
		from place
		q    question
	}
	var backs []back
	for end := *now + d; *now < end; {
		slices.SortStableFunc(backs, func(a, b back) int { return int(a.at - b.at) })
		for len(backs) > 0 && backs[0].at <= *now {
			p.wasAnswered(*now, backs[0].from, backs[0].q)
			backs = backs[1:]
		}
		for _, do := range p.tick(*now) {
			if do.ask {
				if rtt := answer(do.to); rtt > 0 {
					backs = append(backs, back{*now + rtt, do.to, do.question})
				}
			}
			all = append(all, do)
		}
		next := min(p.wakes(*now), end)
		for _, b := range backs {
			next = min(next, max(b.at, *now+1))
		}
		*now = next
	}
	return all
}

func TestTheQuickestOpenWayIsTaken(t *testing.T) {
	now := ms
	p := newPaths(now)
	if r := p.way(now); r.direct || !r.byServer {
		t.Fatal(r)
	}
	inner, outer, six := at("192.168.1.5:4000"), at("203.0.113.9:4000"), at("[2001:db8::5]:4000")
	p.theyAreAt(now, 1, false, false, []netip.AddrPort{inner, outer, six})
	open := func(to place) time.Duration {
		return map[netip.AddrPort]time.Duration{outer: 40 * ms, six: 25 * ms}[to.at]
	}
	play(p, &now, 100*ms, open)
	if r := p.way(now); r != (route{direct: true, to: place{at: six}}) {
		t.Fatalf("%+v", r)
	}
	p.busy(now)
	play(p, &now, 4*time.Second, open)
	for _, do := range play(p, &now, 10*time.Second, open) {
		if do.to.at == inner {
			t.Fatal("the closed one is asked for ever")
		}
	}
}

func TestAWayThatDiesIsLeftInTimeAndNeverWithoutTheOtherOne(t *testing.T) {
	now := ms
	p := newPaths(now)
	outer := at("203.0.113.9:4000")
	p.theyAreAt(now, 1, false, false, []netip.AddrPort{outer})
	open := func(place) time.Duration { return 30 * ms }
	for range 50 {
		p.busy(now)
		play(p, &now, 100*ms, open)
	}
	if p.way(now).byServer {
		t.Fatal(p.way(now))
	}
	dead, both, left, says := now, time.Duration(0), time.Duration(0), false
	for left == 0 {
		p.busy(now)
		for _, do := range play(p, &now, 20*ms, func(place) time.Duration { return 0 }) {
			says = says || !do.ask
		}
		r := p.way(now)
		if r.byServer && both == 0 {
			both = now - dead
		}
		if !r.direct {
			left = now - dead
		}
	}
	if both < 700*ms || both > 1250*ms || left < 2400*ms || left > 3100*ms || !says {
		t.Fatal(both, left, says)
	}
	play(p, &now, 100*ms, open)
	if r := p.way(now); !r.direct || r.to.at != outer {
		t.Fatalf("it does not come back: %+v", r)
	}
}

func TestAfterARestTheFirstPacketsGoBothWays(t *testing.T) {
	now := ms
	p := newPaths(now)
	p.theyAreAt(now, 1, false, false, []netip.AddrPort{at("203.0.113.9:4000")})
	open := func(place) time.Duration { return 30 * ms }
	if asked := len(play(p, &now, 100*time.Second, open)); asked >= 14 {
		t.Errorf("%d questions in 100 s in which nothing goes", asked)
	}
	play(p, &now, 10*time.Second, open)
	p.busy(now)
	if r := p.way(now); !r.direct || !r.byServer {
		t.Errorf("%+v", r)
	}
	play(p, &now, 50*ms, open)
	if r := p.way(now); !r.direct || r.byServer {
		t.Errorf("%+v", r)
	}
}

func TestWhoHasMovedGetsTheNextPacketInTheNewNetwork(t *testing.T) {
	now := ms
	p := newPaths(now)
	before, after := place{at: at("198.51.100.7:1000")}, place{at: at("192.0.2.8:2000")}
	p.theyAreAt(now, 1, false, false, []netip.AddrPort{before.at})
	play(p, &now, time.Second, func(place) time.Duration { return 30 * ms })
	p.wasAsked(now, after, long)
	if r := p.way(now); r.to != before {
		t.Fatalf("%+v", r)
	}
	p.theyHaveMoved(now)
	if r := p.way(now); r.direct {
		t.Fatalf("%+v", r)
	}
	p.take(now, after)
	if r := p.way(now); r != (route{direct: true, to: after}) {
		t.Fatalf("%+v", r)
	}
	play(p, &now, 200*ms, func(to place) time.Duration {
		if to == after {
			return 50 * ms
		}
		return 0
	})
	if p.used == nil || p.used.place != after || p.used.rtt != 50*ms {
		t.Fatalf("%+v", p.used)
	}
	// And the other way round: here it has moved, and asks everybody at once.
	p.weHaveMoved(now)
	if r := p.way(now); r.direct {
		t.Fatalf("%+v", r)
	}
	if first := p.tick(now); len(first) == 0 {
		t.Fatal(first)
	}
}

func TestEachQuestionCountsOnce(t *testing.T) {
	var o once
	is := func(want bool, all ...uint32) {
		t.Helper()
		for _, n := range all {
			if o.isNew(n) != want {
				t.Errorf("%d: %v", n, !want)
			}
		}
	}
	is(true, 1, 5, 3, 4, 2, 70, 69, 4000) // in any order
	is(false, 1, 5, 3, 4, 2, 70, 69, 4000)
	for n := uint32(71); n < 4000; n++ {
		is(true, n)
	}
	// And not again when many have come since then.
	is(true, 6000)
	is(false, 1, 70, 1903, 1904, 1905, 3999, 4000, 6000)
	is(true, 4001, 5999, 1<<32-1)
	is(false, 6001, 1<<32-1, 1<<32-4097)
	is(true, 1<<32-4096)
}

// The question of a socket that only guesses is a short one. So the first one back is short as well, and when it is
// answered a long one follows.
func TestAShortQuestionIsEnoughToFindEachOther(t *testing.T) {
	now := ms
	p := newPaths(now)
	there := place{at: at("198.51.100.77:1234")}
	p.wasAsked(now, there, askSize)
	// What the other end says about its addresses in the meantime does not make it forgotten.
	p.theyAreAt(now, 1, true, true, []netip.AddrPort{at("198.51.100.77:99")})
	var asked []bool
	for _, do := range play(p, &now, 70*ms, func(to place) time.Duration {
		if to == there {
			return 30 * ms
		}
		return 0
	}) {
		if do.to == there {
			asked = append(asked, do.long)
		}
	}
	if r := p.way(now); r.to != there || !slices.Equal(asked, []bool{false, true}) {
		t.Fatal(r, asked)
	}
}

// Somebody on the way sends the questions of the other end from other people's addresses.
func TestAFalseAddressWinsNothingAndTakesNoWayFromAnybody(t *testing.T) {
	for _, c := range []struct{ size, every int }{{askSize, 1}, {askSize, 10}, {askSize, 100}, {long, 5}} {
		now := ms
		p := newPaths(now)
		ours, theirs := at("203.0.113.9:4000"), at("198.51.100.66:53")
		every := time.Duration(c.every) * ms
		open := func(to place) time.Duration {
			if to.at == ours {
				return every / 2
			}
			return 0
		}
		p.theyAreAt(now, 1, false, false, []netip.AddrPort{ours})
		play(p, &now, 100*ms, open)
		came, went := 0, 0
		for i := range 10_000 / c.every {
			p.busy(now)
			// One address, and many of them.
			for _, from := range []netip.AddrPort{theirs, netip.AddrPortFrom(theirs.Addr(), uint16(1000+i))} {
				p.wasAsked(now, place{at: from}, c.size)
				came, went = came+c.size, went+yesSize
			}
			for _, do := range play(p, &now, every, open) {
				if do.ask && do.to.at != ours {
					if went += askSize; do.long {
						went += long - askSize
					}
				}
			}
			if r := p.way(now); r.to.at != ours {
				t.Fatalf("%+v", r)
			}
		}
		if went > 3*came {
			t.Errorf("%d bytes every %v: %d came, %d went", c.size, every, came, went)
		}
	}
}

func TestAnAnswerThatNobodyAskedForMeansNothing(t *testing.T) {
	now := ms
	p := newPaths(now)
	there := place{at: at("198.51.100.77:1234")}
	p.theyAreAt(now, 1, false, false, []netip.AddrPort{there.at})
	do := p.tick(now)[0]
	p.wasAnswered(now+5*ms, there, question{})
	p.wasAnswered(now+5*ms, place{at: at("198.51.100.78:1234")}, do.question)
	p.wasAnswered(now+5*ms, place{1, there.at}, do.question)
	if p.way(now).direct {
		t.Fatal("believed")
	}
	p.theyAreAt(now, 1, false, false, []netip.AddrPort{at("198.51.100.79:1")})
	p.theyAreAt(now, 0, false, false, []netip.AddrPort{at("198.51.100.79:1")})
	if len(p.all) != 1 || !do.long {
		t.Fatalf("%+v", p.all)
	}
}

func TestARouterWithANewPortForEverybodyIsGuessedAt(t *testing.T) {
	now := ms
	p := newPaths(now)
	theirs := []netip.AddrPort{at("10.0.0.7:4000"), at("203.0.113.9:4000")}
	count := func(d time.Duration) (n int) {
		for _, do := range play(p, &now, d, func(place) time.Duration { return 0 }) {
			if do.guess {
				n++
				if do.to.at.Addr() != theirs[1].Addr() || do.to.at.Port() < 1024 {
					t.Fatal(do.to)
				}
			}
		}
		return n
	}
	p.theyAreAt(now, 1, true, false, theirs)
	if n := count(time.Second); n != 0 {
		t.Fatal("nothing is open there yet: ", n)
	}
	p.theyAreAt(now, 2, true, true, theirs)
	if n := count(3 * time.Second); n != guesses {
		t.Fatal(n)
	}
	// Whoever says it again and again does not make this end send all the time.
	p.theyAreAt(now, 3, true, true, theirs)
	if n := count(time.Second); n != 0 {
		t.Fatal(n)
	}
}
