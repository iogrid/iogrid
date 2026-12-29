package room

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"io"
	"slices"
	"testing"
	"testing/iotest"
	"time"
)

func goodPassHere(t *testing.T) Pass {
	t.Helper()
	keys := NewKeys(ourKey.Public().(ed25519.PublicKey))
	p, err := keys.Check(sign(aBody(nil), ourKey), Needs{Order: anOrder}, time.Unix(between, 0))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestClose_AtEachLength(t *testing.T) {
	p := goodPassHere(t)
	sum := sha256.Sum256([]byte(p.text))
	for _, length := range []int{0, 1, pieceSize - 1, pieceSize, pieceSize + 1, 3 * pieceSize} {
		content := contentOf(length)
		var closed bytes.Buffer
		// A reader that gives a little at a time, as a network does.
		if err := p.Close(&closed, iotest.HalfReader(bytes.NewReader(content))); err != nil {
			t.Fatal(err)
		}
		if want := 72 + length + 16*max(1, (length+pieceSize-1)/pieceSize); closed.Len() != want {
			t.Errorf("%d bytes have become %d, want %d", length, closed.Len(), want)
		}
		got, err := open(closed.Bytes(), markRoom, infoRoom+aRun, sum[:], roomKey)
		if err != nil || !bytes.Equal(got, content) {
			t.Errorf("%d bytes: %v, and %d came out", length, err, len(got))
		}
	}
}

// Half of a file is never closed as if it were a whole one.
func TestClose_ContentThatIsCut(t *testing.T) {
	p := goodPassHere(t)
	for _, cut := range []error{io.ErrUnexpectedEOF, errors.New("the disk is broken")} {
		for _, before := range []int{0, 5, pieceSize, pieceSize + 5} {
			from := io.MultiReader(bytes.NewReader(contentOf(before)), iotest.ErrReader(cut))
			if err := p.Close(io.Discard, from); !errors.Is(err, cut) {
				t.Errorf("%v after %d bytes: the answer is %v", cut, before, err)
			}
		}
	}
}

func TestClose_OnlyForAPassThatWasChecked(t *testing.T) {
	var closed bytes.Buffer
	p := Pass{Order: anOrder, Run: aRun, Room: publicOf(roomKey), Level: Sealed}
	if err := p.Close(&closed, bytes.NewReader(nil)); err == nil || closed.Len() > 0 {
		t.Errorf("a pass that nobody has checked: %v, %d bytes", err, closed.Len())
	}
	if err := p.HandOver(&closed, orderPair); err == nil || closed.Len() > 0 {
		t.Errorf("the key of an order for it: %v, %d bytes", err, closed.Len())
	}
}

func TestOrderKey(t *testing.T) {
	private, public, err := NewOrderKey()
	if err != nil || !bytes.Equal(publicOf(private), public) {
		t.Fatalf("%v: the halves do not belong together", err)
	}
	var closed bytes.Buffer
	if err := CloseForOrder(&closed, bytes.NewReader([]byte("words")), anOrder, public); err != nil {
		t.Fatal(err)
	}
	if got, err := open(closed.Bytes(), markOrder, infoOrder+anOrder, public, private); err != nil || string(got) != "words" {
		t.Errorf("%q, %v", got, err)
	}
	if err := CloseForOrder(io.Discard, bytes.NewReader(nil), "../order", public); err == nil {
		t.Error("an id that is none was taken")
	}
	if err := goodPassHere(t).HandOver(io.Discard, private[:31]); err == nil {
		t.Error("a key that is too short was taken")
	}
}

// The key of an order comes out only as that key. What comes out as content goes to the program, which may print it.
func TestHandOver_IsNeverContent(t *testing.T) {
	p := goodPassHere(t)
	sum := sha256.Sum256([]byte(p.text))
	var closed bytes.Buffer
	if err := p.HandOver(&closed, orderPair); err != nil {
		t.Fatal(err)
	}
	want := `{"order":"` + anOrder + `","key":"` + b64.EncodeToString(orderPair) + `"}`
	if got, err := open(closed.Bytes(), markKey, infoKey+aRun, sum[:], roomKey); err != nil || string(got) != want {
		t.Errorf("the room does not get the key: %v, %d bytes", err, len(got))
	}
	changed := slices.Concat([]byte(markRoom), closed.Bytes()[len(markRoom):])
	for name, raw := range map[string][]byte{"as it is": closed.Bytes(), "with the mark of content": changed} {
		if got, err := open(raw, markRoom, infoRoom+aRun, sum[:], roomKey); err == nil {
			t.Errorf("%s: it came out as content, %d bytes", name, len(got))
		}
	}
}

// The service cannot sign what no door would take.
func TestSign(t *testing.T) {
	good := goodPassHere(t)
	keys := NewKeys(ourKey.Public().(ed25519.PublicKey))
	text, err := Sign(good, ourKey)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := keys.Check(text, Needs{Order: anOrder, Run: aRun, Room: good.Room, Checked: true}, good.From); err != nil || again.ID != good.ID {
		t.Errorf("%+v, %v", again, err)
	}
	for name, change := range map[string]func(*Pass){
		"too long":    func(p *Pass) { p.Until = p.From.Add(Longest + time.Second) },
		"no order":    func(p *Pass) { p.Order = "" },
		"no level":    func(p *Pass) { p.Level = "" },
		"a short key": func(p *Pass) { p.Room = p.Room[1:] },
		"no version":  func(p *Pass) { p.Version = "trial" },
		"no id":       func(p *Pass) { p.ID = "" },
	} {
		p := good
		change(&p)
		if text, err := Sign(p, ourKey); err == nil {
			t.Errorf("%s: it was signed: %s", name, text)
		}
	}
}
