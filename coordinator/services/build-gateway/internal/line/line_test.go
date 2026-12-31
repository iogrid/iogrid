package line

import (
	"encoding/json"
	"os"
	"testing"
)

func TestTheWordsAreThoseOfTheContract(t *testing.T) {
	raw, err := os.ReadFile("../../../../../docs/contracts/line-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Messages []struct {
			Text, Kind, Version, Key, Why string
			Help                          Place
			HelpOthers                    Yes `json:"help_others"`
			Number                        uint64
		}
		Wrong []string
		Paths []struct{ Run, Path, Line string }
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Messages) == 0 || len(v.Wrong) == 0 || len(v.Paths) == 0 {
		t.Fatal("the vectors have nothing to read")
	}
	for _, c := range v.Messages {
		want := Message{Kind: c.Kind, Version: c.Version, Key: c.Key, Number: c.Number, Why: c.Why, Help: c.Help, HelpOthers: c.HelpOthers}
		got, err := Read([]byte(c.Text))
		if err != nil || got != want {
			t.Errorf("%s: %+v, %v", c.Text, got, err)
		}
		again, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if back, err := Read(again); err != nil || back != want {
			t.Errorf("%s came back as %s", c.Text, again)
		}
	}
	for _, text := range v.Wrong {
		if m, err := Read([]byte(text)); err == nil {
			t.Errorf("%s was taken as %+v", text, m)
		}
	}
	for _, c := range v.Paths {
		if got := RunPath(c.Run, c.Path); got != c.Line {
			t.Errorf("%s, want %s", got, c.Line)
		}
	}
}
