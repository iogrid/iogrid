// Package wire reads the messages of iogrid-demo.v1 (docs/contracts/demo-v1) and writes
// them anew. Nothing that one side sent reaches the other as it came: a message is taken
// apart, checked, and put together again from the fields that the contract knows. So two
// readers of JSON cannot understand one message in two ways.
package wire

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Protocol is the WebSocket sub-protocol of both sockets.
const Protocol = "iogrid-demo.v1"

const (
	MaxShort   = 4 << 10 // bytes of a short message
	headerSize = 16
	MaxPicture = headerSize + 1<<20
	maxText    = 1000 // characters
	maxName    = 40
	maxSide    = 8192 // pixels of a picture
)

// Close codes besides those of RFC 6455.
const (
	CloseBroken   = 4400
	CloseUnknown  = 4401 // no such demo, or the wrong key
	CloseNoFirst  = 4408 // the first message did not come in time
	CloseReplaced = 4409 // the same demo is open somewhere else
)

// ErrBroken ends the connection. It says what was wrong, never what was sent.
var ErrBroken = errors.New("broken message")

// Kind is the field t of a short message.
type Kind string

const (
	Touch    Kind = "touch"
	Text     Kind = "text"
	Key      Kind = "key"
	Button   Kind = "button"
	Rotate   Kind = "rotate"
	Restart  Kind = "restart"
	Quality  Kind = "quality"
	Codec    Kind = "codec"
	KeyFrame Kind = "keyframe"
	// For the relay itself, like the first message of the visitor.
	Stay Kind = "stay" // he is still here
	Line Kind = "line" // does it still get through to us? The relay says the same back
	End  Kind = "end"

	// What a program needs of the phone of its owner, and no page asks (still.go).
	Still Kind = "still" // what is on the glass now
	Start Kind = "start" // an app

	Hello    Kind = "hello"
	State    Kind = "state"
	Keyboard Kind = "keyboard"

	// The direct way between the two (direct.go).
	Direct    Kind = "direct"    // the page wants to try it
	Offer     Kind = "offer"     // of the device
	Answer    Kind = "answer"    // of the page
	Candidate Kind = "candidate" // where one of them may be reached
	Way       Kind = "way"       // which way is in use
	Sent      Kind = "sent"      // what the device has sent directly; for the relay itself
	Ways      Kind = "ways"      // the relay to the page: may it try?
	Gone      Kind = "gone"      // the relay to the device: the visitor is not there

	// Kept is the word of the relay to the device: from now on it comes back with its second key.
	Kept Kind = "kept"
	// Clock is the relay's question whether the line lives, which the device sends back. As a message it proves more than the
	// answer to a ping: that one may come from a pod in between.
	Clock Kind = "clock"
)

// The two states that no device says: its line broke, and it is expected back. Away: that takes long.
const (
	Reconnecting = `{"t":"state","state":"reconnecting"}`
	Away         = `{"t":"state","state":"away"}`
)

// Short is a short message that may be passed on.
type Short struct {
	Kind Kind
	Out  []byte    // the new message; nil when it is for the relay alone
	At   time.Time // when it came, from a visitor

	ID     uint32 // of a Still: the number of the question
	Finger int    // of a Touch
	Phase  string // of a Touch
	JPEG   bool   // of a Hello: pictures are JPEG, else H.264
	Kbps   int    // of a Quality

	// Direct is, of a Hello, that the device can; of a Way, that it is the direct one.
	Direct          bool
	Try             int // of all about the direct way
	GoesOn          int // of a Direct and an Offer: the try that has made the connection which goes on, 0: a new one
	Pictures, Bytes int // of Sent

	// Again and Line are of a Hello, and for the relay alone: the SHA-256 (hex) of the key with
	// which this device comes back, and the number of its connection, from 1.
	Again string
	Line  int
	// Stills is, of a Hello, that this device answers a Still.
	Stills bool
}

type (
	touchOut struct {
		T     Kind    `json:"t"`
		Phase string  `json:"phase"`
		X     float64 `json:"x"`
		Y     float64 `json:"y"`
		ID    int     `json:"id"`
	}
	helloOut struct {
		T      Kind    `json:"t"`
		Width  int     `json:"width"`
		Height int     `json:"height"`
		Scale  float64 `json:"scale"`
		Codec  string  `json:"codec"`
		Device string  `json:"device"`
		// Platform is there only if the device has said it. Without it the phone is an iPhone.
		Platform string `json:"platform,omitempty"`
		// Buttons are the phone's own keys that its owner has. A phone that is locked to one app says nothing of them.
		Buttons []string `json:"buttons,omitempty"`
		// Browser: a link may be the address of a web page. Only the phone of its owner says it.
		Browser bool `json:"browser,omitempty"`
		// Still is what this phone can say of its glass. Only the phone of its owner says it.
		Still []string `json:"still,omitempty"`
	}
)

var (
	phases  = []string{"down", "move", "up"}
	buttons = []string{"home", "back"}
	keys    = []string{"enter", "delete", "tab", "escape", "arrow-up", "arrow-down", "arrow-left", "arrow-right", "clear"}
	turns   = []string{"portrait", "landscape"}
	phones  = []string{"ios", "android"}
	states  = []string{"booting", "installing", "launching", "running", "app_stopped"}
	isH264  = regexp.MustCompile(`^avc1\.[0-9A-Fa-f]{6}$`).MatchString
	isHash  = regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString
	jpegTag = "jpeg"
)

// FromVisitor reads a short message of the visitor. nil without an error means: drop it.
func FromVisitor(raw []byte) (*Short, error) {
	f, kind, err := open(raw)
	if err != nil {
		return nil, err
	}
	switch kind {
	case Still:
		return f.still()
	case Touch, Text, Key, Button, Rotate, Restart, Link, Start:
		m, err := f.does(kind)
		if err != nil || m == nil {
			return nil, err
		}
		return f.numbered(m)
	case Codec:
		return f.word(Codec, "want", []string{"h264", jpegTag})
	case KeyFrame, Stay, Line, End:
		return Simple(kind), nil
	case Quality:
		var kbps int
		if !f.get("kbps", &kbps) {
			return nil, ErrBroken
		}
		kbps = min(max(kbps, 200), 6000)
		return &Short{Kind: Quality, Out: Kbps(kbps), Kbps: kbps}, nil
	case Direct, Answer, Candidate, Way:
		return f.direct(kind)
	case Zone:
		return f.zone()
	}
	return nil, nil
}

// Kbps tells the device how much the pictures may have.
func Kbps(kbps int) []byte {
	return encode(struct {
		T    Kind `json:"t"`
		Kbps int  `json:"kbps"`
	}{Quality, kbps})
}

// Paces is the answer to a Line: the page still gets through, and this relay sees by itself how much its line carries.
var Paces = []byte(`{"t":"line","paces":true}`)

// does reads what the visitor does with the app.
func (f fields) does(kind Kind) (*Short, error) {
	switch kind {
	case Touch:
		m := touchOut{T: Touch}
		if !f.get("phase", &m.Phase) || !f.get("x", &m.X) || !f.get("y", &m.Y) || !f.get("id", &m.ID) ||
			!slices.Contains(phases, m.Phase) || m.ID < 0 || m.ID > 1 {
			return nil, ErrBroken
		}
		m.X, m.Y = part(m.X), part(m.Y)
		return &Short{Kind: Touch, Out: encode(m), Finger: m.ID, Phase: m.Phase}, nil
	case Text:
		var text string
		if !f.get("text", &text) {
			return nil, ErrBroken
		}
		if text = printable(text, maxText, "\n\t"); text == "" {
			return nil, nil
		}
		return &Short{Kind: Text, Out: encode(struct {
			T    Kind   `json:"t"`
			Text string `json:"text"`
		}{Text, text})}, nil
	case Key:
		return f.word(Key, "key", keys)
	case Button:
		return f.word(Button, "name", buttons)
	case Rotate:
		return f.word(Rotate, "to", turns)
	case Link:
		return f.link()
	case Start:
		return f.start()
	}
	return Simple(kind), nil
}

// numbered keeps the number that the page gives to what the visitor does while a direct way is tried
// or in use: it goes over both ways then, and the device does each once.
func (f fields) numbered(m *Short) (*Short, error) {
	if f["n"] == nil {
		return m, nil
	}
	var n uint32
	if !f.get("n", &n) || n == 0 {
		return nil, ErrBroken
	}
	m.Out = append(bytes.TrimSuffix(m.Out, []byte("}")), `,"n":`+strconv.FormatUint(uint64(n), 10)+`}`...)
	return m, nil
}

// FromDevice reads a short message of the device. nil without an error means: drop it.
func FromDevice(raw []byte) (*Short, error) {
	f, kind, err := open(raw)
	if err != nil {
		return nil, err
	}
	switch kind {
	case Hello:
		m := helloOut{T: Hello}
		if !f.get("width", &m.Width) || !f.get("height", &m.Height) || !f.get("scale", &m.Scale) || !f.get("codec", &m.Codec) || !f.get("device", &m.Device) ||
			min(m.Width, m.Height) < 1 || max(m.Width, m.Height) > maxSide || m.Scale < 0.1 || m.Scale > 10 || m.Codec != jpegTag && !isH264(m.Codec) {
			return nil, ErrBroken
		}
		if f["platform"] != nil && (!f.get("platform", &m.Platform) || !slices.Contains(phones, m.Platform)) {
			return nil, ErrBroken
		}
		if f["buttons"] != nil && !f.get("buttons", &m.Buttons) {
			return nil, ErrBroken
		}
		// One that this relay does not know yet is no fault of the device.
		m.Buttons = slices.DeleteFunc(m.Buttons, func(one string) bool { return !slices.Contains(buttons, one) })
		if len(m.Buttons) > len(buttons) {
			return nil, ErrBroken
		}
		if f["browser"] != nil && !f.get("browser", &m.Browser) {
			return nil, ErrBroken
		}
		if f["still"] != nil && !f.get("still", &m.Still) {
			return nil, ErrBroken
		}
		m.Still = slices.DeleteFunc(m.Still, func(one string) bool { return !slices.Contains(stills, one) })
		if len(m.Still) > len(stills) {
			return nil, ErrBroken
		}
		m.Device = printable(m.Device, maxName, "")
		var direct bool
		if f["direct"] != nil && !f.get("direct", &direct) {
			return nil, ErrBroken
		}
		hello := &Short{Kind: Hello, Out: encode(m), JPEG: m.Codec == jpegTag, Direct: direct, Stills: len(m.Still) > 0}
		if f["again"] != nil && (!f.get("again", &hello.Again) || !isHash(hello.Again) || !f.get("line", &hello.Line) || hello.Line < 1) {
			return nil, ErrBroken
		}
		return hello, nil
	case State:
		return f.word(State, "state", states)
	case Keyboard:
		var shown bool
		if !f.get("shown", &shown) {
			return nil, ErrBroken
		}
		return &Short{Kind: Keyboard, Out: encode(struct {
			T     Kind `json:"t"`
			Shown bool `json:"shown"`
		}{Keyboard, shown})}, nil
	case Link:
		return f.linked()
	case Start:
		return f.started()
	case Offer, Candidate, Way, Sent:
		return f.direct(kind)
	}
	return nil, nil
}

// Simple is a message that has nothing but its kind.
func Simple(k Kind) *Short {
	return &Short{Kind: k, Out: []byte(`{"t":"` + string(k) + `"}`)}
}

// At puts in front of a message to the device when it came: in milliseconds since the device has connected.
func At(out []byte, ms int64) []byte {
	return append([]byte(`{"at":`+strconv.FormatInt(ms, 10)+`,`), out[1:]...)
}

// Up lifts a finger.
func Up(finger int, x, y float64) []byte { return encode(touchOut{Touch, "up", x, y, finger}) }

// Place is where the touch m was.
func Place(m *Short) (x, y float64) {
	var t touchOut
	_ = json.Unmarshal(m.Out, &t)
	return t.X, t.Y
}

// ViewerKey reads the first message of the visitor.
func ViewerKey(raw []byte) (string, error) {
	f, kind, err := open(raw)
	var key string
	if err != nil || kind != "view" || !f.get("key", &key) || len(key) > 200 {
		return "", ErrBroken
	}
	return key, nil
}

// Picture is a binary message of the device.
type Picture struct {
	Out  []byte
	Key  bool // can be shown without the ones before it
	JPEG bool
	// Still is the number of the question that this one answers. 0: it belongs to the film.
	Still uint32
}

// ReadPicture checks a binary message and clears what the contract leaves free. It keeps
// raw. nil without an error means: drop it.
func ReadPicture(raw []byte) (*Picture, error) {
	if len(raw) <= headerSize || len(raw) > MaxPicture {
		return nil, ErrBroken
	}
	kind := raw[0]
	if kind == kindStill {
		return readStill(raw)
	}
	if kind != 1 && kind != 2 {
		return nil, nil
	}
	raw[1] &= 1
	binary.BigEndian.PutUint16(raw[2:], 0)
	return &Picture{Out: raw, Key: raw[1] == 1 || kind == 2, JPEG: kind == 2}, nil
}

// fields are the ones of one JSON object.
type fields map[string]json.RawMessage

// open takes a message apart. It must be one object, with every name once: readers differ
// in which of two they take.
func open(raw []byte) (fields, Kind, error) {
	if len(raw) > MaxShort {
		return nil, "", ErrBroken
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, "", ErrBroken
	}
	f := fields{}
	for d.More() {
		t, err := d.Token()
		name, ok := t.(string)
		if err != nil || !ok || f[name] != nil {
			return nil, "", ErrBroken
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return nil, "", ErrBroken
		}
		f[name] = value
	}
	if _, err := d.Token(); err != nil {
		return nil, "", ErrBroken
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, "", ErrBroken
	}
	var kind Kind
	if !f.get("t", &kind) {
		return nil, "", ErrBroken
	}
	return f, kind, nil
}

func (f fields) get(name string, into any) bool {
	raw := f[name]
	return raw != nil && string(raw) != "null" && json.Unmarshal(raw, into) == nil
}

// word reads a message whose one field has a word of a list. Another word is dropped.
func (f fields) word(kind Kind, name string, list []string) (*Short, error) {
	var word string
	if !f.get(name, &word) {
		return nil, ErrBroken
	}
	if !slices.Contains(list, word) {
		return nil, nil
	}
	return &Short{Kind: kind, Out: []byte(`{"t":"` + string(kind) + `","` + name + `":"` + word + `"}`)}, nil
}

func part(v float64) float64 { return math.Round(min(max(v, 0), 1)*1e5) / 1e5 }

// printable takes the control characters out of a text, but for those in keep.
func printable(s string, most int, keep string) string {
	n := 0
	return strings.Map(func(r rune) rune {
		if n == most || !strings.ContainsRune(keep, r) && (unicode.IsControl(r) || r == '\u2028' || r == '\u2029') {
			return -1
		}
		n++
		return r
	}, s)
}

func encode(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		panic(err) // the types above cannot fail
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}
