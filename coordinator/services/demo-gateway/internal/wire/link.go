package wire

import "strings"

// Link is a link that the visitor opens in the app, and the answer of the device to it. The link can hold a secret, so it stands
// in no log and no error, here as little as anywhere else in this package.
const Link Kind = "link"

const (
	maxLink = 2048 // characters
	// What a link may take in a message. The relay adds a number and a time to it, and the device takes MaxShort.
	maxLinkOut = MaxShort - 100
)

// What a device says to a link.
var linked = []string{"opened", "not_of_this_app", "failed"}

// link reads one of the visitor. Which links the app has is for the device to say.
func (f fields) link() (*Short, error) {
	m := struct {
		T    Kind   `json:"t"`
		ID   uint32 `json:"id"`
		Link string `json:"link"`
	}{T: Link}
	if !f.get("id", &m.ID) || !f.get("link", &m.Link) || m.ID == 0 {
		return nil, ErrBroken
	}
	if m.Link == "" || len(m.Link) > maxLink || strings.ContainsFunc(m.Link, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return nil, nil
	}
	out := encode(m)
	if len(out) > maxLinkOut {
		return nil, nil
	}
	return &Short{Kind: Link, Out: out}, nil
}

// linked reads the answer of the device.
func (f fields) linked() (*Short, error) { return f.answered(Link, linked) }

// answered reads what became of something with a number.
func (f fields) answered(kind Kind, words []string) (*Short, error) {
	m := struct {
		T  Kind   `json:"t"`
		ID uint32 `json:"id"`
		Is string `json:"is"`
	}{T: kind}
	if !f.get("id", &m.ID) || m.ID == 0 {
		return nil, ErrBroken
	}
	is, err := f.word(kind, "is", words)
	if err != nil || is == nil {
		return nil, err
	}
	_ = f.get("is", &m.Is)
	return &Short{Kind: kind, Out: encode(m)}, nil
}
