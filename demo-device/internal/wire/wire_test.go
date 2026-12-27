package wire

import (
	"bytes"
	"cmp"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"os"
	"reflect"
	"strings"
	"testing"
)

type vector struct {
	Name, From, Text, Hex, Does, Out string
}

// contract is the file of the examples.
type contract struct {
	Vectors []vector
	Relay   []struct{ Name, To, Text string }
	Order   []struct {
		Name    string
		Arrives []string
		Does    []int
	}
	SDP struct {
		Offer, Answer struct {
			From string
			SDP  []string
		}
		Candidate struct{ From, Line string }
	}
}

func readContract(t *testing.T) (c contract) {
	t.Helper()
	raw, err := os.ReadFile("../../../docs/contracts/demo-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// The examples of the contract: what the relay sends to the device is understood, and what the
// device sends has exactly the form that is written there.
func TestContract(t *testing.T) {
	file := readContract(t)
	ours := map[string]func() []byte{
		"hello": func() []byte { return Hello(Form{1206, 2622, "avc1.640032"}, Device{Name: "iPhone 17", Scale: 3}) },
		"hello of a device that can be reached directly": func() []byte {
			return Hello(Form{800, 1744, "avc1.42e028"}, Device{Name: "iPhone 17", Scale: 2, Direct: true})
		},
		"hello of a device that can come back": func() []byte {
			return FirstHello(Form{800, 1744, "avc1.42e028"}, Device{Name: "iPhone 17", Scale: 2, Direct: true}, Line{Again: strings.Repeat("0a", 32), Number: 2})
		},
		"offer":                        func() []byte { return Offer(1, 0, deviceEnd) },
		"offer of a line that goes on": func() []byte { return Offer(2, 1, deviceEnd) },
		"candidate of the device":      func() []byte { return Candidate(1, netip.MustParseAddrPort("203.0.113.7:50000")) },
		"back to the relay":            func() []byte { return ByRelay(1) },
		"what went directly":           func() []byte { return Sent(1, 150, 1250000) },
		"hello with JPEG":              func() []byte { return Hello(Form{402, 874, "jpeg"}, Device{Name: "iPhone 17", Scale: 1}) },
		"state":                        func() []byte { return State("launching") },
		"keyboard":                     func() []byte { return Keyboard(true) },
		"a link, opened":               func() []byte { return Linked(3, Opened) },
		"a link of another app":        func() []byte { return Linked(4, NotOfThisApp) },
		"a link that failed":           func() []byte { return Linked(5, Failed) },
		"a key frame of H.264": func() []byte {
			return Picture(H264, true, 7, 10_000_000, []byte{0, 0, 0, 1, 0x67, 0x42})
		},
		"a picture of H.264 between key frames": func() []byte { return Picture(H264, false, 8, 11_000_000, []byte{0, 0, 0, 1, 0x41}) },
		"a JPEG":                                func() []byte { return Picture(JPEG, true, 9, 12_000_000, []byte{0xff, 0xd8, 0xff, 0xd9}) },
	}
	known := " touch text key button rotate restart link zone quality codec keyframe direct answer candidate way "
	words := " down move up enter escape delete tab arrow-right arrow-left arrow-down arrow-up clear home portrait landscape h264 jpeg direct relay "
	for _, m := range file.Relay {
		if m.To == "device" {
			known += strings.TrimSuffix(strings.Fields(m.Name)[0], ",") + " "
			file.Vectors = append(file.Vectors, vector{Name: m.Name, From: "visitor", Text: m.Text, Does: "pass"})
		}
	}
	seen := 0
	for _, v := range file.Vectors {
		if v.Does != "pass" && v.Does != "keep" {
			continue
		}
		if make := ours[v.Name]; v.From == "device" && make != nil {
			want := []byte(v.Text)
			if v.Hex != "" {
				var err error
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
			if err == nil && m.T == "line" {
				continue // the relay answers it itself, and it never comes to the device
			}
			if err != nil || !strings.Contains(known, " "+m.T+" ") {
				t.Errorf("%s: %+v, %v", v.Name, m, err)
			}
			// A field with another name would be read as nothing: a finger at 0, 0.
			fields := json.NewDecoder(bytes.NewReader(raw))
			fields.DisallowUnknownFields()
			if err := fields.Decode(&Message{}); err != nil {
				t.Errorf("%s: %v", v.Name, err)
			}
			if m.T == "zone" {
				m.Name = "" // which of these there is, the zone files say
			}
			// The words that the program compares with.
			for _, word := range []string{m.Phase, m.Key, m.Name, m.To, m.Want, m.Way} {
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
	if err != nil || !reflect.DeepEqual(m, Message{T: "touch", Phase: "move", X: 0.25, Y: 1, ID: 1}) {
		t.Fatalf("%+v, %v", m, err)
	}
	if _, err := Read([]byte("touch")); err == nil {
		t.Fatal("no JSON is no message")
	}
}
