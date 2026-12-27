package wire

import "encoding/binary"

// What is on the glass now, for a program that uses the phone of its owner (docs/contracts/demo-v1).
const (
	OfPicture = "picture"
	OfTexts   = "texts"

	still = 3 // the first byte of the answer
)

// Text is one thing on the glass that has a text, or that can be pressed.
type Text struct {
	Text string `json:"text"`
	Kind string `json:"kind"` // text, button, field, checkbox, switch, choice, image
	// The middle and the size, as parts of the picture.
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`

	Press    bool   `json:"press,omitempty"`
	Focus    bool   `json:"focus,omitempty"`    // the cursor is in it
	Selected string `json:"selected,omitempty"` // the part of its text that is selected
	Covered  bool   `json:"covered,omitempty"`  // it could be pressed, but something else of the app lies over its middle
	On       *bool  `json:"on,omitempty"`       // only for what can be ticked
	Disabled bool   `json:"disabled,omitempty"` // it takes nothing at the moment
	Secret   bool   `json:"secret,omitempty"`   // a password field: nobody says what is in it
	Hint     string `json:"hint,omitempty"`     // what an empty field asks for
	Name     string `json:"name,omitempty"`     // the app's own name for something that has no text
}

// Seen is what the phone itself says of its glass, beside the picture.
type Seen struct {
	// Texts is there when they were asked for. Cut: there were more.
	Texts []Text `json:"texts,omitzero"`
	Cut   bool   `json:"cut,omitempty"`
	// Cursor says whether something takes what is typed now: a field has the cursor, or the keyboard is open. nil: nobody was asked.
	Cursor *bool `json:"cursor,omitempty"`
	// Keyboard is there while the one of glass is open.
	Keyboard *Place `json:"keyboard,omitempty"`
	// App is the name of the app in front, as Start takes it.
	App string `json:"app,omitempty"`
}

// Place is the middle and the size of something, as parts of the picture.
type Place struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// Still is the answer, but for its picture.
type Still struct {
	// Quiet: nothing has moved for a moment. false: it still did when the time for that was over.
	Quiet bool `json:"quiet"`
	// Picture is jpeg, when one follows, with its size.
	Picture string `json:"picture,omitempty"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
	Seen
	// Failed is what was asked for and cannot be said this time.
	Failed []string `json:"failed,omitempty"`
}

// Answer is the whole message, or nil when it is too large for the relay.
func Answer(id uint32, micros uint64, s Still, picture []byte) []byte {
	about := write(s)
	b := make([]byte, header+4, header+4+len(about)+len(picture))
	b[0] = still
	binary.BigEndian.PutUint32(b[4:], id)
	binary.BigEndian.PutUint64(b[8:], micros)
	binary.BigEndian.PutUint32(b[header:], uint32(len(about)))
	b = append(append(b, about...), picture...)
	if len(b) > MaxPicture {
		return nil
	}
	return b
}

// Started is the answer to the order for an app: Opened, NotThere or Failed.
func Started(id int, is string) []byte { return answered("start", id, is) }

// NotThere: the phone has no such app, or none that opens.
const NotThere = "not_there"
