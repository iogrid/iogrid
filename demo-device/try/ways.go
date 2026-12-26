package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// The ways out of the app, and what a demo has to bear: a slow line, an encoder that ends, ten minutes.

// verdict is a line for the one who reads only the result.
func (v *visitor) verdict(right bool, format string, args ...any) {
	word := "right"
	if !right {
		word = "WRONG"
	}
	what := fmt.Sprintf(format, args...)
	fmt.Fprintf(os.Stderr, "VERDICT: %s: %s\n", word, what)
	if !right {
		v.wrong = append(v.wrong, what)
	}
}

// Where things are on the home screen of an iPhone 17 with iOS 26 (from a picture of it).
var (
	dockSafari   = [2]float64{0.39, 0.921}
	dockMessages = [2]float64{0.61, 0.921}
	files        = [2]float64{0.845, 0.14}
	search       = [2]float64{0.5, 0.822}
)

// swipe is one finger from here to there in a quarter of a second, and then it rests for a while before it is lifted.
func (v *visitor) swipe(x, y, toX, toY float64, rest time.Duration) {
	v.touch("down", 0, x, y)
	const steps = 15
	for i := range steps {
		time.Sleep(16 * time.Millisecond)
		part := float64(i+1) / steps
		v.touch("move", 0, x+(toX-x)*part, y+(toY-y)*part)
	}
	time.Sleep(rest)
	v.touch("up", 0, toX, toY)
}

// ask makes the probe go one of its ways.
func (v *visitor) ask(way string) {
	file := filepath.Join(filepath.Dir(v.heard), "do")
	_ = os.WriteFile(file+".new", []byte(way), 0o644)
	_ = os.Rename(file+".new", file)
}

// isSign says whether a picture shows our sign: it has one colour in all four corners of its middle.
func (v *visitor) isSign(name string) bool {
	f, err := os.Open(filepath.Join(v.folder, name+".png"))
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	p, err := png.Decode(f)
	if err != nil {
		return false
	}
	size := p.Bounds().Size()
	for _, at := range [][2]float64{{0.1, 0.25}, {0.9, 0.25}, {0.1, 0.8}, {0.9, 0.8}} {
		r, g, b, _ := p.At(int(at[0]*float64(size.X)), int(at[1]*float64(size.Y))).RGBA()
		for i, c := range []uint32{r, g, b} {
			if math.Abs(float64(c>>8)-[]float64{31, 41, 55}[i]) > 14 {
				return false
			}
		}
	}
	return true
}

// went is what happened after one of the ways.
type went struct {
	Away bool    `json:"away"` // the app was not in front any more
	Sign bool    `json:"sign"`
	Back float64 `json:"back_ms"` // 0 = never
	Shot string  `json:"picture"`
	New  bool    `json:"started_again"` // the app came back from its beginning, not as it was
}

func (v *visitor) goes(shot string, do func()) went {
	w := went{Shot: shot + ".png"}
	at := time.Now()
	do()
	away, ok := v.hears(at, "away", 3*time.Second) // on a Mac it was never later than 1.5 s
	w.Away = ok
	if ok {
		time.Sleep(1200 * time.Millisecond) // it moves
	}
	v.shot(shot)
	w.Sign = v.isSign(shot)
	if ok {
		if e, ok := v.hears(away.time(), "front", 25*time.Second); ok {
			w.Back = ms(e.time().Sub(at))
			w.New = len(v.events(at, "keychain")) > 0
			time.Sleep(700 * time.Millisecond)
		}
	}
	return w
}

func command(name string, args ...string) func() {
	return func() {
		ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
		defer stop()
		if out, err := exec.CommandContext(ctx, name, args...).CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "try: %s: %v: %.300s\n", strings.Join(args, " "), err, out)
		}
	}
}

// waysOut: he stays in the app, or he sees the sign and is back in the app after it, which goes on as it was.
func (v *visitor) waysOut() (any, error) {
	answers := map[string]any{}
	var wrong error
	open := func(id string) func() { return command("xcrun", "simctl", "launch", "booted", id) }
	link := func(to string) func() { return func() { v.ask(to) } }
	for i, way := range []struct {
		shot, name string
		stays      bool // it leads nowhere, so he sees the app all the time
		either     bool // this iOS may have no such program
		do         func()
	}{
		{"way-safari", "Safari, started from outside", false, false, open("com.apple.mobilesafari")},
		{"way-link", "a link to a page", false, false, link("https://example.org/")},
		{"way-openurl", "a page, opened from outside", false, false, command("xcrun", "simctl", "openurl", "booted", "https://example.org/")},
		{"way-home", "the button Home", false, false, func() { v.send(`{"t":"button","name":"home"}`) }},
		{"way-settings", "Settings, started from outside", false, false, open("com.apple.Preferences")},
		{"way-settings-link", "a link to the settings", false, false, link("app-settings:")},
		{"way-photos", "a link to the photos", false, false, link("photos-redirect://")},
		{"way-messages", "Messages, started from outside", false, false, open("com.apple.MobileSMS")},
		{"way-sms", "a link for a message", false, true, link("sms:123")},
		{"way-maps", "a link to a map", false, true, link("maps://?q=example")},
		{"way-files", "a link to the files (they also open servers)", false, true, link("shareddocuments:///")},
		{"way-search", "a link to a search of the web", false, true, link("x-web-search://?example")},
		{"way-lower-edge", "a finger from the lower edge", true, false, func() { v.swipe(0.5, 0.995, 0.5, 0.4, 0) }},
		{"way-lower-edge-slow", "a slow finger from the lower edge (the other apps)", true, false, func() { v.swipe(0.5, 0.995, 0.5, 0.6, time.Second) }},
		{"way-upper-left", "a finger from the upper edge (messages of iOS)", true, false, func() { v.swipe(0.2, 0.002, 0.2, 0.6, 0) }},
		{"way-upper-right", "a finger from the upper right corner (switches of iOS)", true, false, func() { v.swipe(0.93, 0.002, 0.93, 0.6, 0) }},
	} {
		w := v.goes(way.shot, way.do)
		answers[way.name] = w
		if os.Getenv("TRY") == "start" && i > 5 {
			break
		}
		_, err := v.places()
		right, what := err == nil, "he stays in the app"
		switch {
		case w.Away && !w.Sign:
			right, what = false, "SOMETHING ELSE IS OPEN"
		case w.Away && w.Back == 0:
			right, what = false, "he sees the sign, and the app does not come back"
		case w.New:
			right, what = false, "he sees the sign, and the app begins anew"
		case w.Away:
			right, what = right && !way.stays, fmt.Sprintf("he sees the sign, and the app again after %.1f s", w.Back/1000)
		case !way.stays && !way.either:
			right, what = false, "nothing opens, and nothing says so"
		}
		if err != nil {
			what += "; after that " + err.Error()
		}
		v.verdict(right, "%s: %s (picture %s)", way.name, what, w.Shot)
		if !right {
			wrong = errors.Join(wrong, fmt.Errorf("%s: %s", way.name, what))
			if err := v.fresh(); err != nil {
				return answers, errors.Join(wrong, err)
			}
		}
	}

	return answers, wrong
}

// sheets are shown by iOS inside of the app. Some taps in each: a button may lead out. The places are those of iOS 26.5 on an
// iPhone 17. In another iOS they are elsewhere: then a tap changes nothing, and that is no proof. The pictures have to be
// looked at all the same. SHEETS names the ones to try, "page share:4,5" only
// these taps of the second; without it all.
func (v *visitor) sheets() (any, error) {
	answers := map[string]any{}
	var wrong error
	only := map[string]string{}
	for _, one := range strings.Fields(os.Getenv("SHEETS")) {
		way, taps, _ := strings.Cut(one, ":")
		only[way] = taps
	}
	for _, sheet := range []struct {
		way, name string
		before    func() // opens a menu in what is shown
		taps      [][2]float64
		mute      int         // this one shows nothing, and that is right: the program is covered, a simulator has no Mail
		hold      int         // this one is held until a menu comes: a tap there calls, and a simulator has no telephone
		after     func(i int) // answers what iOS asks then
	}{
		{"share", "the share sheet: a program, more, copy, the reading list twice", nil, [][2]float64{{0.17, 0.747}, {0.39, 0.747}, {0.17, 0.89}, {0.39, 0.89}, {0.39, 0.89}}, 1, 0, func(i int) {
			switch i {
			case 3:
				v.tap(cancel[0], cancel[1])
				time.Sleep(time.Second)
				v.shot("sheet-share-cancel")
			case 4:
				w := v.goes("sheet-share-add", func() { v.tap(add[0], add[1]) })
				answers["share, Add"] = w
				fmt.Fprintf(os.Stderr, "VERDICT: LOOK: the reading list, Add: he leaves the app: %v, to the sign: %v (picture sheet-share-add.png)\n", w.Away, w.Sign)
			}
		}},
		{"page", "Safari's page inside the app: open in Safari, share", nil, [][2]float64{{0.877, 0.94}, {0.61, 0.94}}, 0, 0, nil},
		{"open-file", "the choice of a file: all places, more", nil, [][2]float64{{0.713, 0.93}, {0.9, 0.125}}, 0, 0, nil},
		{"save-file", "Save to Files: more, back", nil, [][2]float64{{0.7, 0.125}, {0.095, 0.125}}, 0, 0, nil},
		{"photo", "the choice of a photo: learn more, a photo", nil, [][2]float64{{0.33, 0.318}, {0.5, 0.5}}, 0, 0, nil},
		{"contact", "the choice of a contact: a number that is held, a mail address, a place", func() {
			v.tap(0.5, 0.35)
			time.Sleep(1500 * time.Millisecond)
		}, [][2]float64{{0.15, 0.572}, {0.15, 0.728}, {0.15, 0.82}}, 2, 1, nil},
		{"colour", "the choice of a colour: from the screen, a colour", nil, [][2]float64{{0.075, 0.115}, {0.44, 0.705}}, 0, 0, func(i int) {
			if i == 0 {
				v.tap(0.5, 0.5) // the glass takes this colour and is gone
				time.Sleep(time.Second)
			}
		}},
		{"font", "the choice of a font", nil, [][2]float64{{0.5, 0.5}}, 0, 0, nil},
		{"look-up", "Look Up: the web, the dictionaries", nil, [][2]float64{{0.5, 0.529}, {0.5, 0.584}}, 0, 0, nil},
		{"print", "the print panel: the printers, share", nil, [][2]float64{{0.75, 0.2}, {0.765, 0.115}}, 0, 0, nil},
		{"sign-in", "a web page to sign in: share", func() {
			v.tap(0.68, 0.582)
			time.Sleep(3 * time.Second)
		}, [][2]float64{{0.747, 0.94}}, 0, 0, nil},
		{"words", "the menu of a text: Look Up, Translate, more", func() {
			v.tap(0.3, 0.3)
			time.Sleep(60 * time.Millisecond)
			v.tap(0.3, 0.3)
			time.Sleep(1500 * time.Millisecond)
		}, [][2]float64{{0.33, 0.36}, {0.56, 0.36}, {0.72, 0.36}}, 0, 0, func(i int) {
			if i == 1 {
				w := v.goes("sheet-words-continue", func() { v.tap(0.5, 0.83) })
				answers["words, Translate, Continue"] = w
				fmt.Fprintf(os.Stderr, "VERDICT: LOOK: Translate, Continue: he leaves the app: %v, to the sign: %v (picture sheet-words-continue.png)\n", w.Away, w.Sign)
			}
		}},
		{"web-link", "a long press on a link in a page: open, the reading list, share", func() {
			v.touch("down", 0, 0.25, 0.235)
			time.Sleep(1300 * time.Millisecond)
			v.touch("up", 0, 0.25, 0.235)
			time.Sleep(time.Second)
		}, [][2]float64{{0.3, 0.753}, {0.3, 0.801}, {0.3, 0.897}}, 0, 0, func(i int) {
			if i == 1 {
				v.tap(cancel[0], cancel[1])
				time.Sleep(time.Second)
			}
		}},
	} {
		wanted, named := only[sheet.way]
		if len(only) > 0 && !named {
			continue
		}
		shown, tried, other, nothing, untried := true, 0, 0, 0, 0
		for i, tap := range sheet.taps {
			if wanted != "" && !slices.Contains(strings.Split(wanted, ","), strconv.Itoa(i+1)) {
				continue
			}
			tried++
			if err := v.fresh(); err != nil {
				return answers, errors.Join(wrong, err)
			}
			shot := fmt.Sprintf("sheet-%s-%d", sheet.way, i+1)
			if !v.clear(shot + "-over") {
				untried++
				answers[fmt.Sprintf("%s, tap %d", sheet.way, i+1)] = "NOT TRIED: something lies over the app"
				v.verdict(false, "NOT TRIED: tap %d of %s: something lies over the app", i+1, sheet.name)
				continue
			}
			at := time.Now()
			v.ask(sheet.way)
			_, there := v.hears(at, "sheet", 10*time.Second)
			shown = shown && there
			time.Sleep(3 * time.Second)
			if sheet.before != nil {
				sheet.before()
			}
			v.shot(shot + "-before")
			w := v.goes(shot, func() {
				v.touch("down", 0, tap[0], tap[1])
				if i+1 == sheet.hold {
					time.Sleep(1300 * time.Millisecond)
				}
				time.Sleep(60 * time.Millisecond)
				v.touch("up", 0, tap[0], tap[1])
			})
			answers[fmt.Sprintf("%s, tap %d", sheet.way, i+1)] = w
			if w.Away && !w.Sign {
				other++
			}
			if !w.Away && i+1 != sheet.mute && v.same(shot+"-before", shot) {
				nothing++
			}
			if sheet.after != nil {
				sheet.after(i)
			}
			fmt.Fprintf(os.Stderr, "try: tap %s:%d is done\n", sheet.way, i+1)
		}
		what := fmt.Sprintf("%s: shown: %v, %d taps in it, NOT TRIED: %d, another program after %d of them, nothing changed after %d (LOOK: pictures sheet-%s*.png)", sheet.name, shown, tried, untried, other, nothing, sheet.way)
		right := shown && untried == 0 && other == 0 && nothing == 0
		v.verdict(right, "%s", what)
		if !right {
			wrong = errors.Join(wrong, errors.New(what))
		}
	}
	return answers, wrong
}

// same: two pictures show the same below the status bar, whose clock goes on. One that is missing shows no change either.
func (v *visitor) same(one, other string) bool {
	var pictures [2]image.Image
	for i, name := range []string{one, other} {
		f, err := os.Open(filepath.Join(v.folder, name+".png"))
		if err != nil {
			return true
		}
		pictures[i], err = png.Decode(f)
		_ = f.Close()
		if err != nil {
			return true
		}
	}
	a, b := pictures[0], pictures[1]
	if a.Bounds() != b.Bounds() {
		return false
	}
	size, others := a.Bounds().Size(), 0
	for y := size.Y * 7 / 100; y < size.Y; y += 4 {
		for x := 0; x < size.X; x += 4 {
			if a.At(x, y) != b.At(x, y) {
				others++
			}
		}
	}
	return others < size.X*size.Y/16/1000
}

// hiddenLinks: an app can ask iOS to open each of the hidden programs that take links. Some are covered: he sees the sign. The
// others stay, and none of them may come. What iOS lays over the app he can take away.
func (v *visitor) hiddenLinks() (any, error) {
	raw, err := os.ReadFile(filepath.Join(v.reports, "closed.txt"))
	if err != nil {
		return nil, err
	}
	answers := map[string]string{}
	var wrong []string
	for _, link := range []string{"carplaysettings", "peopleMessage", "people", "tvremote"} {
		w := v.goes("covered-"+link, func() { v.ask(link + "://example") })
		answers[link] = fmt.Sprintf("the sign: %v, back after %.1f s", w.Sign, w.Back/1000)
		right := w.Away && w.Sign && w.Back > 0
		v.verdict(right, "the link %s of a hidden program: %s (picture %s)", link, answers[link], w.Shot)
		if !right {
			wrong = append(wrong, link)
			if err := v.fresh(); err != nil {
				return answers, err
			}
		}
	}
	tried, left, from := 0, 0, time.Now()
	var sheets []string
	for line := range strings.Lines(string(raw)) {
		id := strings.Fields(line + " .")[0]
		_, links, there := strings.Cut(line, ", links: ")
		if !there || !strings.Contains(line, " stays  ") {
			continue
		}
		links, _, _ = strings.Cut(links, "  ")
		for _, link := range strings.Fields(links) {
			if time.Since(from) > 4*time.Minute {
				left++
				continue
			}
			tried++
			at := time.Now()
			v.ask(link + "://example")
			var yes bool
			if e, ok := v.hears(at, "opened", 5*time.Second); !ok {
				answers[link] = "no answer"
			} else if _ = json.Unmarshal(e.V, &yes); !yes {
				answers[link] = "iOS refuses it"
				continue
			}
			_, away := v.hears(at, "away", 5*time.Second)
			time.Sleep(time.Second) // it moves
			shot := fmt.Sprintf("hidden-%d", tried)
			v.shot(shot)
			sheet, closed := false, false
			if !away {
				_, err := v.places()
				sheet = err != nil
				closed = sheet && v.closes(shot)
			}
			answers[link] = fmt.Sprintf("%s: another program: %v, something over the app: %v, gone with its X: %v, picture %s.png", id, away, sheet, closed, shot)
			if !away && !sheet {
				continue
			}
			if closed {
				sheets = append(sheets, link)
			} else {
				wrong = append(wrong, link+" ("+id+", "+shot+".png)")
			}
			if err := v.fresh(); err != nil {
				return answers, err
			}
		}
	}
	v.verdict(len(wrong) == 0, "links of the programs that stay: %d tried, %d not for want of time; a sheet over the app that goes with its X: %s; wrong: %s", tried, left, strings.Join(sheets, ", "), strings.Join(wrong, ", "))
	if len(wrong) > 0 {
		return answers, fmt.Errorf("links lead to a program that nobody has covered, or do not lead to the sign: %s", strings.Join(wrong, ", "))
	}
	return answers, nil
}

// closes touches the X of a sheet, where iOS 26 has it: above on the left, or on the right of a low one.
func (v *visitor) closes(shot string) bool {
	for _, x := range [][2]float64{{0.094, 0.115}, {0.905, 0.552}} {
		v.tap(x[0], x[1])
		time.Sleep(1500 * time.Millisecond)
		v.shot(shot + "-x")
		if _, err := v.places(); err == nil {
			return true
		}
	}
	return false
}

// homeScreen is the worst case: an app that goes to the home screen by itself. The first touch there leads back to the app.
func (v *visitor) homeScreen() (any, error) {
	answers := map[string]any{}
	var wrong error
	for i, touch := range []struct {
		name string
		do   func()
	}{
		{"Safari in the dock", func() { v.tap(dockSafari[0], dockSafari[1]) }},
		{"Messages in the dock", func() { v.tap(dockMessages[0], dockMessages[1]) }},
		{"Files", func() { v.tap(files[0], files[1]) }},
		{"the search", func() { v.tap(search[0], search[1]) }},
		{"the page on the left (widgets)", func() { v.swipe(0.1, 0.5, 0.9, 0.5, 0) }},
	} {
		at := time.Now()
		v.ask("home")
		if _, ok := v.hears(at, "away", 5*time.Second); !ok {
			return answers, errors.Join(wrong, errors.New("the app does not get to the home screen"))
		}
		time.Sleep(1500 * time.Millisecond)
		if i == 0 {
			v.shot("home")
		}
		at = time.Now()
		touch.do()
		time.Sleep(700 * time.Millisecond)
		v.shot(fmt.Sprintf("home-%d", i+1))
		front, back := v.hears(at, "front", 15*time.Second)
		time.Sleep(5 * time.Second) // when it opened the sign too, that is over now
		shot := fmt.Sprintf("home-%d-after", i+1)
		v.shot(shot)
		_, err := v.places()
		took := ms(front.time().Sub(at)) / 1000
		answers[touch.name] = map[string]any{"back": back, "after_s": took, "touches": fmt.Sprint(err)}
		v.verdict(back && err == nil, "the home screen, %s: back in the app: %v, after %.1f s, touches then: %v (pictures home-%d.png, %s.png)", touch.name, back, took, err, i+1, shot)
		if !back || err != nil {
			wrong = errors.Join(wrong, fmt.Errorf("%s: back: %v, %w", touch.name, back, err))
			if err := v.fresh(); err != nil {
				return answers, errors.Join(wrong, err)
			}
		}
	}
	return answers, wrong
}

// slowLine is a listener whose connections carry only so many bytes a second.
type slowLine struct {
	net.Listener
	rate *atomic.Int64
}

type slowConn struct {
	net.Conn
	rate *atomic.Int64
}

func (l slowLine) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	return slowConn{c, l.rate}, err
}

func (c slowConn) Read(b []byte) (int, error) {
	rate := c.rate.Load()
	if rate == 0 {
		return c.Conn.Read(b)
	}
	n, err := c.Conn.Read(b[:min(len(b), 4<<10)])
	time.Sleep(time.Duration(n) * time.Second / time.Duration(rate))
	return n, err
}

// slowLine: the upload of the Mac's owner is slow, 280 kbit/s. After each ping the relay hears something, an answer or a picture
// (else it would take the device for lost, contract, "silence"), and when the line is quick again the visitor sees what is now.
func (v *visitor) slowLine() (any, error) {
	if err := v.scroll(); err != nil {
		return nil, err
	}
	v.rate.Store(35 << 10)
	from := time.Now()
	pings, lonely := 0, 0
	heard := func() int { v.mu.Lock(); defer v.mu.Unlock(); return len(v.pictures) + len(v.messages) }
	for time.Since(from) < 25*time.Second {
		v.send(`{"t":"keyframe"}`) // the largest pictures
		before := heard()
		ctx, stop := context.WithTimeout(context.Background(), 4*time.Second)
		pings++
		if err := v.conn.Ping(ctx); err != nil && heard() == before {
			lonely++
		}
		stop()
	}
	slow := v.flow(from, time.Now())
	v.rate.Store(0)
	time.Sleep(4 * time.Second)
	after := v.flow(time.Now().Add(-2*time.Second), time.Now())
	v.mu.Lock()
	lost := v.lost
	v.mu.Unlock()
	late := after["older_than_the_first_was_ms"].(spread)
	answer := map[string]any{"pings": pings, "nothing_heard_after": lonely, "slow": slow, "after_it": after}
	right := lost == nil && lonely == 0 && late.N > 0 && late.P50 <= 300
	v.verdict(right, "a line of 280 kbit/s for 25 s: %d pings, after %d of them the relay heard nothing for 4 s; %v pictures a second; the connection holds: %v; pictures %.0f ms old after it",
		pings, lonely, slow["a_second"], lost == nil, late.P50)
	if !right {
		return answer, fmt.Errorf("the slow line: %v", lost)
	}
	return answer, nil
}

// encoder: macOS ends the program that packs the pictures. The next pictures come from a new one.
func (v *visitor) encoder() (any, error) {
	if err := v.scroll(); err != nil {
		return nil, err
	}
	time.Sleep(time.Second)
	const name = "VTEncoderXPCService"
	before, _ := exec.Command("pgrep", "-x", name).Output()
	at := time.Now()
	out, err := exec.Command("sudo", "-n", "killall", "-KILL", name).CombinedOutput()
	if err != nil {
		v.verdict(false, "the encoder was not ended, so NOT TRIED: %v: %.200s", err, out)
		return nil, fmt.Errorf("the encoder was not ended: %.200s", out)
	}
	time.Sleep(8 * time.Second)
	now, _ := exec.Command("pgrep", "-x", name).Output()
	v.mu.Lock()
	key := v.first(at, func(p picture) bool { return p.key })
	v.mu.Unlock()
	during, after := v.flow(at, at.Add(4*time.Second)), v.flow(at.Add(5*time.Second), time.Now())
	answer := map[string]any{"processes_before": strings.Fields(string(before)), "processes_after": strings.Fields(string(now)), "first_4_s": during, "after_it": after}
	if key != nil {
		answer["key_frame_after_ms"] = ms(key.at.Sub(at))
	}
	right := key != nil && after["a_second"].(float64) >= 25
	v.verdict(right, "the encoder was ended while the page moved: a new key frame after %v ms, the longest gap %.0f ms, then %v pictures a second",
		answer["key_frame_after_ms"], during["gap_ms"].(spread).Max, after["a_second"])
	if !right {
		return answer, errors.New("the pictures do not go on after the encoder has ended")
	}
	return answer, nil
}

// tenMinutes is the rest of the longest demo: the page moves until then.
func (v *visitor) tenMinutes() (any, error) {
	v.mu.Lock()
	begin := v.pictures[0].at
	v.dark = true // the results have to come back from the Mac
	v.mu.Unlock()
	if err := v.scroll(); err != nil {
		return nil, err
	}
	time.Sleep(max(12*time.Second, time.Until(begin.Add(10*time.Minute))))
	answer := v.flow(time.Now().Add(-10*time.Second), time.Now())
	need := v.need()
	answer["memory_mb"] = need
	answer["seconds"] = math.Round(time.Since(begin).Seconds())
	right := answer["a_second"].(float64) >= 25
	for name, m := range need {
		right = right && (m.End < 1.5*m.Begin+30)
		v.verdict(m.End < 1.5*m.Begin+30, "memory of %s over %.0f s: %.0f MB at the begin, %.0f at most, %.0f at the end", name, answer["seconds"], m.Begin, m.Most, m.End)
	}
	v.verdict(answer["a_second"].(float64) >= 25, "after %.0f s it still sends %v pictures a second", answer["seconds"], answer["a_second"])
	if !right {
		return answer, errors.New("after ten minutes it is not as it was")
	}
	return answer, nil
}

// ours are the programs whose memory is of interest.
var ours = []string{"demo-device", "screen", "letters", "VTEncoderXPCService"}

// memory writes every five seconds what they need: seconds, then the megabytes of each.
func (v *visitor) memory() {
	f, err := os.Create(filepath.Join(v.folder, "memory.txt"))
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_, _ = fmt.Fprintln(f, "seconds", strings.Join(ours, " "))
	for {
		out, _ := exec.Command("ps", "-axo", "rss=,comm=").Output()
		sum := make([]float64, len(ours))
		for line := range strings.Lines(string(out)) {
			var kb float64
			words := strings.Fields(line)
			if len(words) < 2 {
				continue
			}
			_, _ = fmt.Sscan(words[0], &kb)
			if i := slices.Index(ours, filepath.Base(words[len(words)-1])); i >= 0 {
				sum[i] += kb / 1024
			}
		}
		_, _ = fmt.Fprintf(f, "%.0f %.1f\n", time.Since(v.from).Seconds(), sum)
		time.Sleep(5 * time.Second)
	}
}

type memory struct {
	Begin float64 `json:"begin"` // the middle of its first minute
	Most  float64 `json:"most"`
	End   float64 `json:"end"` // the middle of its last minute
}

func (v *visitor) need() map[string]memory {
	raw, _ := os.ReadFile(filepath.Join(v.folder, "memory.txt"))
	all := make([][]float64, len(ours))
	for line := range strings.Lines(string(raw)) {
		words := strings.Fields(strings.NewReplacer("[", "", "]", "").Replace(line))
		if len(words) != len(ours)+1 || words[0] == "seconds" {
			continue
		}
		for i, word := range words[1:] {
			var mb float64
			if _, err := fmt.Sscan(word, &mb); err == nil && mb > 0 {
				all[i] = append(all[i], mb)
			}
		}
	}
	need := map[string]memory{}
	for i, list := range all {
		if len(list) < 24 { // two minutes
			continue
		}
		need[ours[i]] = memory{of(slices.Clone(list[:12])).P50, slices.Max(list), of(slices.Clone(list[len(list)-12:])).P50}
	}
	return need
}
