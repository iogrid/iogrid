package android

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// onGlass is one of 100 to 200 points, as Reader.java says it.
func onGlass(windows ...string) string {
	return `{"w":100,"h":200,"cut":false,"cursor":false,"windows":[` + strings.Join(windows, ",") + `]}`
}

func tree(all ...string) string {
	return onGlass(`{"at":[[0,0,100,200]],"all":[` + strings.Join(all, ",") + `]}`)
}

func said(t *testing.T, raw string) (all []string) {
	t.Helper()
	s, err := textsOf(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, one := range s.Texts {
		is, err := json.Marshal(one)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, string(is))
	}
	return all
}

func TestTexts(t *testing.T) {
	const root = `{"p":-1,"c":"android.widget.FrameLayout","i":"","b":[0,0,100,200]}`
	for name, one := range map[string]struct {
		all  []string
		want []string
	}{
		"nothing": {[]string{root}, nil},
		"a text and a button": {[]string{root,
			`{"p":0,"c":"android.widget.TextView","i":"","b":[10,20,30,40],"t":"Hello"}`,
			`{"p":0,"c":"android.widget.Button","i":"p","b":[0,100,100,120],"t":"Sign in"}`,
		}, []string{
			`{"text":"Hello","kind":"text","x":0.2,"y":0.15,"w":0.2,"h":0.1}`,
			`{"text":"Sign in","kind":"button","x":0.5,"y":0.55,"w":1,"h":0.1,"press":true}`,
		}},
		"the text of a row is its label, once": {[]string{root,
			`{"p":0,"c":"android.view.ViewGroup","i":"p","b":[0,0,100,20]}`,
			`{"p":1,"c":"android.widget.TextView","i":"","b":[10,0,30,10],"t":"Wi-Fi"}`,
			`{"p":1,"c":"android.widget.TextView","i":"","b":[10,10,30,20],"t":"off"}`,
		}, []string{`{"text":"Wi-Fi off","kind":"button","x":0.5,"y":0.05,"w":1,"h":0.1,"press":true}`}},
		"the ground of a page is no button": {[]string{root,
			`{"p":0,"c":"android.view.View","i":"p","b":[0,0,100,200]}`,
			`{"p":1,"c":"android.widget.TextView","i":"","b":[0,0,100,20],"t":"a"}`,
			`{"p":1,"c":"android.widget.TextView","i":"","b":[0,0,100,20],"t":"b"}`,
			`{"p":1,"c":"android.widget.TextView","i":"","b":[0,0,100,20],"t":"c"}`,
			`{"p":1,"c":"android.widget.TextView","i":"","b":[0,0,100,20],"t":"d"}`,
		}, []string{
			`{"text":"a","kind":"text","x":0.5,"y":0.05,"w":1,"h":0.1}`, `{"text":"b","kind":"text","x":0.5,"y":0.05,"w":1,"h":0.1}`,
			`{"text":"c","kind":"text","x":0.5,"y":0.05,"w":1,"h":0.1}`, `{"text":"d","kind":"text","x":0.5,"y":0.05,"w":1,"h":0.1}`,
		}},
		"a button in a row is its own": {[]string{root,
			`{"p":0,"c":"android.view.ViewGroup","i":"p","b":[0,0,100,20]}`,
			`{"p":1,"c":"android.widget.TextView","i":"","b":[10,0,30,10],"t":"Milk"}`,
			`{"p":1,"c":"android.widget.ImageButton","i":"p","b":[80,0,100,20],"d":"Remove"}`,
		}, []string{
			`{"text":"Milk","kind":"button","x":0.5,"y":0.05,"w":1,"h":0.1,"press":true}`,
			`{"text":"Remove","kind":"button","x":0.9,"y":0.05,"w":0.2,"h":0.1,"press":true}`,
		}},
		"fields": {[]string{root,
			`{"p":0,"c":"android.widget.EditText","i":"pef","b":[0,0,100,20],"t":"me@example.org","h":"Address"}`,
			`{"p":0,"c":"android.widget.EditText","i":"pe","b":[0,20,100,40],"h":"Name"}`,
			`{"p":0,"c":"android.widget.EditText","i":"pes","b":[0,40,100,60],"h":"Password"}`,
			`{"p":0,"c":"android.widget.EditText","i":"pe","b":[0,60,100,80],"n":"org.example.shop:id/code"}`,
		}, []string{
			`{"text":"me@example.org","kind":"field","x":0.5,"y":0.05,"w":1,"h":0.1,"press":true,"focus":true,"hint":"Address"}`,
			`{"text":"","kind":"field","x":0.5,"y":0.15,"w":1,"h":0.1,"press":true,"hint":"Name"}`,
			`{"text":"","kind":"field","x":0.5,"y":0.25,"w":1,"h":0.1,"press":true,"secret":true,"hint":"Password"}`,
			`{"text":"","kind":"field","x":0.5,"y":0.35,"w":1,"h":0.1,"press":true,"name":"code"}`,
		}},
		"what can be ticked": {[]string{root,
			`{"p":0,"c":"android.widget.CheckBox","i":"pco","b":[0,0,100,20],"t":"I agree"}`,
			`{"p":0,"c":"android.widget.Switch","i":"pcd","b":[0,20,100,40],"n":"a:id/b"}`,
			`{"p":0,"c":"android.widget.RadioButton","i":"pc","b":[0,40,100,60],"t":"Red"}`,
		}, []string{
			`{"text":"I agree","kind":"checkbox","x":0.5,"y":0.05,"w":1,"h":0.1,"press":true,"on":true}`,
			`{"text":"","kind":"switch","x":0.5,"y":0.15,"w":1,"h":0.1,"press":true,"on":false,"disabled":true,"name":"b"}`,
			`{"text":"Red","kind":"choice","x":0.5,"y":0.25,"w":1,"h":0.1,"press":true,"on":false}`,
		}},
		"signs that nobody sees": {[]string{root,
			`{"p":0,"c":"android.widget.TextView","i":"","b":[0,0,100,20],"t":"one\u001b[31m\n\ttwo\u202e\u200b\u0000 three"}`,
			`{"p":0,"c":"android.widget.TextView","i":"","b":[0,0,100,20],"t":" \n\u200b "}`,
			`{"p":0,"c":"android.widget.ImageView","i":"p","b":[0,0,100,20],"n":"a:id/menu"}`,
		}, []string{
			`{"text":"one[31m\ntwo three","kind":"text","x":0.5,"y":0.05,"w":1,"h":0.1}`,
			`{"text":"","kind":"button","x":0.5,"y":0.05,"w":1,"h":0.1,"press":true,"name":"menu"}`,
		}},
		"the lines of a text, and the spaces that somebody has typed": {[]string{root,
			`{"p":0,"c":"android.widget.TextView","i":"","b":[0,0,100,20],"t":" Milk\r\n\n  and   bread "}`,
			`{"p":0,"c":"android.widget.EditText","i":"pef","b":[0,20,100,40],"t":" Milk\n\nand  bread "}`,
		}, []string{
			`{"text":"Milk\nand bread","kind":"text","x":0.5,"y":0.05,"w":1,"h":0.1}`,
			`{"text":" Milk\n\nand  bread ","kind":"field","x":0.5,"y":0.15,"w":1,"h":0.1,"press":true,"focus":true}`,
		}},
		"a part that is selected": {[]string{root,
			`{"p":0,"c":"android.widget.EditText","i":"pef","b":[0,0,100,20],"t":"Untitled.md","s":"Untitled"}`,
		}, []string{`{"text":"Untitled.md","kind":"field","x":0.5,"y":0.05,"w":1,"h":0.1,"press":true,"focus":true,"selected":"Untitled"}`}},
		"what another thing of the app lies over": {[]string{root,
			`{"p":0,"c":"android.widget.ListView","i":"","b":[0,0,100,200],"z":1}`,
			`{"p":1,"c":"android.widget.TextView","i":"p","b":[0,0,100,20],"t":"First","z":1}`,
			`{"p":1,"c":"android.widget.TextView","i":"p","b":[0,100,100,120],"t":"Second","z":2}`,
			`{"p":0,"c":"android.widget.FrameLayout","i":"p","b":[0,60,100,200],"n":"a:id/sheet","z":2}`,
			`{"p":4,"c":"android.widget.Button","i":"p","b":[0,100,100,120],"t":"Share","z":1}`,
		}, []string{
			`{"text":"First","kind":"button","x":0.5,"y":0.05,"w":1,"h":0.1,"press":true}`,
			`{"text":"Second","kind":"button","x":0.5,"y":0.55,"w":1,"h":0.1,"covered":true}`,
			`{"text":"Share","kind":"button","x":0.5,"y":0.55,"w":1,"h":0.1,"press":true}`,
		}},
		"what takes no finger lets it through, and nobody guesses an order": {[]string{root,
			`{"p":0,"c":"android.widget.Button","i":"p","b":[0,0,100,20],"t":"Below","z":1}`,
			`{"p":0,"c":"android.widget.FrameLayout","i":"","b":[0,0,100,200],"z":2}`,
			`{"p":0,"c":"android.view.View","i":"p","b":[0,40,100,60],"t":"One"}`,
			`{"p":0,"c":"android.view.View","i":"p","b":[0,40,100,60],"t":"Other"}`,
		}, []string{
			`{"text":"Below","kind":"button","x":0.5,"y":0.05,"w":1,"h":0.1,"press":true}`,
			`{"text":"One","kind":"button","x":0.5,"y":0.25,"w":1,"h":0.1,"press":true}`,
			`{"text":"Other","kind":"button","x":0.5,"y":0.25,"w":1,"h":0.1,"press":true}`,
		}},
	} {
		if got := said(t, tree(one.all...)); strings.Join(got, "\n") != strings.Join(one.want, "\n") {
			t.Errorf("%s:\n%s\nwant\n%s", name, strings.Join(got, "\n"), strings.Join(one.want, "\n"))
		}
	}
}

// A long press on the name of a file, as the first program that used a phone saw it: the bar with Copy and Paste, the keyboard, and below them a
// list. What cannot be seen is not there, and of what can be seen in part a finger gets the middle of that part.
func TestTexts_OfAllWindows(t *testing.T) {
	bar := `{"at":[[5,70,95,90]],"all":[{"p":-1,"c":"android.widget.LinearLayout","i":"","b":[5,70,95,90]},{"p":0,"c":"android.widget.Button","i":"p","b":[5,70,50,90],"t":"Copy"},{"p":0,"c":"android.widget.Button","i":"p","b":[50,70,95,90],"t":"Paste"}]}`
	keyboard := `{"k":true,"at":[[0,120,100,185]]}`
	list := `{"at":[[0,0,100,200]],"all":[{"p":-1,"c":"android.widget.FrameLayout","i":"","b":[0,0,100,200]},
		{"p":0,"c":"android.widget.TextView","i":"p","b":[0,60,100,120],"t":"Shopping.md"},
		{"p":0,"c":"android.widget.TextView","i":"p","b":[10,72,40,88],"t":"Below the bar"},
		{"p":0,"c":"android.widget.TextView","i":"p","b":[0,130,100,150],"t":"Below the keyboard"},
		{"p":0,"c":"android.widget.TextView","i":"p","b":[0,119,100,140],"t":"Only its edge"},
		{"p":0,"c":"android.widget.EditText","i":"pef","b":[0,92,60,118],"t":"Untitled.md","s":"Untitled.md"}]}`
	raw := onGlass(bar, keyboard, list)
	want := []string{
		`{"text":"Copy","kind":"button","x":0.275,"y":0.4,"w":0.45,"h":0.1,"press":true}`,
		`{"text":"Paste","kind":"button","x":0.725,"y":0.4,"w":0.45,"h":0.1,"press":true}`,
		`{"text":"Shopping.md","kind":"button","x":0.5,"y":0.525,"w":1,"h":0.15,"press":true}`,
		`{"text":"Untitled.md","kind":"field","x":0.3,"y":0.525,"w":0.6,"h":0.13,"press":true,"focus":true,"selected":"Untitled.md"}`,
	}
	if got := said(t, raw); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	s, _ := textsOf(raw)
	if s.Keyboard == nil || *s.Keyboard != (wire.Place{X: 0.5, Y: 0.7625, W: 1, H: 0.325}) || !*s.Cursor {
		t.Errorf("the keyboard is at %+v, and something takes letters: %t", s.Keyboard, *s.Cursor)
	}
	if s, _ = textsOf(onGlass(list)); s.Keyboard != nil || *s.Cursor || len(s.Texts) != 5 {
		t.Errorf("without a keyboard it is %+v", s)
	}
	if s, _ = textsOf(strings.Replace(onGlass(list), `"cursor":false`, `"cursor":true`, 1)); !*s.Cursor {
		t.Error("a field has the cursor, and it says no")
	}
}

func TestTexts_NotWithoutEnd(t *testing.T) {
	// An app says itself where its windows are. Above a number of parts it is the frame around them.
	for parts, seen := range map[int]int{mostParts: 1, mostParts + 1: 0} {
		var at []string
		for i := range parts {
			at = append(at, fmt.Sprintf("[%d,0,%d,1]", 2*i%98, 2*i%98+1))
		}
		at[0] = "[0,0,100,1]"
		at[1] = "[0,199,100,200]"
		s, err := textsOf(onGlass(`{"at":[`+strings.Join(at, ",")+`],"all":[]}`, `{"at":[[0,0,100,200]],"all":[{"p":-1,"c":"a.TextView","i":"","b":[0,50,100,60],"t":"below"}]}`))
		if err != nil || len(s.Texts) != seen {
			t.Errorf("%d parts: %d texts, want %d: %v", parts, len(s.Texts), seen, err)
		}
	}
	var many []string
	for i := range mostTexts + 7 {
		many = append(many, fmt.Sprintf(`{"p":-1,"c":"a.View","i":"","b":[0,0,1,1],"t":"%d %s"}`, i, strings.Repeat("ä", 2*longestText)))
	}
	s, err := textsOf(tree(many...))
	if err != nil || !s.Cut || len(s.Texts) != mostTexts {
		t.Fatalf("%d, %t, %v", len(s.Texts), s.Cut, err)
	}
	if n := len([]rune(s.Texts[0].Text)); n != longestText {
		t.Errorf("a text of %d characters", n)
	}
	if two, err := textsOf(onGlass(`{"at":[],"all":[`+many[0]+`]}`, `{"at":[],"all":[`+strings.Join(many, ",")+`]}`)); err != nil || !two.Cut || len(two.Texts) != mostTexts {
		t.Errorf("two windows: %d, %t, %v", len(two.Texts), two.Cut, err)
	}
	if raw := wire.Answer(1, 1, wire.Still{Seen: s}, nil); raw == nil {
		t.Error("they do not fit into one message")
	}
	for _, wrong := range []string{"", "{", "[]", `{"w":0,"h":1,"windows":[]}`, tree(`{"p":0,"b":[0,0,1,1]}`), tree(`{"p":-2,"b":[0,0,1,1]}`), tree(`{"p":-1,"b":["a"]}`)} {
		if _, err := textsOf(wrong); err == nil {
			t.Errorf("this is a list: %s", wrong)
		}
	}
}
