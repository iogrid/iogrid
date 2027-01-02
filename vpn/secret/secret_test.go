package secret

import (
	"bytes"
	"testing"
)

func TestWhatIsSealedOpensAgain(t *testing.T) {
	for _, open := range []string{`{"key":"iog_0123456789abcdef"}`, ""} {
		sealed, err := Seal([]byte(open))
		if err != nil {
			t.Fatal(err)
		}
		if open != "" && bytes.Contains(sealed, []byte("iog_")) == Seals {
			t.Error("it can be read:", !Seals)
		}
		if again, err := Open(sealed); err != nil || string(again) != open {
			t.Errorf("%q %v", again, err)
		}
	}
}

func TestSomethingElseDoesNotOpen(t *testing.T) {
	if !Seals {
		t.Skip("nothing is sealed here")
	}
	sealed, err := Seal([]byte("iog_0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	sealed[len(sealed)/2] ^= 1
	for _, one := range [][]byte{sealed, []byte(`{"key":"iog_0123456789abcdef"}`), nil} {
		if open, err := Open(one); err == nil {
			t.Errorf("%q", open)
		}
	}
}
