package device

import (
	"strings"
	"testing"
	"time"
)

func TestACodeIsReadAsPeopleTypeIt(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		code := newCode()
		if len(code) != codeLength || strings.Trim(code, letters) != "" || seen[code] {
			t.Fatalf("the code %q", code)
		}
		seen[code] = true
		for _, typed := range []string{shown(code), code, strings.ToLower(shown(code)), " " + code[:4] + " " + code[4:]} {
			if got, ok := plainCode(typed); !ok || got != code {
				t.Fatalf("%q is read as %q, %v", typed, got, ok)
			}
		}
	}
	for _, typed := range []string{"", "WDJB-MJH", "WDJB-MJHTT", "WDJB-MJHA", "WDJB_MJHT", "ẞẞẞẞ", strings.Repeat("-", 100) + "WDJBMJHT"} {
		if got, ok := plainCode(typed); ok {
			t.Errorf("%q is read as %q", typed, got)
		}
	}
}

func TestANameIsAName(t *testing.T) {
	for _, name := range []string{"Agenity", "A", "7", "Şirket Aracı 2.0", "My tool (home)", strings.Repeat("a", 40)} {
		if !nameForm.MatchString(name) {
			t.Errorf("%q is refused", name)
		}
	}
	for _, name := range []string{"", " ", " Agenity", "Agenity ", "<b>", "a\nb", "ioGrid: say yes", "a\u202eb", "https://example.com/x", strings.Repeat("a", 41)} {
		if nameForm.MatchString(name) {
			t.Errorf("%q is taken", name)
		}
	}
}

func TestOneCallerDoesNotTakeThePlaceOfAnother(t *testing.T) {
	var l limiter
	now := time.Now()
	for n := range 4 {
		if got := l.allow("one", 3, now); got != (n < 3) {
			t.Fatalf("question %d: %v", n+1, got)
		}
	}
	if !l.allow("two", 3, now) || !l.allow("one", 3, now.Add(10*time.Minute)) {
		t.Fatal("another caller, or the same one ten minutes later, is refused")
	}
}
