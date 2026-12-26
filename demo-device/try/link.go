package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ourLinks is what the probe declares in its Info.plist.
const ourLinks = "iogrid-probe"

// opened is what became of a link of the visitor.
type opened struct {
	Is       string  `json:"is"`
	Answered float64 `json:"answered_ms"`
	Asked    bool    `json:"ios_asked"` // something of iOS lay over the app, and it had not got the link
	Tapped   float64 `json:"he_answered_ms,omitempty"`
	Button   float64 `json:"button_at,omitempty"` // so far down the glass is the button that opened it
	Sign     bool    `json:"sign"`                // our sign was over the app then
	Arrived  float64 `json:"arrived_ms"`
	Exactly  bool    `json:"exactly"`
	Differs  string  `json:"differs,omitempty"` // where, and how long is what the app got
	Away     bool    `json:"away"`
}

// link: what the visitor sends reaches the app as it is, also when the app has ended before, and nobody else gets a link.
func (v *visitor) link() (any, error) {
	answers := map[string]opened{}
	begin := ourLinks + "://connect?to=a"
	// Every place in a long one says where it is, so that one sees which part is missing.
	long := func(n int) string {
		link := begin + "&ask="
		for i := 0; len(link) < n; i++ {
			link += fmt.Sprintf("%04d.", i)
		}
		return link[:n]
	}
	for i, one := range []struct {
		name, link string
		ended      bool // the app is not there any more
	}{
		{"the first link", begin + "&ask=b", false},
		{"the same once more", begin + "&ask=b", false},
		{"marks of a shell", begin + "&ask=b;$(id)'*!#(end)", false},
		{"2,047 letters", long(2047), false},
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
		if o.Is == "opened" && o.Arrived == 0 {
			v.whatIOSDid(shot)
		}
		v.verdict(o.Is == "opened" && o.Exactly, "%s: %s after %.0f ms, iOS asks: %v, in the app after %.0f ms, as it is: %v %s (LOOK: %s.png)", one.name, o.Is, o.Answered, o.Asked, o.Arrived, o.Exactly, o.Differs, shot)
		if o.Asked {
			// simctl does not wait for his answer, so his taps do not wait for it (measured: 0.2 s).
			v.verdict(o.Arrived > 0 && !o.Sign, "%s: he can answer what iOS asks: it is in the app: %v, the button is at %.3f of the height, our sign lies over it: %v; the device had answered before he did: %v", one.name, o.Arrived > 0, o.Button, o.Sign, o.Answered < o.Tapped)
		}
	}
	o := v.opens(50, long(2048), "link-too-long") // iOS would cut it
	answers["2,048 letters"] = o
	v.verdict(o.Is == "failed" && o.Arrived == 0, "2,048 letters: %q, and nothing of it in the app: %v", o.Is, o.Arrived == 0)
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

// openAt are heights of the button Open in "Open in <the app>?" on an iPhone 17 with iOS 26.5. The first is its middle (measured: 0.515 to
// 0.570). The question is one line, so its buttons are nearer to the middle than add. The others are for a name that needs more lines.
var openAt = []float64{0.542, add[1], 0.622}

// whatIOSDid keeps what iOS says about links. The trial's own are no secret.
func (v *visitor) whatIOSDid(shot string) {
	out, err := exec.Command("xcrun", "simctl", "spawn", "booted", "log", "show", "--last", "30s", "--style", "compact", "--predicate",
		`eventMessage CONTAINS[c] "`+ourLinks+`" OR eventMessage CONTAINS[c] "openURL" OR eventMessage CONTAINS[c] "SBUserNotificationAlert"`).CombinedOutput()
	if err = errors.Join(err, os.WriteFile(filepath.Join(v.reports, "log-"+shot+".txt"), out, 0o600)); err != nil {
		fmt.Fprintf(os.Stderr, "try: what iOS says about a link is not there: %v\n", err)
	}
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
	if !ok && o.Is != "not_of_this_app" && o.Is != "failed" {
		o.Asked = len(v.events(at, "covered")) > 0
		for _, y := range openAt {
			o.Tapped = math.Round(ms(v.tap(add[0], y).Sub(at)))
			if e, ok = v.hears(at, "link", 3*time.Second); ok {
				o.Button = y
				break
			}
		}
		v.shot(shot + "-after-open")
	}
	if ok {
		var got string
		_ = json.Unmarshal(e.V, &got)
		if o.Arrived, o.Exactly = math.Round(ms(e.time().Sub(at))), got == link; !o.Exactly {
			same := 0
			for same < len(got) && same < len(link) && got[same] == link[same] {
				same++
			}
			o.Differs = fmt.Sprintf("sent %d letters, got %d, the same up to %d: sent %.20q, got %.20q", len(link), len(got), same, link[same:], got[same:])
		}
	}
	v.until(20*time.Second, answer)
	o.Away = len(v.events(at, "away")) > 0
	time.Sleep(time.Second)
	return o
}
