package wire

import (
	"encoding/binary"
	"regexp"
	"slices"
)

// A program that uses the phone of its owner (docs/contracts/demo-v1, "What is on the glass now"; ADR 0013) has no film: it asks what is on the
// glass, and gets one answer. And it starts an app by its name, where a person taps its icon.

// kindStill is the first byte of a binary message with that answer.
const kindStill = 3

// What such an answer can have in it.
var stills = []string{"picture", "texts"}

// still reads the question. Without a word in "of" the answer only says that the glass is quiet.
func (f fields) still() (*Short, error) {
	m := struct {
		T  Kind     `json:"t"`
		ID uint32   `json:"id"`
		Of []string `json:"of"`
	}{T: Still, Of: []string{}}
	if !f.get("id", &m.ID) || m.ID == 0 || f["of"] != nil && !f.get("of", &m.Of) {
		return nil, ErrBroken
	}
	m.Of = slices.DeleteFunc(m.Of, func(one string) bool { return !slices.Contains(stills, one) })
	if len(m.Of) > len(stills) {
		return nil, ErrBroken
	}
	return &Short{Kind: Still, ID: m.ID, Out: encode(m)}, nil
}

// readStill checks the answer: what is behind its number is for whoever has asked.
func readStill(raw []byte) (*Picture, error) {
	raw[1] = 0
	binary.BigEndian.PutUint16(raw[2:], 0)
	id := binary.BigEndian.Uint32(raw[4:])
	if id == 0 {
		return nil, nil
	}
	return &Picture{Out: raw, Still: id}, nil
}

// The name of an app, as Android and iOS have it: letters, digits, dots, and what stands between them. It never begins like an option.
var isApp = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._-]{0,199}$`).MatchString

// start reads the order for an app. Whether the phone has it is for the device to say.
func (f fields) start() (*Short, error) {
	m := struct {
		T   Kind   `json:"t"`
		ID  uint32 `json:"id"`
		App string `json:"app"`
	}{T: Start}
	if !f.get("id", &m.ID) || !f.get("app", &m.App) || m.ID == 0 {
		return nil, ErrBroken
	}
	if !isApp(m.App) {
		return nil, nil
	}
	return &Short{Kind: Start, Out: encode(m)}, nil
}

// What a device says to that.
var starts = []string{"opened", "not_there", "failed"}

func (f fields) started() (*Short, error) { return f.answered(Start, starts) }
