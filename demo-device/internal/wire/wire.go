// Package wire has the messages of iogrid-demo.v1 as the device sends and gets them. The contract is
// docs/contracts/demo-v1. The relay has checked every message of the visitor before it arrives here.
package wire

import (
	"encoding/binary"
	"encoding/json"
	"time"
)

const (
	Protocol = "iogrid-demo.v1"
	// MaxPicture is the largest message with a picture that the relay takes.
	MaxPicture = 1 << 20
	// MaxMessage is the largest message that the relay sends to the device.
	MaxMessage = 4 << 10

	H264 = 1
	JPEG = 2

	header = 16
)

// Clock goes back to the relay, which sees by it that this side lives.
var Clock = []byte(`{"t":"clock"}`)

// Message is one from the visitor, or one from the relay itself: keyframe, gone, kept, clock, and what it says when the
// visitor's page is to try a direct way.
type Message struct {
	T     string   `json:"t"`
	Phase string   `json:"phase"` // touch: down, move, up
	X     float64  `json:"x"`
	Y     float64  `json:"y"`
	ID    int      `json:"id"`
	Text  string   `json:"text"`
	Key   string   `json:"key"`
	Name  string   `json:"name"` // button: home, back. zone: his time zone, never into a log
	To    string   `json:"to"`   // rotate: portrait, landscape
	Link  string   `json:"link"` // link: with the number ID. It can hold a secret: never into a log
	App   string   `json:"app"`  // start: the name of an app, with the number ID
	Of    []string `json:"of"`   // still: what is asked for, with the number ID
	Want  string   `json:"want"` // codec: h264, jpeg
	Kbps  int      `json:"kbps"`
	// N is the number of a thing that the visitor does (Order), 0 when the page gives none.
	N uint32 `json:"n"`
	// At is when it came to the relay, in ms since this side has connected. 0: a relay of before.
	At int64 `json:"at"`
	// Till is how long it is of use, zero: for ever.
	Till time.Time `json:"-"`

	// The direct way: direct, answer, candidate, way.
	Try         int      `json:"try"`
	GoesOn      int      `json:"goes_on"` // direct: with the connection that this try has made
	Stun        []string `json:"stun"`    // direct: host:port
	Ufrag       string   `json:"ufrag"`
	Pwd         string   `json:"pwd"`
	Fingerprint string   `json:"fingerprint"`
	IP          string   `json:"ip"`
	Port        int      `json:"port"`
	Way         string   `json:"way"` // direct, relay
}

func Read(raw []byte) (Message, error) {
	var m Message
	err := json.Unmarshal(raw, &m)
	return m, err
}

// Form is what a decoder has to know before the first picture.
type Form struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Codec  string `json:"codec"`
}

// Device is what does not change while it is there.
type Device struct {
	Name  string
	Scale float64 // how many points of the picture one point of the phone has
	// Direct: it can be reached directly, and the owner of the machine has nothing against it.
	Direct bool
	// Platform is Android or, without a word, an iPhone.
	Platform string
	// Buttons are the keys of the phone itself that its owner has: home, back. A phone that is locked to its app has no word for them.
	Buttons []string
	// Browser: a link may be the address of a web page. A phone that is locked to its app has no browser.
	Browser bool
	// Still is what it can say of its glass to a program (still.go). A phone that is locked to its app says nothing.
	Still []string
}

// Line is for the relay alone.
type Line struct {
	// Again is the SHA-256 (hex) of the key with which this program comes back when its line breaks.
	Again string
	// Number of this connection, from 1. The relay takes no older one after a newer one.
	Number int
}

const Android = "android"

// Hello comes first, and again when something of it has changed.
func Hello(f Form, d Device) []byte { return FirstHello(f, d, Line{}) }

// FirstHello begins a connection.
func FirstHello(f Form, d Device, l Line) []byte {
	return write(struct {
		T        string   `json:"t"`
		Width    int      `json:"width"`
		Height   int      `json:"height"`
		Scale    float64  `json:"scale"`
		Codec    string   `json:"codec"`
		Device   string   `json:"device"`
		Direct   bool     `json:"direct,omitempty"`
		Platform string   `json:"platform,omitempty"`
		Buttons  []string `json:"buttons,omitempty"`
		Browser  bool     `json:"browser,omitempty"`
		Still    []string `json:"still,omitempty"`
		Again    string   `json:"again,omitempty"`
		Line     int      `json:"line,omitempty"`
	}{"hello", f.Width, f.Height, d.Scale, f.Codec, d.Name, d.Direct, d.Platform, d.Buttons, d.Browser, d.Still, l.Again, l.Number})
}

func State(state string) []byte {
	return write(struct {
		T     string `json:"t"`
		State string `json:"state"`
	}{"state", state})
}

func Keyboard(shown bool) []byte {
	return write(struct {
		T     string `json:"t"`
		Shown bool   `json:"shown"`
	}{"keyboard", shown})
}

func write(m any) []byte {
	raw, err := json.Marshal(m)
	if err != nil {
		panic(err) // only strings, numbers and booleans
	}
	return raw
}

// Picture puts the header in front of the data.
func Picture(kind byte, key bool, number uint32, micros uint64, data []byte) []byte {
	b := make([]byte, header, header+len(data))
	b[0] = kind
	if key {
		b[1] = 1
	}
	binary.BigEndian.PutUint32(b[4:], number)
	binary.BigEndian.PutUint64(b[8:], micros)
	return append(b, data...)
}
