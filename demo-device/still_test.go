//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

const signInPage = `{"w":720,"h":1280,"cut":false,"cursor":false,"windows":[{"at":[[0,0,720,1280]],"all":[{"p":-1,"c":"a.View","i":"","b":[0,0,720,1280]},{"p":0,"c":"a.Button","i":"p","b":[0,960,720,1088],"t":"Sign in"}]}]}`

func isAnswer(id uint32) func(got) bool {
	return func(g got) bool {
		return g.picture != nil && g.picture[0] == 3 && binary.BigEndian.Uint32(g.picture[4:]) == id
	}
}

func isStarted(id int, is string) func(got) bool {
	return func(g got) bool {
		return g.message["t"] == "start" && g.message["id"] == float64(id) && g.message["is"] == is
	}
}

// answered reads an answer, with its picture when there is one.
func answered(t *testing.T, all []got) (s wire.Still, picture image.Image) {
	t.Helper()
	raw := all[len(all)-1].picture
	n := binary.BigEndian.Uint32(raw[16:])
	must(t, json.Unmarshal(raw[20:20+n], &s))
	if s.Picture != "" {
		var err error
		picture, err = jpeg.Decode(bytes.NewReader(raw[20+n:]))
		must(t, err)
		if picture.Bounds().Dx() != s.Width || picture.Bounds().Dy() != s.Height {
			t.Errorf("a picture of %v, and it says %d x %d", picture.Bounds(), s.Width, s.Height)
		}
	} else if len(raw) != 20+int(n) {
		t.Error("there is something behind it")
	}
	return s, picture
}

// A program looks at the Android phone of its owner: when all is quiet it gets the picture and the texts. The film and the fingers go on.
func TestStillOfAndroid(t *testing.T) {
	o := home(t, newPhones(t), apps(theApp))
	if can, _ := o.hello["still"].([]any); !slices.Equal(can, []any{"picture", "texts"}) {
		t.Fatalf("it says that it can %v", o.hello["still"])
	}
	o.phone.Say("texts", signInPage)
	from := time.Now()
	o.send(`{"t":"text","text":"abc"}`, `{"t":"still","id":7,"of":["picture","texts"]}`)
	s, picture := answered(t, o.until("the answer", isAnswer(7)))
	if took := time.Since(from); took < calm {
		t.Errorf("it came after %v, and what was typed may still change something", took)
	}
	if !s.Quiet || s.Width != 562 || s.Height != 1000 || picture == nil || len(s.Texts) != 1 || s.Texts[0].Text != "Sign in" || s.Texts[0].Y != 0.8 || s.Failed != nil {
		t.Errorf("the answer is %+v", s)
	}
	if s.Cursor == nil || *s.Cursor || s.Keyboard != nil || s.App != "com.android.launcher3" {
		t.Errorf("beside the texts it says %+v", s.Seen)
	}
	o.phone.Has("eye: text abc")
	o.send(`{"t":"key","key":"clear"}`)
	o.phone.Has("eye: key 29 4096", "eye: key 67")

	// While something moves all the time the answer comes all the same, the film goes on, and a finger waits for none of it.
	o.phone.Say("moves", "yes")
	o.until("the film", isJPEG)
	from = time.Now()
	o.send(`{"t":"still","id":8,"of":["texts"]}`, `{"t":"touch","phase":"down","x":0.25,"y":0.75,"id":0}`)
	o.phone.Has("eye: touch down 0 0.25000 0.75000")
	if took := time.Since(from); took > atMost/2 {
		t.Errorf("the finger has waited for the answer: %v", took)
	}
	all := o.until("the next answer", isAnswer(8))
	if s, picture = answered(t, all); s.Quiet || picture != nil || len(s.Texts) != 1 {
		t.Errorf("the answer is %+v", s)
	}
	if n := len(slices.DeleteFunc(all, func(g got) bool { return !isJPEG(g) })); n < 5 {
		t.Errorf("%d pictures of the film came beside it", n)
	}
	o.phone.Say("moves", "")

	// An app that says nothing, and one with nothing to say.
	for i, one := range []string{"never", "nothing", "no list"} {
		o.phone.Say("texts", one)
		o.send(fmt.Sprintf(`{"t":"still","id":%d,"of":["texts","picture"]}`, 20+i))
		if s, picture = answered(t, o.until("an answer without texts", isAnswer(uint32(20+i)))); picture == nil || !slices.Equal(s.Failed, []string{"texts"}) || s.Texts != nil {
			t.Errorf("%q: the answer is %+v", one, s)
		}
	}
	o.phone.Say("texts", `{"w":720,"h":1280,"windows":[]}`)
	o.send(`{"t":"still","id":30,"of":["texts"]}`)
	if raw := o.until("no texts", isAnswer(30)); !bytes.Contains(raw[len(raw)-1].picture, []byte(`"texts":[]`)) {
		t.Errorf("no texts are not said: %q", raw[len(raw)-1].picture)
	}
	// Only whether it is quiet.
	o.send(`{"t":"still","id":31,"of":[]}`)
	if s, _ = answered(t, o.until("it is quiet", isAnswer(31))); !s.Quiet || s.Texts != nil || s.Picture != "" {
		t.Errorf("the answer is %+v", s)
	}
	if strings.Contains(o.log.String(), "Sign in") {
		t.Error("the texts stand in the log")
	}

	for i, one := range []struct{ app, is string }{
		{theApp.Package, wire.Opened}, {"com.android.settings", wire.Opened}, {"org.example.none", wire.NotThere}, {"--user", wire.NotThere}, {"a.b;id", wire.NotThere}, {"", wire.NotThere},
	} {
		raw, _ := json.Marshal(map[string]any{"t": "start", "id": i + 1, "app": one.app})
		o.send(string(raw))
		o.until(one.app+": "+one.is, isStarted(i+1, one.is))
	}
	o.phone.Has("adb shell am start -W -a android.intent.action.MAIN -c android.intent.category.LAUNCHER -n 'com.example.shop/")
	for _, call := range o.phone.Calls() {
		if strings.Contains(call, "--user") && !strings.HasPrefix(call, "docker") || strings.Contains(call, ";id") {
			t.Errorf("a program got it: %s", call)
		}
	}
	o.phone.Say("start", "fails")
	o.send(`{"t":"start","id":9,"app":"com.example.shop"}`)
	o.until("it does not open", isStarted(9, wire.Failed))
	o.ends(`{"last_save":1}`)
}

// Somebody who only looks makes nothing that would have to be saved, and a phone that is locked to one app says nothing at all.
func TestStillOnlyForItsOwner(t *testing.T) {
	w := newGreen(t, theApp)
	w.inJPEG()
	if first := w.next(); first.message["t"] != "hello" || first.message["still"] != nil {
		t.Errorf("it says %v", first.message)
	}
	w.until("the app", isState(running))
	w.send(`{"t":"still","id":7,"of":["picture","texts"]}`, `{"t":"start","id":1,"app":"com.android.settings"}`)
	for _, g := range w.until("no app is started", isStarted(1, wire.NotThere)) {
		if g.picture != nil && g.picture[0] == 3 {
			t.Error("somebody sees behind the lock")
		}
	}
	must(t, w.end())
}

func TestStillOfIPhone(t *testing.T) {
	o := homeOn(t, newIPhones(t), zips(t, theShop))
	if can, _ := o.hello["still"].([]any); !slices.Equal(can, []any{"picture"}) {
		t.Fatalf("it says that it can %v", o.hello["still"])
	}
	// Its screen program shows something new every 5 ms here, from the first picture on.
	o.send(`{"t":"still","id":7,"of":["picture","texts"]}`)
	s, picture := answered(t, o.until("the answer", isAnswer(7)))
	if s.Quiet || s.Width != 459 || s.Height != 1000 || s.Texts != nil || s.Failed != nil || colour(picture, 0.05, 0.05) != "dark" || colour(picture, 0.95, 0.05) != "white" {
		t.Errorf("the answer is %+v", s)
	}
	o.has("xcrun simctl io SEVENTEEN screenshot --type=jpeg")
	o.send(`{"t":"rotate","to":"landscape"}`, `{"t":"still","id":8,"of":["picture"]}`)
	if s, picture = answered(t, o.until("the wide one", isAnswer(8))); s.Width != 1000 || colour(picture, 0.95, 0.05) != "dark" || colour(picture, 0.05, 0.05) != "white" {
		t.Errorf("the answer is %+v", s)
	}
	o.send(`{"t":"start","id":1,"app":"com.example.nobody"}`)
	must(t, os.WriteFile(o.beside("asked for"), nil, 0o600))
	o.until("it does not have it", isStarted(1, wire.NotThere))
	o.send(`{"t":"start","id":2,"app":"` + theShop + `"}`)
	o.until("it is open", isStarted(2, wire.Opened))
	if id, _ := o.front(); id != theShop {
		t.Errorf("%q is in front", id)
	}
	must(t, os.Remove(o.beside("asked for")))
	o.send(`{"t":"start","id":3,"app":"` + theShop + `"}`)
	o.until("it does not open", isStarted(3, wire.Failed))
	o.ends(`{"last_save":1}`)
}

func TestStillWithoutAPicture(t *testing.T) {
	t.Setenv("STAND_IN_PICTURE", "fails")
	o := homeOn(t, newIPhones(t), zips(t))
	o.send(`{"t":"still","id":7,"of":["picture"]}`)
	if s, _ := answered(t, o.until("the answer", isAnswer(7))); !slices.Equal(s.Failed, []string{"picture"}) || s.Picture != "" {
		t.Errorf("the answer is %+v", s)
	}
	o.ends(`{"last_save":1}`)
}

// Only the newest question waits.
func TestStillNewestQuestion(t *testing.T) {
	d := newDemo(settings{work: t.TempDir()})
	for id := range 5 {
		d.ask(wire.Message{ID: id}, time.Time{})
	}
	if q := <-d.asks; q.ID != 4 || len(d.asks) != 0 {
		t.Errorf("it is %d", q.ID)
	}
	// A picture that is too large for the relay gets rougher, and at last none is there.
	noise := image.NewRGBA(image.Rect(0, 0, 1000, 1000))
	seed := uint32(1)
	for i := range noise.Pix {
		seed = seed*1664525 + 1013904223
		noise.Pix[i] = byte(seed >> 24)
	}
	begun := time.Now()
	d.glance = glance{since: func() time.Time { return begun }, picture: func(context.Context) (*image.RGBA, error) { return noise, nil }}
	raw := d.answer(context.Background(), question{Message: wire.Message{ID: 1, Of: []string{wire.OfPicture}}})
	if len(raw) < 100_000 || len(raw) > wire.MaxPicture {
		t.Errorf("a message of %d bytes", len(raw))
	}
	if raw := wire.Answer(1, 1, wire.Still{}, make([]byte, wire.MaxPicture)); raw != nil {
		t.Error("a message that the relay does not take")
	}
}

// The examples of the contract for this side.
func TestStillVectors(t *testing.T) {
	raw, err := os.ReadFile("../docs/contracts/demo-v1/vectors-still.json")
	must(t, err)
	var file struct {
		Vectors []struct{ Name, From, Text, Hex, Does, Out string } `json:"vectors"`
	}
	must(t, json.Unmarshal(raw, &file))
	android := wire.Device{Name: "Android 14", Scale: 2, Platform: wire.Android, Buttons: []string{"back", "home"}, Browser: true, Still: glance{texts: (&robot{}).hand.Texts}.can()}
	ours := map[string][]byte{
		"a phone that says what is on its glass": wire.Hello(wire.Form{Width: 720, Height: 1280, Codec: "avc1.42c01f"}, android),
		"one that has only a picture":            wire.Hello(wire.Form{Width: 720, Height: 1280, Codec: "avc1.42c01f"}, wire.Device{Name: "Android 14", Scale: 2, Platform: "ios", Buttons: []string{"home"}, Browser: true, Still: glance{}.can()}),
		"it is open":                             wire.Started(3, wire.Opened),
		"the phone does not have it":             wire.Started(3, wire.NotThere),
		"it did not open":                        wire.Started(3, wire.Failed),
		"the answer": wire.Answer(7, 12000000, wire.Still{Quiet: true, Picture: "jpeg", Width: 562, Height: 1000,
			Seen: wire.Seen{Texts: []wire.Text{{Text: "Sign in", Kind: "button", X: 0.5, Y: 0.8, W: 0.9, H: 0.06, Press: true}}}}, []byte{0xff, 0xd8, 0xff, 0xd9}),
	}
	ours["the answer while somebody writes"] = wire.Answer(9, 12000000, wire.Still{Quiet: true, Seen: wire.Seen{
		Texts: []wire.Text{
			{Text: "Paste", Kind: "button", X: 0.3, Y: 0.4, W: 0.2, H: 0.05, Press: true},
			{Text: "Milk\nand bread", Kind: "field", X: 0.5, Y: 0.3, W: 0.9, H: 0.12, Press: true, Focus: true, Selected: "Milk"},
			{Text: "Share", Kind: "button", X: 0.5, Y: 0.15, W: 0.9, H: 0.06, Covered: true}},
		Cursor: new(true), Keyboard: &wire.Place{X: 0.5, Y: 0.72, W: 1, H: 0.41}, App: "org.example.notes"}}, nil)
	read := 0
	for _, v := range file.Vectors {
		if want, is := ours[v.Name]; is {
			text := []byte(v.Text)
			if v.Hex != "" {
				text, err = hex.DecodeString(v.Hex)
				must(t, err)
			}
			if !bytes.Equal(want, text) {
				t.Errorf("%s: this program says\n%q, and the contract\n%q", v.Name, want, text)
			}
			read++
		}
		if v.From == "visitor" && v.Does == "pass" {
			said := v.Text
			if v.Out != "" {
				said = v.Out
			}
			m, err := wire.Read([]byte(said))
			if err != nil || m.T == "still" && m.ID == 0 || m.T == "start" && !isApp(m.App) {
				err = errors.Join(err, errors.New("not understood"))
			}
			if err != nil {
				t.Errorf("%s: %+v, %v", v.Name, m, err)
			}
			read++
		}
	}
	if read != len(ours)+6 {
		t.Errorf("%d examples were read", read)
	}
}
