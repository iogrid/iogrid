package wire

import (
	"bytes"
	"cmp"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

type vector struct {
	Name, From, Text, Hex, Does, Out string
}

// The examples of the contract: what the relay sends to the device is understood, and what the
// device sends has exactly the form that is written there.
func TestContract(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/contracts/demo-v1/vectors.json")
	if os.IsNotExist(err) {
		t.Skip("NOT RUN: this branch has no docs/contracts/demo-v1/vectors.json yet")
	}
	if err != nil {
		t.Fatal(err)
	}
	var file struct{ Vectors []vector }
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	ours := map[string]func() []byte{
		"hello":           func() []byte { return Hello(Form{1206, 2622, "avc1.640032"}, 3, "iPhone 17") },
		"hello with JPEG": func() []byte { return Hello(Form{402, 874, "jpeg"}, 1, "iPhone 17") },
		"state":           func() []byte { return State("launching") },
		"keyboard":        func() []byte { return Keyboard(true) },
		"a key frame of H.264": func() []byte {
			return Picture(H264, true, 7, 10_000_000, []byte{0, 0, 0, 1, 0x67, 0x42})
		},
		"a picture of H.264 between key frames": func() []byte { return Picture(H264, false, 8, 11_000_000, []byte{0, 0, 0, 1, 0x41}) },
		"a JPEG":                                func() []byte { return Picture(JPEG, true, 9, 12_000_000, []byte{0xff, 0xd8, 0xff, 0xd9}) },
	}
	known := " touch text key button rotate restart quality codec keyframe "
	words := " down move up enter escape delete tab arrow-right arrow-left arrow-down arrow-up home portrait landscape h264 jpeg "
	seen := 0
	for _, v := range file.Vectors {
		if v.Does != "pass" {
			continue
		}
		if make := ours[v.Name]; v.From == "device" && make != nil {
			want := []byte(v.Text)
			if v.Hex != "" {
				if want, err = hex.DecodeString(v.Hex); err != nil {
					t.Fatal(err)
				}
			}
			if got := make(); !bytes.Equal(got, want) {
				t.Errorf("%s:\n got %q\nwant %q", v.Name, got, want)
			}
			seen++
			delete(ours, v.Name)
		}
		if v.From == "visitor" {
			raw := []byte(cmp.Or(v.Out, v.Text))
			m, err := Read(raw)
			if err != nil || !strings.Contains(known, " "+m.T+" ") {
				t.Errorf("%s: %+v, %v", v.Name, m, err)
			}
			// A field with another name would be read as nothing: a finger at 0, 0.
			fields := json.NewDecoder(bytes.NewReader(raw))
			fields.DisallowUnknownFields()
			if err := fields.Decode(&Message{}); err != nil {
				t.Errorf("%s: %v", v.Name, err)
			}
			// The words that the program compares with.
			for _, word := range []string{m.Phase, m.Key, m.Name, m.To, m.Want} {
				if word != "" && !strings.Contains(words, " "+word+" ") {
					t.Errorf("%s: the device does not know %q", v.Name, word)
				}
			}
			seen++
		}
	}
	for name := range ours {
		t.Errorf("the contract has no example %q any more", name)
	}
	t.Logf("%d examples", seen)
}

func TestRead(t *testing.T) {
	m, err := Read([]byte(`{"t":"touch","phase":"move","x":0.25,"y":1,"id":1}`))
	if err != nil || m != (Message{T: "touch", Phase: "move", X: 0.25, Y: 1, ID: 1}) {
		t.Fatalf("%+v, %v", m, err)
	}
	if _, err := Read([]byte("touch")); err == nil {
		t.Fatal("no JSON is no message")
	}
}
