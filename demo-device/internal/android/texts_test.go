package android

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// tree is a glass of 100 to 200 points, as Reader.java says it.
func tree(all ...string) string {
	return `{"w":100,"h":200,"cut":false,"all":[` + strings.Join(all, ",") + `]}`
}

func said(t *testing.T, raw string) (all []string) {
	t.Helper()
	texts, _, err := textsOf(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, one := range texts {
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
			`{"text":"one[31m two three","kind":"text","x":0.5,"y":0.05,"w":1,"h":0.1}`,
			`{"text":"","kind":"button","x":0.5,"y":0.05,"w":1,"h":0.1,"press":true,"name":"menu"}`,
		}},
	} {
		if got := said(t, tree(one.all...)); strings.Join(got, "\n") != strings.Join(one.want, "\n") {
			t.Errorf("%s:\n%s\nwant\n%s", name, strings.Join(got, "\n"), strings.Join(one.want, "\n"))
		}
	}
}

func TestTexts_NotWithoutEnd(t *testing.T) {
	var many []string
	for i := range mostTexts + 7 {
		many = append(many, fmt.Sprintf(`{"p":-1,"c":"a.View","i":"","b":[0,0,1,1],"t":"%d %s"}`, i, strings.Repeat("ä", 2*longestText)))
	}
	all, cut, err := textsOf(tree(many...))
	if err != nil || !cut || len(all) != mostTexts {
		t.Fatalf("%d, %t, %v", len(all), cut, err)
	}
	if n := len([]rune(all[0].Text)); n != longestText {
		t.Errorf("a text of %d characters", n)
	}
	if raw := wire.Answer(1, 1, wire.Still{Texts: all}, nil); raw == nil {
		t.Error("they do not fit into one message")
	}
	for _, wrong := range []string{"", "{", "[]", `{"w":0,"h":1,"all":[]}`, tree(`{"p":0,"b":[0,0,1,1]}`), tree(`{"p":-2,"b":[0,0,1,1]}`), tree(`{"p":-1,"b":["a"]}`)} {
		if _, _, err := textsOf(wrong); err == nil {
			t.Errorf("this is a list: %s", wrong)
		}
	}
}
