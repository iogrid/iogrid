package wire

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

// What a hello says of the way back is for the relay.
func TestHello_WayBack(t *testing.T) {
	const front = `{"t":"hello","width":402,"height":874,"scale":1,"codec":"jpeg","device":"iPhone 17"`
	hash := strings.Repeat("0a", 32)
	for text, line := range map[string]int{`}`: 0, `,"again":"` + hash + `","line":3}`: 3,
		`,"again":"` + hash + `"}`: -1, `,"again":"` + hash + `","line":0}`: -1, `,"again":"` + hash + `","line":"3"}`: -1,
		`,"again":"` + strings.ToUpper(hash) + `","line":3}`: -1, `,"again":"","line":3}`: -1, `,"again":7,"line":3}`: -1} {
		m, err := FromDevice([]byte(front + text))
		if line < 0 {
			if err == nil {
				t.Errorf("%s: %+v", text, m)
			}
			continue
		}
		if err != nil || m.Line != line || (m.Again == hash) != (line > 0) || string(m.Out) != front+"}" {
			t.Errorf("%s: %+v, %v", text, m, err)
		}
	}
}

// The examples of the contract, which the page and the program of the device use too.
func TestVectors(t *testing.T) {
	vectors(t, "vectors.json", 40)
	vectors(t, "vectors-platform.json", 16)
	vectors(t, "vectors-still.json", 23)
}

func TestStill_ForTheSession(t *testing.T) {
	const front = `{"t":"hello","width":1,"height":1,"scale":1,"codec":"jpeg","device":"x"`
	for text, answers := range map[string]bool{`}`: false, `,"still":[]}`: false, `,"still":["sound"]}`: false, `,"still":["picture"]}`: true} {
		if m, err := FromDevice([]byte(front + text)); err != nil || m.Stills != answers {
			t.Errorf("%s: %+v, %v", text, m, err)
		}
	}
	if m, err := FromVisitor([]byte(`{"t":"still","id":4294967295}`)); err != nil || m.Kind != Still || m.ID != 4294967295 {
		t.Errorf("%+v, %v", m, err)
	}
	if m, err := FromVisitor([]byte(`{"t":"still","id":7,"of":["texts","texts","texts"]}`)); err == nil {
		t.Errorf("it says the same three times: %s", m.Out)
	}
	raw := append([]byte{3, 0, 0, 0, 0, 0, 0, 7}, make([]byte, 20)...)
	if p, err := ReadPicture(raw); err != nil || p.Still != 7 || p.JPEG || p.Key {
		t.Errorf("%+v, %v", p, err)
	}
}

func vectors(t *testing.T, name string, atLeast int) {
	t.Helper()
	raw, err := os.ReadFile("../../../../../docs/contracts/demo-v1/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Vectors []struct{ Name, From, Text, Hex, Does, Out string }
		Relay   []struct{ Name, To, Text string }
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if name == "vectors.json" { // what the relay itself says is the same for both kinds of phone
		stun := []string{"stun.cloudflare.com:3478", "stun.l.google.com:19302"}
		ours := map[string][]byte{"ways": MayTry(true, stun), "ways, no more": MayTry(false, stun), "direct": Try(1, 0, stun), "direct, for a line that goes on": Try(2, 1, stun), "line": Paces, "way": ByRelay(1), "gone": Simple(Gone).Out,
			"kept": Simple(Kept).Out, "clock, as each message to a device that can come back begins": At(Simple(Clock).Out, 1234), "state, while the line of the device is broken": []byte(Reconnecting), "state, when that takes long": []byte(Away)}
		for _, m := range file.Relay {
			if string(ours[m.Name]) != m.Text {
				t.Errorf("the relay says %s, want %s", ours[m.Name], m.Text)
			}
			delete(ours, m.Name)
		}
		if len(ours) > 0 {
			t.Errorf("not in the contract: %q", ours)
		}
	}
	if len(file.Vectors) < atLeast {
		t.Fatalf("only %d vectors in %s", len(file.Vectors), name)
	}
	for _, v := range file.Vectors {
		in, want := v.Text, v.Out
		if want == "" {
			want = v.Text + v.Hex
		}
		var out []byte
		var drop bool
		var err error
		if v.Hex != "" {
			b, bad := hex.DecodeString(v.Hex)
			if bad != nil {
				t.Fatal(v.Name, bad)
			}
			if v.From == "visitor" {
				err = ErrBroken // he sends nothing binary: the relay refuses it before this package
			} else {
				var p *Picture
				p, err = ReadPicture(b)
				if drop = p == nil; !drop {
					out = []byte(hex.EncodeToString(p.Out))
				}
			}
		} else {
			read := map[string]func([]byte) (*Short, error){"visitor": FromVisitor, "device": FromDevice}[v.From]
			var m *Short
			m, err = read([]byte(in))
			if drop = m == nil; !drop {
				out = m.Out
			}
		}
		got := "pass"
		if err != nil {
			got = "close"
		} else if drop {
			got = "drop"
		} else if out == nil {
			got = "keep"
		}
		if got != v.Does || got == "pass" && string(out) != want {
			t.Errorf("%s: %s %s, want %s %s", v.Name, got, out, v.Does, want)
		}
	}
}

func TestBroken(t *testing.T) {
	for name, in := range map[string]string{
		"the kind twice":      `{"t":"restart","t":"end"}`,
		"a field twice":       `{"t":"key","key":"enter","key":"tab"}`,
		"null for a place":    `{"t":"touch","phase":"down","x":null,"y":0,"id":0}`,
		"a number too large":  `{"t":"touch","phase":"down","x":1e999,"y":0,"id":0}`,
		"half a finger":       `{"t":"touch","phase":"down","x":0,"y":0,"id":0.5}`,
		"another case":        `{"T":"restart"}`,
		"cut off":             `{"t":"restart"`,
		"nothing":             ``,
		"too long":            `{"t":"text","text":"` + strings.Repeat("x", MaxShort) + `"}`,
		"the kind is no word": `{"t":["restart"]}`,
		"text that is none":   `{"t":"text","text":{"a":1}}`,
	} {
		if m, err := FromVisitor([]byte(in)); !errors.Is(err, ErrBroken) {
			t.Errorf("%s: %v %v", name, m, err)
		}
	}
	if m, err := FromDevice([]byte(`{"t":"hello","width":1,"height":1,"scale":1,"codec":"jpeg","device":"x","platform":null}`)); !errors.Is(err, ErrBroken) {
		t.Errorf("null for the platform: %v %v", m, err)
	}
	if _, err := ReadPicture(make([]byte, MaxPicture+1)); !errors.Is(err, ErrBroken) {
		t.Error("a picture that is too large was taken")
	}
}

// What the session needs to know of a message without reading it again.
func TestDirect_ForTheSession(t *testing.T) {
	read := func(from func([]byte) (*Short, error), raw string) *Short {
		t.Helper()
		m, err := from([]byte(raw))
		if err != nil || m == nil {
			t.Fatalf("%s: %v %v", raw, m, err)
		}
		return m
	}
	if m := read(FromVisitor, `{"t":"way","try":3,"way":"direct"}`); m.Kind != Way || m.Try != 3 || !m.Direct {
		t.Errorf("%+v", m)
	}
	if m := read(FromDevice, `{"t":"way","try":3,"way":"relay"}`); m.Kind != Way || m.Try != 3 || m.Direct {
		t.Errorf("%+v", m)
	}
	if m := read(FromDevice, `{"t":"sent","try":2,"pictures":-5,"bytes":99999999999}`); m.Try != 2 || m.Pictures != 0 || m.Bytes != maxSent {
		t.Errorf("%+v", m)
	}
	hello := `{"t":"hello","width":1,"height":1,"scale":1,"codec":"jpeg","device":"x"`
	if !read(FromDevice, hello+`,"direct":true}`).Direct || read(FromDevice, hello+`}`).Direct {
		t.Error("whether a device can is lost")
	}
	if m := read(FromVisitor, `{"t":"touch","phase":"move","x":0.5,"y":0.25,"id":1,"n":9}`); m.Finger != 1 || m.Phase != "move" {
		t.Errorf("%+v", m)
	} else if x, y := Place(m); x != 0.5 || y != 0.25 {
		t.Error("the place of a touch with a number is lost")
	}
	InnerToo = true
	defer func() { InnerToo = false }()
	read(FromVisitor, `{"t":"candidate","try":1,"ip":"127.0.0.1","port":50000}`)
}

func TestText_IsCutAt1000Characters(t *testing.T) {
	m, err := FromVisitor([]byte(`{"t":"text","text":"` + strings.Repeat("ü", 1500) + `"}`))
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Text string }
	if err := json.Unmarshal(m.Out, &got); err != nil || got.Text != strings.Repeat("ü", 1000) {
		t.Errorf("%d bytes, %v", len(got.Text), err)
	}
}

func TestViewerKey(t *testing.T) {
	if key, err := ViewerKey([]byte(`{"t":"view","key":"abc"}`)); err != nil || key != "abc" {
		t.Errorf("%q %v", key, err)
	}
	for _, in := range []string{`{"t":"view"}`, `{"t":"end","key":"abc"}`, `abc`, `{"t":"view","key":"` + strings.Repeat("x", 300) + `"}`} {
		if key, err := ViewerKey([]byte(in)); err == nil {
			t.Errorf("%.30q gave %q", in, key)
		}
	}
}

// Whatever comes in, nothing panics, and what goes out can be read again and stays as it is.
func FuzzShort(f *testing.F) {
	for _, s := range []string{`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0}`, `{"t":"text","text":"a\u2028"}`, `{"t":"hello","width":1,"height":1,"scale":1,"codec":"jpeg","device":"x"}`,
		`{"t":"hello","width":1,"height":1,"scale":1,"codec":"jpeg","device":"x","platform":"android"}`, `{}`, `[`,
		`{"t":"restart","n":1}`, `{"t":"candidate","try":1,"ip":"::ffff:198.51.100.9","port":50000}`, `{"t":"way","try":1,"way":"relay"}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		for _, read := range []func([]byte) (*Short, error){FromVisitor, FromDevice} {
			m, err := read(raw)
			if err != nil || m == nil || m.Out == nil {
				continue
			}
			again, err := read(m.Out)
			if err != nil || again == nil || string(again.Out) != string(m.Out) {
				t.Errorf("%q became %q, and that %v %v", raw, m.Out, again, err)
			}
		}
	})
}
