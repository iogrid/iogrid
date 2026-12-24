package install_test

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/install"
)

func TestSecret(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		s := install.NewSecret()
		text := s.Reveal()
		if len(text) != 43 || strings.ContainsAny(text, "+/=") || seen[text] {
			t.Fatalf("%q", text)
		}
		seen[text] = true
		if back, ok := install.ParseSecret(text); !ok || back != s || back.Hash() != s.Hash() {
			t.Fatal("it does not come back")
		}
	}
	for _, text := range []string{"", "A", strings.Repeat("A", 42), strings.Repeat("A", 44), strings.Repeat("A", 42) + "B", strings.Repeat("A", 42) + "=",
		strings.Repeat("+", 43), strings.Repeat("A", 42) + "\n", strings.Repeat("A", 43) + "\n", strings.Repeat("é", 43)} {
		if _, ok := install.ParseSecret(text); ok {
			t.Errorf("%q is one", text)
		}
	}
}

// Whoever puts one into a log or an answer by accident shows nothing.
func TestSecret_IsNotPrinted(t *testing.T) {
	s := install.NewSecret()
	o := install.Offer{Reference: s}
	var log strings.Builder
	slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "secret", s, "offer", o, "pointer", &o)
	slog.New(slog.NewTextHandler(&log, nil)).Info("x", "secret", s, "offer", o)
	js, err := json.Marshal([]any{s, o, map[string]any{"s": s}})
	if err != nil {
		t.Fatal(err)
	}
	all := log.String() + string(js) + fmt.Sprintf("%v %+v %#v %s %q %x", s, s, s, s, s, s) + fmt.Sprintf("%v %+v %#v", o, o, o) + fmt.Errorf("%v", s).Error()
	if hex := fmt.Sprintf("%x", s.Reveal()); strings.Contains(all, s.Reveal()) || strings.Contains(all, hex) {
		t.Errorf("it is printed: %s", all)
	}
}
