package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

// The way to an open phone is the one of our website: docs/contracts/demo-v1. The film comes over it as well, and is thrown away here.

const (
	phoneProtocol = "iogrid-demo.v1"
	stillAnswer   = 3 // the first byte of an answer about the screen
)

// How long the phone may take, and not more. A picture of an iPhone takes the longest.
var (
	readyIn  = 30 * time.Second // others in tests
	answerIn = 40 * time.Second
)

// heardOf is a message of the relay or of the phone. A field that is not known here does nothing.
type heardOf struct {
	T     string `json:"t"`
	State string `json:"state"`

	Place        int    `json:"place"` // of "demo"
	Reason       string `json:"reason"`
	BuildsBefore int    `json:"builds_before"`
	Machine      bool   `json:"machine"`
	Platform     string `json:"platform"`
	NoneCan      bool   `json:"none_can"` // no connected machine can open it. CouldRun says what kind could
	CouldRun     string `json:"could_run"`
	Seconds      int    `json:"seconds"` // of "warning"

	Still   []string `json:"still"` // of "hello"
	Buttons []string `json:"buttons"`

	ID uint32 `json:"id"` // of an answer
	Is string `json:"is"`

	film  bool
	about *screen
	err   error // the last one: the line has ended
}

// phoneLine is a connection with an open phone.
type phoneLine struct {
	pass    *pass
	say     func(string, ...any)
	conn    *websocket.Conn
	heard   chan heardOf
	stop    context.CancelFunc
	still3  []string // what it says about its screen
	buttons []string
	greeted bool // it has said that
	runs    bool
	broken  bool // the relay does not reach the phone
	told    string
}

func (l *phoneLine) can(what string) bool { return slices.Contains(l.still3, what) }

func (l *phoneLine) close() {
	l.stop()
	_ = l.conn.CloseNow()
}

// errAgain: another try may bring the phone.
type errAgain struct{ error }

func (e errAgain) Unwrap() error { return e.error }

// line connects with the opening of a pass.
func (p *phoneTool) line(ctx context.Context, is *pass) (*phoneLine, error) {
	dial, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	conn, answer, err := websocket.Dial(dial, "ws"+strings.TrimPrefix(is.Service, "http")+"/v1/demos/"+is.Demo+"/view", &websocket.DialOptions{
		HTTPClient: p.c.http, Subprotocols: []string{phoneProtocol}, HTTPHeader: http.Header{"User-Agent": {"iogrid-cli/" + version}}})
	if err != nil {
		if answer != nil && answer.StatusCode == http.StatusGone {
			return nil, p.over(is, "")
		}
		return nil, errAgain{fmt.Errorf("no connection to the phone: %w", err)}
	}
	conn.SetReadLimit(2 << 20)
	key, err := json.Marshal(map[string]string{"t": "view", "key": is.Key})
	if err == nil {
		err = conn.Write(dial, websocket.MessageText, key)
	}
	if err != nil {
		_ = conn.CloseNow()
		return nil, errAgain{fmt.Errorf("no connection to the phone: %w", err)}
	}
	reading, stop := context.WithCancel(ctx)
	l := &phoneLine{pass: is, say: p.say, conn: conn, heard: make(chan heardOf, 100), stop: stop}
	go l.reads(reading)
	return l, nil
}

func (l *phoneLine) reads(ctx context.Context) {
	defer close(l.heard)
	film := false
	for {
		var m heardOf
		kind, raw, err := l.conn.Read(ctx)
		switch {
		case err != nil:
			m.err = err
		case kind == websocket.MessageBinary && len(raw) > 0 && raw[0] == stillAnswer:
			if m.ID, m.about = aboutScreen(raw); m.about == nil {
				continue
			}
		case kind == websocket.MessageBinary:
			if film { // only the first picture says something
				continue
			}
			film, m.film = true, true
		case json.Unmarshal(raw, &m) != nil:
			continue
		}
		select {
		case l.heard <- m:
		case <-ctx.Done():
			return
		}
		if m.err != nil {
			return
		}
	}
}

// aboutScreen reads an answer: 4 bytes that say what it is, its number, the time, the length of a JSON, that, and the picture.
func aboutScreen(raw []byte) (uint32, *screen) {
	if len(raw) < 20 {
		return 0, nil
	}
	n := int64(binary.BigEndian.Uint32(raw[16:]))
	var s screen
	if n > int64(len(raw)-20) || json.Unmarshal(raw[20:20+n], &s) != nil {
		return 0, nil
	}
	if s.Picture == "jpeg" && int64(len(raw)) > 20+n {
		s.data = raw[20+n:]
	}
	return binary.BigEndian.Uint32(raw[4:]), &s
}

// next is the next message, after it has changed what is known of the phone.
func (l *phoneLine) next(ctx context.Context) (m heardOf, err error) {
	select {
	case <-ctx.Done():
		return m, ctx.Err()
	case m, is := <-l.heard:
		switch {
		case !is:
			return m, errors.New("the connection has ended")
		case m.err != nil:
			return m, m.err
		}
		switch m.T {
		case "hello":
			l.still3, l.buttons, l.greeted = m.Still, m.Buttons, true
		case "state":
			switch m.State {
			case "running", "app_stopped":
				l.runs, l.broken = true, false
			case "reconnecting", "away":
				l.broken = true
			default:
				l.runs, l.broken = false, false
			}
		case "warning":
			switch m.Reason {
			case "no_credit":
				l.says("the credit is nearly used up: the phone pauses itself in about %d seconds", m.Seconds)
			case "moving":
				l.says("the machine of the phone is needed: the phone pauses itself in about %d seconds. \"iogrid phone open\" then opens it on another one", m.Seconds)
			}
		}
		return m, nil
	}
}

// says something once, until there is something else to say.
func (l *phoneLine) says(format string, args ...any) {
	if text := fmt.Sprintf(format, args...); text != l.told {
		l.told = text
		l.say("%s", text)
	}
}

// Why an opening is over, when somebody can do something with that.
var overBecause = map[string]string{
	"idle":           "no command came for as long as --idle says, so the phone has paused itself. Its apps and their files stay, open apps are closed",
	"paused":         "the phone was paused. Its apps and their files stay, open apps are closed",
	"no_credit":      "the credit of the workspace is used up, so the phone is paused. Its apps and their files stay. Add credit first, and then",
	"no_room":        "the files of the workspace take up all of its room. Delete some builds first, and then",
	"start_failed":   "the phone did not start",
	"no_machine":     "no machine was free for the phone",
	"device_lost":    "the machine of the phone is gone. The phone goes on from its last save",
	"interrupted":    "the machine of the phone is gone. The phone goes on from its last save",
	"moving":         "the machine of the phone is needed, so it is paused. Its apps and their files stay, open apps are closed",
	"app_gone":       "the file of an app of this phone is not there any more: \"iogrid phone bring\" sends it again, and then",
	"left":           "nobody waited for the phone any more",
	"ended_by_maker": "somebody has ended the phone",
	"link_ended":     "the phone is deleted, or its rights have ended",
	"switched_off":   "phones are switched off for all at the moment. Later",
}

// over is for a pass that is worth nothing any more.
func (p *phoneTool) over(is *pass, reason string) error {
	p.forgets(is.Phone)
	why := overBecause[reason]
	if why == "" {
		why = "the phone is not open any more"
	}
	switch reason {
	case "no_credit", "no_room", "switched_off": // to open it again is not enough
		return refuse(exitRefused, "%s: \"iogrid phone open %s\" opens it", why, is.Phone)
	}
	return notOpen(is.Phone, why)
}

// ended says what the end of a line means.
func (p *phoneTool) ended(is *pass, err error) error {
	switch websocket.CloseStatus(err) {
	case websocket.StatusNormalClosure, 4401:
		return p.over(is, "")
	case 4409:
		return refuse(exitPhone, "somebody else uses this phone now, on the website or with this tool: look at it again before you go on")
	}
	return errAgain{err}
}

// ready waits until the phone can be used. film: until it shows something, too. said hears each message that comes until then.
func (p *phoneTool) ready(ctx context.Context, l *phoneLine, film bool, said func(heardOf)) error {
	for !l.greeted || !l.runs || l.broken || film {
		m, err := l.next(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return p.ended(l.pass, err)
		}
		if m.T == "demo" && m.State == "ended" {
			return p.over(l.pass, m.Reason)
		}
		film = film && !m.film
		said(m)
	}
	return nil
}

// comesBack connects with a phone that is open. Nothing has been done yet, so a line that ends here is only tried again.
func (p *phoneTool) comesBack(ctx context.Context, is *pass) (*phoneLine, error) {
	starts := false
	for try := 1; ; try++ {
		l, err := p.line(ctx, is)
		if err == nil {
			none := ""
			soon, cancel := context.WithTimeout(ctx, readyIn)
			err = p.ready(soon, l, false, func(m heardOf) {
				starts = starts || m.T == "demo" && (m.State == "waiting" || m.State == "starting")
				if m.T == "demo" && m.NoneCan { // nobody knows when, so it does not wait for it
					none = noneCan(hostOf(m.Platform), "open the phone", m.CouldRun)
					cancel()
				}
			})
			cancel()
			if err != nil && none != "" && ctx.Err() == nil {
				l.close()
				return nil, notOpen(is.Phone, none+". It opens by itself when one is there, and this waits for it")
			}
			if err == nil {
				if !l.can("picture") {
					l.close()
					return nil, refuse(exitPhone, "this phone was opened before the last update: \"iogrid phone pause %s\", and open it again", is.Phone)
				}
				return l, nil
			}
			broken := l.broken
			l.close()
			if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
				if starts {
					return nil, notOpen(is.Phone, "the phone still starts, and this waits for it")
				}
				if broken {
					return nil, errors.New("the line to the phone is broken at the moment. Nothing is lost: try it again in a minute")
				}
				return nil, fmt.Errorf("the phone does not say that it is ready, after %s", readyIn)
			}
		}
		if !errors.As(err, &errAgain{}) || ctx.Err() != nil || try == 3 {
			return nil, err
		}
		wait(ctx, time.Duration(try)*p.pause)
	}
}

// opened waits, however long it takes, until a phone that was just opened shows something, and says how far it is.
func (p *phoneTool) opened(ctx context.Context, is *pass) (*phoneLine, error) {
	told := ""
	for try := 1; ; {
		l, err := p.line(ctx, is)
		if err == nil {
			l.told = told
			err = p.ready(ctx, l, true, func(m heardOf) {
				try = 1
				switch {
				case m.T == "demo" && m.State == "waiting" && m.NoneCan:
					l.says("%s. It opens by itself when one is there, and costs nothing until then", noneCan(hostOf(m.Platform), "open the phone", m.CouldRun))
				case m.T == "demo" && m.State == "waiting" && m.Machine:
					l.says("it is this phone's turn, and it waits for a machine")
				case m.T == "demo" && m.State == "waiting" && m.Place > 0:
					l.says("the phone waits in the line, place %d", m.Place)
				case m.T == "demo" && m.State == "starting":
					l.says("a machine starts the phone")
				case m.T == "state":
					if now := map[string]string{"booting": "the phone starts", "installing": "its apps come onto it"}[m.State]; now != "" {
						l.says("%s", now)
					}
				}
			})
			if err == nil {
				return l, nil
			}
			told = l.told
			l.close()
		}
		if !errors.As(err, &errAgain{}) || ctx.Err() != nil || try == 10 {
			return nil, err
		}
		wait(ctx, time.Duration(min(try, 5))*p.pause)
		try++
	}
}

func (l *phoneLine) send(ctx context.Context, m map[string]any) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return l.conn.Write(ctx, websocket.MessageText, raw)
}

const lookFirst = "look at the screen before you do it again"

func lineEnded(err error) error {
	return fmt.Errorf("the line to the phone has ended: %s (%w)", lookFirst, err)
}

// answer waits for one. Something was done already by then, so nothing is tried again here: whoever looks first sees whether it was done.
func (p *phoneLine) answer(ctx context.Context, is func(heardOf) bool) (heardOf, error) {
	soon, cancel := context.WithTimeout(ctx, answerIn)
	defer cancel()
	for {
		m, err := p.next(soon)
		switch {
		case err != nil && ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded):
			return m, fmt.Errorf("the phone does not answer: %s", lookFirst)
		case err != nil && websocket.CloseStatus(err) == 4409:
			return m, refuse(exitPhone, "somebody else uses this phone now, on the website or with this tool: %s", lookFirst)
		case err != nil:
			return m, lineEnded(err)
		case p.broken:
			return m, fmt.Errorf("the line to the phone is broken at the moment: %s", lookFirst)
		case m.T == "demo" && m.State == "ended":
			return m, notOpen(p.pass.Phone, overBecause[m.Reason])
		case is(m):
			return m, nil
		}
	}
}

// still asks what is on the screen when it is quiet. The phone answers when all is done that was sent before.
func (l *phoneLine) still(ctx context.Context, of ...string) (*screen, error) {
	of = slices.DeleteFunc(slices.Clone(of), func(one string) bool { return !l.can(one) })
	id := rand.Uint32N(1<<31-1) + 1
	if err := l.send(ctx, map[string]any{"t": "still", "id": id, "of": append([]string{}, of...)}); err != nil {
		return nil, lineEnded(err)
	}
	m, err := l.answer(ctx, func(m heardOf) bool { return m.about != nil && m.ID == id })
	if err != nil {
		return nil, err
	}
	return m.about, nil
}

// finger goes down at the first place, over the others, and up at the last one.
func (l *phoneLine) finger(ctx context.Context, hold time.Duration, places ...[2]float64) error {
	const step = 16 * time.Millisecond
	touch := func(phase string, at [2]float64) error {
		return l.send(ctx, map[string]any{"t": "touch", "phase": phase, "x": at[0], "y": at[1], "id": 0})
	}
	at := places[0]
	err := touch("down", at)
	wait(ctx, hold)
	for _, to := range places[1:] {
		const steps = 20
		for i := 1; i <= steps && err == nil; i++ {
			wait(ctx, step)
			part := float64(i) / steps
			err = touch("move", [2]float64{at[0] + (to[0]-at[0])*part, at[1] + (to[1]-at[1])*part})
		}
		at = to
		wait(ctx, 120*time.Millisecond) // a finger that rests throws nothing: the page has moved by as much as the finger
	}
	return errors.Join(err, touch("up", at))
}

// byKeys is how much of a text an Android phone types with keys. A longer one, and one with a letter for which an American keyboard has no key, it
// pastes, because that is quick and stays together. But only a text field takes that: a terminal is none, and Android tells nobody that it threw the text away.
const byKeys = 200

// hasKey says whether Android has a key for a letter.
func hasKey(r rune) bool { return r < 0x7f }

// keys types a text into something that is no text field: all of it with keys but the letters that have none. It waits for each piece, because Android throws
// a key away that has waited for ten seconds. front is the app that it is for: when something else has come by then, as a question of Android, the rest is
// not typed.
func (l *phoneLine) keys(ctx context.Context, text, front string, anyway bool) error {
	all := []rune(text)
	for from := 0; from < len(all); {
		to := from + 1
		for to < len(all) && to-from < byKeys && hasKey(all[to]) == hasKey(all[from]) {
			to++
		}
		err := l.send(ctx, map[string]any{"t": "text", "text": string(all[from:to])})
		if err != nil {
			err = lineEnded(err)
		} else if to < len(all) {
			var now *screen
			now, err = l.still(ctx, "texts")
			switch {
			case err != nil || now.failed("texts"):
			case front != "" && now.App != "" && now.App != front, !anyway && !now.takes():
				err = refuse(exitPhone, "something else is on the screen now, so the rest was not typed: %s", lookFirst)
			default:
				front = cmp.Or(front, now.App)
			}
		}
		if err != nil {
			said := fmt.Sprintf("%d of %d characters were typed, and the last of them perhaps not: %v", to, len(all), err)
			var no *phoneError
			if errors.As(err, &no) {
				return refuse(no.code, "%s", said)
			}
			return errors.New(said)
		}
		from = to
	}
	return nil
}

// types sends a text in pieces that fit into a message of 4 KiB.
func (l *phoneLine) types(ctx context.Context, text string) error {
	for text != "" {
		n := 0
		for range 500 {
			_, size := utf8.DecodeRuneInString(text[n:])
			n += size
		}
		if err := l.send(ctx, map[string]any{"t": "text", "text": text[:n]}); err != nil {
			return err
		}
		text = text[n:]
	}
	return nil
}

var phoneKeys = []string{"back", "home", "enter", "delete", "tab", "escape", "arrow-up", "arrow-down", "arrow-left", "arrow-right", "clear"}

func isPhoneKey(name string) bool { return slices.Contains(phoneKeys, name) }

func (l *phoneLine) key(ctx context.Context, name string) error {
	if name != "back" && name != "home" {
		return l.send(ctx, map[string]any{"t": "key", "key": name})
	}
	if !slices.Contains(l.buttons, name) {
		return refuse(exitPhone, "this phone has no button %s: on an iPhone the way back is in the app, or a swipe from the left edge (\"iogrid phone swipe PHONE 0.01 0.5 0.7 0.5\")", name)
	}
	return l.send(ctx, map[string]any{"t": "button", "name": name})
}

// isPhoneLink reports whether the relay takes it.
func isPhoneLink(link string) bool {
	return len(link) <= 2048 && strings.Contains(link, ":") && !strings.ContainsFunc(link, func(r rune) bool { return r <= ' ' || r > '~' })
}

func (l *phoneLine) link(ctx context.Context, link string) error {
	switch is, err := l.asks(ctx, "link", map[string]any{"link": link}); {
	case err != nil:
		return err
	case is == "opened":
		return nil
	case is == "not_of_this_app":
		return refuse(exitPhone, "no app on the phone opens such a link")
	}
	return refuse(exitPhone, "the phone could not open the link: look at its screen")
}

// isPhoneApp reports whether it can be the package name of an app, or its bundle identifier. The relay drops everything else.
var isPhoneApp = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._-]{0,199}$`).MatchString

// start opens an app by that name. false: the phone does not have it.
func (l *phoneLine) start(ctx context.Context, app string) (bool, error) {
	switch is, err := l.asks(ctx, "start", map[string]any{"app": app}); {
	case err != nil:
		return false, err
	case is == "opened":
		return true, nil
	case is == "not_there":
		return false, nil
	}
	return false, refuse(exitPhone, "the app does not open: look at the screen of the phone")
}

// asks for something that the phone answers with a word.
func (l *phoneLine) asks(ctx context.Context, what string, m map[string]any) (string, error) {
	id := rand.Uint32N(1<<31-1) + 1
	m["t"], m["id"] = what, id
	if err := l.send(ctx, m); err != nil {
		return "", lineEnded(err)
	}
	answer, err := l.answer(ctx, func(m heardOf) bool { return m.T == what && m.ID == id })
	return answer.Is, err
}

// once sends one request, with in as JSON (nil: no body), and reads the answer into out.
func (c *buildClient) once(ctx context.Context, method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.answered(req, out)
}

func (c *buildClient) answered(req *http.Request, out any) error {
	resp, err := c.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out)
}

// put sends a file for which the service has given a permit. That counts, so the API key stays here.
func (c *buildClient) put(ctx context.Context, path, permit, file string, size int64, out any) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	ctx, alive, stop := c.watch(ctx)
	defer stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.base+path, aliveReader{f, alive})
	if err != nil {
		return err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Expect", "100-continue") // so a refusal comes before all of it has been sent
	with := *c
	with.apiKey = permit
	if err := with.answered(req, out); err != nil {
		return errors.Join(err, context.Cause(ctx))
	}
	return nil
}
