package direct

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
)

// examples are those that the other end's tests read as well.
type examples struct {
	Home, Tool, Wrong []json.RawMessage
	Chats             []struct {
		Stream          bool
		Letters, Tokens uint64
		Units           uint64  // when it has ended
		Left            *uint64 // when its customer goes away at this point
		Answer          string
	}
	Speech []struct {
		Letter string
		Times  int
		Units  uint64
	}
	Statement struct {
		Tool, Home, Signed string
		Call, Units        uint64
	}
}

func readExamples(t *testing.T) (e examples) {
	raw, err := os.ReadFile("../../docs/contracts/direct-v1/vectors.json")
	if err == nil {
		err = json.Unmarshal(raw, &e)
	}
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestTheWordsAreThoseOfTheContract(t *testing.T) {
	e := readExamples(t)
	if len(e.Home) == 0 || len(e.Tool) == 0 || len(e.Wrong) == 0 {
		t.Fatal("no examples")
	}
	for _, raw := range append(e.Home, e.Tool...) {
		m, err := Read(raw)
		if err != nil {
			t.Errorf("%s: %v", raw, err)
			continue
		}
		var before, after any
		_ = json.Unmarshal(raw, &before)
		_ = json.Unmarshal(m.Write(), &after)
		if !reflect.DeepEqual(before, after) {
			t.Errorf("%s came out as %s", raw, m.Write())
		}
	}
	for _, raw := range e.Wrong {
		if _, err := Read(raw); err == nil {
			t.Errorf("%s was taken", raw)
		}
	}
	if _, err := Read(bytes.Repeat([]byte(" "), MaxText+1)); err == nil {
		t.Error("a message without an end was taken")
	}
}

func TestBothEndsCountAlike(t *testing.T) {
	e := readExamples(t)
	for _, one := range e.Chats {
		for _, size := range []int{1, 7, len(one.Answer)} {
			u := usage{question: question{one.Letters, one.Tokens}, stream: one.Stream}
			for rest := []byte(one.Answer); len(rest) > 0; {
				n := min(size, len(rest))
				u.add(rest[:n])
				rest = rest[n:]
			}
			if left := u.used(false); one.Left != nil && left != *one.Left {
				t.Errorf("%q by %d: %d units for who leaves", one.Answer, size, left)
			}
			if units := u.used(true); units != one.Units {
				t.Errorf("%q by %d: %d units", one.Answer, size, units)
			}
		}
	}
	for _, one := range e.Speech {
		if got := SpeechUnits(strings.Repeat(one.Letter, one.Times)); got != one.Units {
			t.Errorf("%d letters: %d units", one.Times, got)
		}
	}
	s := e.Statement
	got := statementBytes([]byte(s.Tool), []byte(s.Home), Statement{Call: s.Call, Units: s.Units})
	if hex.EncodeToString(got) != s.Signed {
		t.Errorf("%x", got)
	}
}

func TestASignatureIsOfOneKeyAndOneStatement(t *testing.T) {
	tool, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	home, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	s := Statement{Call: 1, Units: 5}
	m := Message{Call: 1, Units: 5, Signature: home.sign(tool.Cert(), home.Cert(), s)}
	if got, ok := Signed(home.Cert(), tool.Cert(), home.Cert(), m); !ok || got != s {
		t.Fatal("a good one was refused")
	}
	for name, ok := range map[string]bool{
		"another key":        second(Signed(tool.Cert(), tool.Cert(), home.Cert(), m)),
		"another connection": second(Signed(home.Cert(), home.Cert(), home.Cert(), m)),
		"no certificate":     second(Signed([]byte("no"), tool.Cert(), home.Cert(), m)),
		"another amount":     second(Signed(home.Cert(), tool.Cert(), home.Cert(), Message{Call: 1, Units: 4, Signature: m.Signature})),
	} {
		if ok {
			t.Errorf("%s was taken", name)
		}
	}
}

func second(_ Statement, ok bool) bool { return ok }

func TestRecords(t *testing.T) {
	b := AppendRecord(AppendRecord(nil, 3, []byte("one")), 4, nil)
	slot, content, rest, err := CutRecord(b)
	if err != nil || slot != 3 || string(content) != "one" {
		t.Fatal(slot, content, err)
	}
	if slot, content, rest, err = CutRecord(rest); err != nil || slot != 4 || len(content) != 0 || len(rest) != 0 {
		t.Fatal(slot, content, rest, err)
	}
	for _, bad := range [][]byte{{1}, {1, 0, 2, 0}} {
		if _, _, _, err := CutRecord(bad); err == nil {
			t.Errorf("%v was taken", bad)
		}
	}
	if _, _, err := ReadRecord(bytes.NewReader([]byte{9, 0, 0}), make([]byte, 100)); err == nil {
		t.Error("an unknown kind was taken")
	}
	if _, _, err := ReadRecord(bytes.NewReader([]byte{1, 0, 5, 1}), make([]byte, 100)); err == nil {
		t.Error("a record that breaks off was taken")
	}
	w := NewWaiting()
	for range 2 * packetsWaiting {
		w.Put(AppendRecord(nil, 1, make([]byte, 1000)))
	}
	if got := w.Drain(nil, <-w); len(got) < batch || len(got) > batch+1100 {
		t.Errorf("%d bytes at once", len(got))
	}
}

// What a customer has not asked for does not come, and the rest comes piece by piece as it is.
func TestTheCountIsHidden(t *testing.T) {
	const (
		answer = "data: {\"choices\":[{\"delta\":{}}],\"usage\":null}\n\n"
		count  = "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":1}}\n\n"
		end    = "data: [DONE]\n\n"
	)
	from := strings.NewReader(": alive\n\n" + answer + count + answer + end + "rest")
	h := &hider{}
	got, err := io.ReadAll(readerFunc(func(b []byte) (int, error) {
		return h.read(b, func(p []byte) (int, error) { return from.Read(p[:min(len(p), 9)]) })
	}))
	if err != nil || string(got) != ": alive\n\n"+answer+answer+end+"rest" {
		t.Errorf("%q %v", got, err)
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(b []byte) (int, error) { return f(b) }
