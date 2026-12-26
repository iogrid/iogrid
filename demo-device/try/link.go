package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"strings"
	"time"
)

// ourLinks is what the probe declares in its Info.plist.
const ourLinks = "iogrid-probe"

// opened is what became of a link of the visitor.
type opened struct {
	Is       string  `json:"is"`
	Answered float64 `json:"answered_ms"`
	Asked    bool    `json:"ios_asked"` // iOS has asked him before the app got it
	Sign     bool    `json:"sign"`      // our sign was over the app then
	Arrived  float64 `json:"arrived_ms"`
	Exactly  bool    `json:"exactly"`
	Away     bool    `json:"away"`
}

// link: what the visitor sends reaches the app as it is, also when the app has ended before, and nobody else gets a link.
func (v *visitor) link() (any, error) {
	answers := map[string]opened{}
	begin := ourLinks + "://connect?to=a"
	for i, one := range []struct {
		name, link string
		ended      bool // the app is not there any more
	}{
		{"the first link", begin + "&ask=b", false},
		{"the same once more", begin + "&ask=b", false},
		{"marks of a shell", begin + "&ask=b;$(id)'*!#(end)", false},
		{"2,048 letters", begin + "&ask=" + strings.Repeat("x", 2048-len(begin+"&ask=")), false},
		{"an app that has ended", begin + "&ask=c", true},
	} {
		if one.ended {
			at := time.Now()
			_ = exec.Command("xcrun", "simctl", "terminate", "booted", probeID).Run()
			if !v.until(20*time.Second, v.seen(at, "app_stopped")) {
				v.verdict(false, "the device does not say that the app has ended")
			}
		}
		shot := fmt.Sprintf("link-%d", i+1)
		o := v.opens(i+1, one.link, shot)
		answers[one.name] = o
		v.verdict(o.Is == "opened" && o.Exactly, "%s: %s after %.0f ms, iOS asks: %v, in the app after %.0f ms, as it is: %v (LOOK: %s.png)", one.name, o.Is, o.Answered, o.Asked, o.Arrived, o.Exactly, shot)
		if o.Asked {
			// If simctl waited for his answer, his taps would wait too, and he could never give it.
			v.verdict(o.Answered < o.Arrived && !o.Sign, "%s: he can answer what iOS asks: the device was free before, our sign lies over it: %v", one.name, o.Sign)
		}
	}
	for i, link := range []string{"maps://?q=a", "tel:5550100", "prefs:root=General", "nobody-has-this://a", "https://example.org/"} {
		shot := fmt.Sprintf("link-of-another-%d", i+1)
		o := v.opens(100+i, link, shot)
		scheme, _, _ := strings.Cut(link, ":")
		answers[scheme] = o
		v.verdict(o.Is == "not_of_this_app" && !o.Away && o.Arrived == 0, "%s does not open: %q, the app was away: %v (LOOK: %s.png)", scheme, o.Is, o.Away, shot)
	}
	for _, o := range answers {
		if o.Is == "" {
			return answers, errors.New("a link got no answer")
		}
	}
	return answers, nil
}

// opens sends a link. Where iOS asks, he taps Open, after a picture of the question.
func (v *visitor) opens(id int, link, shot string) (o opened) {
	message, _ := json.Marshal(map[string]any{"t": "link", "id": id, "link": link})
	at := v.send("%s", message)
	answer := func() bool {
		for _, s := range v.messages {
			if s.m["t"] == "link" && s.m["id"] == float64(id) {
				o.Is, _ = s.m["is"].(string)
				o.Answered = math.Round(ms(s.at.Sub(at)))
			}
		}
		return o.Is != ""
	}
	v.until(3*time.Second, answer)
	e, ok := v.hears(at, "link", 4*time.Second)
	v.shot(shot)
	o.Sign = v.isSign(shot)
	if !ok && o.Is != "not_of_this_app" {
		o.Asked = true
		v.tap(add[0], add[1])
		e, ok = v.hears(at, "link", 10*time.Second)
		v.shot(shot + "-after-open")
	}
	if ok {
		var got string
		_ = json.Unmarshal(e.V, &got)
		o.Arrived, o.Exactly = math.Round(ms(e.time().Sub(at))), got == link
	}
	v.until(20*time.Second, answer)
	o.Away = len(v.events(at, "away")) > 0
	time.Sleep(time.Second)
	return o
}
