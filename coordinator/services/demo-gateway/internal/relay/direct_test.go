package relay

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/control"
	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/wire"
)

const (
	helloDirect = `{"t":"hello","width":800,"height":1744,"scale":2,"codec":"avc1.42e028","device":"iPhone 17","direct":true}`
	stunServer  = "stun.example:3478"
	may         = `{"t":"ways","direct":true,"stun":["` + stunServer + `"]}`
	mayNot      = `{"t":"ways","direct":false}`
	fingerprint = "0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A:0A"
)

func offerOf(try int, kind string) string {
	return fmt.Sprintf(`{"t":%q,"try":%d,"ufrag":"abcd","pwd":"abcdefghijklmnopqrstuv","fingerprint":%q}`, kind, try, fingerprint)
}

func candidateOf(try, port int) string {
	return fmt.Sprintf(`{"t":"candidate","try":%d,"ip":"203.0.113.7","port":%d}`, try, port)
}

func wayOf(try int, way string) string { return fmt.Sprintf(`{"t":"way","try":%d,"way":%q}`, try, way) }
func tryOf(try int) string {
	return fmt.Sprintf(`{"t":"direct","try":%d,"stun":["%s"]}`, try, stunServer)
}

// count is how often exactly this message has come.
func (c *end) count(text string) (n int) {
	for _, t := range c.all() {
		if t == text {
			n++
		}
	}
	return n
}

// about is all that has come with one of these kinds, in its order.
func (c *end) about(kinds ...string) (all []string) {
	for _, t := range c.all() {
		if kind, _ := is(t, "t").(string); slices.Contains(kinds, kind) {
			all = append(all, t)
		}
	}
	return all
}

// flushed waits until all that one side has sent before has reached the other one.
func (e *env) flushed(from, to *end, mark string) {
	e.t.Helper()
	from.send(mark)
	e.eventually(mark, to.has(mark))
}

func newDirect(t *testing.T) (e *env, p *pod, v, d *end, metrics *prometheus.Registry) {
	t.Helper()
	e = newEnv(t)
	e.gate.answer.Direct, e.gate.answer.Stun = true, []string{stunServer}
	metrics = prometheus.NewRegistry()
	p = e.pod(func(o *Options) { o.Registerer = metrics })
	v = e.visitor(p)
	e.eventually("the visitor reads the state", v.has(`"t":"demo"`))
	d = e.device(p)
	d.send(helloDirect)
	e.eventually("the visitor hears that he may try", v.has(may))
	if err := d.show(1, true, 100); err != nil {
		t.Fatal(err)
	}
	e.eventually("the first picture", v.saw(1))
	return e, p, v, d, metrics
}

// goes takes a try up to the picture that he sees.
func (e *env) goes(v, d *end, try int) {
	e.t.Helper()
	// One before him may have had a try with the same number.
	pass := func(from, to *end, says, hears string) {
		e.t.Helper()
		before := to.count(hears)
		from.send(says)
		e.eventually(hears, func() bool { return to.count(hears) > before })
	}
	pass(v, d, fmt.Sprintf(`{"t":"direct","try":%d}`, try), tryOf(try))
	pass(d, v, offerOf(try, "offer"), offerOf(try, "offer"))
	pass(v, d, offerOf(try, "answer"), offerOf(try, "answer"))
	pass(v, d, wayOf(try, "direct"), wayOf(try, "direct"))
}

func counted(t *testing.T, metrics *prometheus.Registry, want string) {
	t.Helper()
	want = strings.ReplaceAll(strings.TrimSpace(want), "\t", "") + "\n"
	if err := testutil.GatherAndCompare(metrics, strings.NewReader(want), "demo_gateway_direct_tries_total", "demo_gateway_direct_pictures_total",
		"demo_gateway_direct_picture_bytes_total"); err != nil {
		t.Error(err)
	}
}

func TestDirect(t *testing.T) {
	e, _, v, d, metrics := newDirect(t)
	e.goes(v, d, 1)

	// Eight addresses of each, and no more.
	for port := range 12 {
		v.send(candidateOf(1, 50000+port))
		d.send(candidateOf(1, 60000+port))
	}
	e.flushed(v, d, `{"t":"key","key":"tab"}`)
	e.flushed(d, v, `{"t":"state","state":"running"}`)
	if his, its := len(d.about("candidate")), len(v.about("candidate")); his != 8 || its != 8 {
		t.Errorf("%d addresses of his and %d of the device were passed on, want 8 and 8", his, its)
	}

	// A picture that still comes goes nowhere, and nobody is asked for a key frame.
	asked := d.count(`{"t":"keyframe"}`)
	for n := uint32(2); n < 5; n++ {
		if err := d.show(n, false, 100); err != nil {
			t.Fatal(err)
		}
	}
	d.send(`{"t":"sent","try":1,"pictures":150,"bytes":1250000}`)
	e.flushed(d, v, `{"t":"state","state":"launching"}`)
	time.Sleep(3 * second)
	if v.saw(2)() || d.count(`{"t":"keyframe"}`) != asked {
		t.Errorf("he got a picture of the relay, or the device was asked for one: %v", d.all())
	}

	// What he does still comes through here, with its number.
	v.send(`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0,"n":1}`)
	e.eventually("a finger", d.has(`"n":1`))

	// The device ends it. From then on the pictures are his, beginning with a key frame.
	d.send(`{"t":"sent","try":1,"pictures":2,"bytes":1000}`)
	d.send(wayOf(1, "relay"))
	e.eventually("the relay again", v.has(wayOf(1, "relay")))
	for n := uint32(6); n < 9; n++ {
		if err := d.show(n, n == 7, 100); err != nil {
			t.Fatal(err)
		}
	}
	e.eventually("a picture of the relay", v.saw(8))
	if v.saw(9)() || slices.Contains(v.pictures, 6) || v.wrong != "" {
		t.Errorf("pictures %v %s", v.pictures, v.wrong)
	}

	// What still comes about it goes nowhere: it is over.
	v.send(wayOf(1, "direct"))
	v.send(candidateOf(1, 40000))
	v.send(`{"t":"direct","try":1}`)
	e.flushed(v, d, `{"t":"key","key":"escape"}`)
	if n := d.count(wayOf(1, "direct")); n != 1 || d.has("40000")() || d.count(tryOf(1)) != 1 {
		t.Errorf("a try that is over goes on: %v", d.about("way", "candidate", "direct"))
	}

	// Another one, and he ends it.
	e.goes(v, d, 2)
	v.send(wayOf(2, "relay"))
	e.eventually("he wants the relay", d.has(wayOf(2, "relay")))
	v.send(`{"t":"direct","try":3}`)
	e.eventually("and a third one", d.has(tryOf(3)))
	d.send(wayOf(3, "relay"))
	e.eventually("that does not work", v.has(wayOf(3, "relay")))
	counted(t, metrics, `
	# HELP demo_gateway_direct_picture_bytes_total Bytes of the pictures that went directly, as the devices say.
	# TYPE demo_gateway_direct_picture_bytes_total counter
	demo_gateway_direct_picture_bytes_total 1.251e+06
	# HELP demo_gateway_direct_pictures_total Pictures that went directly, as the devices say.
	# TYPE demo_gateway_direct_pictures_total counter
	demo_gateway_direct_pictures_total 152
	# HELP demo_gateway_direct_tries_total Tries of a direct way: begun, direct (the visitor sees the picture), failed before that, or lost after it. One that ends with its visitor is neither.
	# TYPE demo_gateway_direct_tries_total counter
	demo_gateway_direct_tries_total{result="begun"} 3
	demo_gateway_direct_tries_total{result="direct"} 2
	demo_gateway_direct_tries_total{result="failed"} 1
	demo_gateway_direct_tries_total{result="lost"} 2
	`)
	for _, secret := range []string{"203.0.113.7", "abcdefghijklmnopqrstuv", fingerprint} {
		if strings.Contains(e.logs.String(), secret) {
			t.Errorf("the log has %q", secret)
		}
	}
}

// The device cannot say what he sees, and none of the two can say something before its turn.
func TestDirect_OutOfTurn(t *testing.T) {
	e, _, v, d, _ := newDirect(t)
	d.send(offerOf(1, "offer")) // nobody has asked
	v.send(offerOf(1, "answer"))
	v.send(wayOf(1, "direct"))
	v.send(`{"t":"direct","try":2}`)
	e.eventually("the try", d.has(tryOf(2)))
	v.send(offerOf(2, "answer")) // to no offer
	v.send(wayOf(2, "direct"))
	e.flushed(v, d, `{"t":"key","key":"tab"}`)
	d.send(candidateOf(2, 60000))
	d.send(offerOf(1, "offer"))
	d.send(wayOf(2, "direct"))
	e.flushed(d, v, `{"t":"state","state":"running"}`)
	if his, its := v.about("offer", "candidate", "way"), d.about("answer", "way"); len(his) > 0 || len(its) > 0 {
		t.Errorf("he hears %v, the device hears %v", his, its)
	}
	d.send(offerOf(2, "offer"))
	d.send(offerOf(2, "offer"))
	e.eventually("the offer", v.has(offerOf(2, "offer")))
	v.send(offerOf(2, "answer"))
	v.send(offerOf(2, "answer"))
	e.flushed(v, d, `{"t":"key","key":"escape"}`)
	if v.count(offerOf(2, "offer")) != 1 || d.count(offerOf(2, "answer")) != 1 {
		t.Error("the second one of a kind goes on")
	}
}

func TestDirect_TenTries(t *testing.T) {
	e, _, v, d, _ := newDirect(t)
	for n := 1; n <= 13; n++ {
		v.send(fmt.Sprintf(`{"t":"direct","try":%d}`, n))
	}
	e.flushed(v, d, `{"t":"key","key":"tab"}`)
	if n := len(d.about("direct")); n != 10 {
		t.Errorf("%d tries", n)
	}
}

// Nobody is told that he may when one of the three does not want it: the provider, the owner of the machine, or an old device.
func TestDirect_NotWanted(t *testing.T) {
	for name, c := range map[string]struct {
		on    bool
		hello string
	}{
		"the provider":  {false, helloDirect},
		"the machine":   {true, strings.Replace(helloDirect, `,"direct":true`, "", 1)},
		"the machine 2": {true, strings.Replace(helloDirect, `true`, "false", 1)},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.gate.answer.Direct, e.gate.answer.Stun = c.on, []string{stunServer}
			p := e.pod()
			v := e.visitor(p)
			d := e.device(p)
			d.send(c.hello)
			e.flushed(d, v, `{"t":"state","state":"running"}`)
			v.send(`{"t":"direct","try":1}`)
			e.flushed(v, d, `{"t":"key","key":"tab"}`)
			if len(v.about("ways"))+len(d.about("direct")) > 0 {
				t.Errorf("he hears %v, the device hears %v", v.about("ways"), d.about("direct"))
			}
		})
	}
}

// The provider switches it off while a demo goes on.
func TestDirect_SwitchedOff(t *testing.T) {
	e, _, v, d, _ := newDirect(t)
	e.goes(v, d, 1)
	e.gate.do(func() { e.gate.answer.Direct = false })
	e.eventually("he hears it", v.has(mayNot))
	e.eventually("the device hears it", d.has(wayOf(1, "relay")))
	v.send(`{"t":"direct","try":2}`)
	e.flushed(v, d, `{"t":"key","key":"tab"}`)
	if d.has(tryOf(2))() {
		t.Error("he can still try")
	}
	if err := d.show(2, true, 100); err != nil {
		t.Fatal(err)
	}
	e.eventually("a picture of the relay", v.saw(2))
	e.gate.do(func() { e.gate.answer.Direct = true })
	e.eventually("on again", func() bool { return v.count(may) == 2 })
	v.send(`{"t":"direct","try":3}`)
	e.eventually("he tries again", d.has(tryOf(3)))
}

// When his socket ends, the direct way ends with it, whatever his browser would like. So does the one whose page is open
// somewhere else, also when that browser does not answer.
func TestDirect_Gone(t *testing.T) {
	const gone = `{"t":"gone"}`
	t.Run("cut", func(t *testing.T) {
		e, p, v, d, _ := newDirect(t)
		e.goes(v, d, 1)
		_ = v.conn.CloseNow()
		e.eventually("the device hears it", d.has(gone))
		v = e.visitor(p)
		e.eventually("he may try again", v.has(may))
		e.goes(v, d, 1) // his numbers begin again
		if d.count(gone) != 1 {
			t.Errorf("%d times gone", d.count(gone))
		}
	})
	t.Run("another tab", func(t *testing.T) {
		e, p, v, d, _ := newDirect(t)
		e.goes(v, d, 1)
		next := e.visitor(p)
		e.eventually("the device hears it", d.has(gone))
		e.eventually("he may try", next.has(may))
		e.goes(next, d, 1)
		v.closes("the first one", 4409)
		if all := d.about("gone", "direct"); !slices.Equal(all, []string{tryOf(1), gone, tryOf(1)}) {
			t.Errorf("the device hears %v", all)
		}
	})
	t.Run("another tab, and the first one hangs", func(t *testing.T) {
		e, p, v, d, _ := newDirect(t)
		e.goes(v, d, 1)
		v.deaf.Store(true)
		t.Cleanup(func() { v.deaf.Store(false) })
		e.flushed(d, v, `{"t":"state","state":"running"}`) // the one that it still reads
		from := time.Now()
		e.visitor(p)
		e.eventually("the device hears it", d.has(gone))
		if took := time.Since(from); took > 2*time.Second { // the library waits 5 s for the answer of the first one
			t.Errorf("after %v", took)
		}
	})
	t.Run("the demo is over", func(t *testing.T) {
		e, _, v, d, _ := newDirect(t)
		e.goes(v, d, 1)
		v.send(`{"t":"end"}`)
		d.closes("the device", websocket.StatusNormalClosure)
	})
	t.Run("who has done nothing", func(t *testing.T) {
		e, p, v, d, _ := newDirect(t)
		_ = v.conn.Close(websocket.StatusGoingAway, "")
		v = e.visitor(p)
		e.eventually("he may try", v.has(may))
		e.flushed(v, d, `{"t":"key","key":"tab"}`)
		if d.has(gone)() {
			t.Error("the device never knew of him")
		}
	})
}

// What an old page has said waits perhaps for the device while a new one speaks already.
func TestDirect_LateWords(t *testing.T) {
	e, p, v, d, _ := newDirect(t)
	e.goes(v, d, 1)
	s := p.here(demoID)
	s.mu.Lock()
	to := s.device
	s.mu.Unlock()
	says := func(who *viewer, text string) { s.hand(bg, to, who, &wire.Short{Kind: wire.Text, Out: []byte(text)}) }
	old, next := &viewer{number: 100}, &viewer{number: 101}
	says(old, `{"t":"text","text":"1"}`)
	says(next, `{"t":"text","text":"2"}`)
	says(old, `{"t":"text","text":"late"}`)
	s.gone(bg, to, old)
	says(next, `{"t":"text","text":"3"}`)
	s.gone(bg, to, next)
	s.gone(bg, to, next)
	says(next, `{"t":"text","text":"late"}`)
	says(&viewer{number: 102}, `{"t":"text","text":"4"}`)
	e.eventually("the last one", d.has(`"4"`))
	want := []string{`{"t":"gone"}`, `{"t":"text","text":"1"}`, `{"t":"gone"}`, `{"t":"text","text":"2"}`, `{"t":"text","text":"3"}`, `{"t":"gone"}`, `{"t":"text","text":"4"}`}
	if got := d.about("text", "gone"); !slices.Equal(got, want) {
		t.Errorf("the device hears\n%q\nwant\n%q", got, want)
	}
}

// Two pages of one visitor, and both do something all the time: nothing of the old one comes after the first of the new one.
func TestDirect_OneAfterTheOther(t *testing.T) {
	e, p, v, d, _ := newDirect(t)
	for round := range 5 {
		stop := make(chan struct{})
		sent := make(chan struct{})
		go func(c *end) {
			defer close(sent)
			for {
				select {
				case <-stop:
					return
				default:
				}
				if c.conn.Write(bg, websocket.MessageText, []byte(fmt.Sprintf(`{"t":"text","text":"old%d"}`, round))) != nil {
					return
				}
			}
		}(v)
		e.eventually("the old one", d.has(fmt.Sprintf("old%d", round)))
		next := e.visitor(p)
		e.flushed(next, d, fmt.Sprintf(`{"t":"text","text":"new%d"}`, round))
		close(stop)
		<-sent
		v = next
		v.send(fmt.Sprintf(`{"t":"text","text":"old%d"}`, round+1))
	}
	all := strings.Join(d.about("text", "gone"), "")
	for round := range 5 {
		_, after, _ := strings.Cut(all, fmt.Sprintf("new%d", round))
		if strings.Contains(after, fmt.Sprintf("old%d\"", round)) {
			t.Errorf("something of the old page came after the new one, round %d", round)
		}
	}
}

// An app counts as started from the first picture that the visitor has got from here. A page of his own can have the direct way
// while the app still starts: if nothing came from here after that, the start would count as failed, and the time without a
// touch that the maker of a link may set would never begin.
func TestDirect_BeforeTheFirstPicture(t *testing.T) {
	for name, idle := range map[string]int{"without a limit": 0, "the link has one without a touch": 40} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.gate.answer.Direct, e.gate.answer.Stun = true, []string{stunServer}
			e.gate.answer.IdleSeconds = idle
			p := e.pod()
			v := e.visitor(p)
			d := e.device(p)
			d.send(helloDirect)
			e.eventually("he may try", v.has(may))
			v.send(`{"t":"direct","try":1}`)
			e.eventually("the try", d.has(tryOf(1)))
			d.send(offerOf(1, "offer"))
			e.eventually("the offer", v.has(offerOf(1, "offer")))
			v.send(offerOf(1, "answer"))
			v.send(wayOf(1, "direct"))
			e.flushed(v, d, `{"t":"key","key":"tab"}`)

			// The app is there. The device sends its pictures to both, as long as it does not hear that he sees them.
			if d.has(wayOf(1, "direct"))() {
				t.Error("the device sends none to the relay any more, and he has had none from it")
			}
			if err := d.show(1, true, 100); err != nil {
				t.Fatal(err)
			}
			e.flushed(d, v, `{"t":"state","state":"running"}`)
			if !v.saw(1)() {
				t.Error("the first picture did not go through here")
			}
			v.send(wayOf(1, "direct"))
			e.flushed(v, d, `{"t":"key","key":"escape"}`)
			if !d.has(wayOf(1, "direct"))() {
				t.Error("now he may go over")
			}
			e.eventually("build-gateway knows that the app has started", func() bool { return e.gate.state().State == "running" })
			if idle > 0 {
				v.closes("the visitor", websocket.StatusNormalClosure)
				d.closes("the device", websocket.StatusNormalClosure)
				e.endsWith(control.Idle)
			}
		})
	}
}
