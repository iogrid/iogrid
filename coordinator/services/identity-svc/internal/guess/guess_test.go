package guess

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestLook(t *testing.T) {
	noon := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		wrong int
		want  string
	}{{0, ""}, {99, ""}, {100, "2026-12-31 100"}, {999, "2026-12-31 100"}, {1000, "2026-12-31 1000"}, {12000, "2026-12-31 5000"}} {
		var got, text string
		w := Watch{
			Count: func(context.Context) (int, int, error) { return c.wrong, 7, nil },
			Raise: func(_ context.Context, kind, reference, words string) error {
				got, text = reference, words
				if kind != "sign_in_codes_guessed" {
					t.Errorf("kind %q", kind)
				}
				return nil
			},
		}
		if err := w.look(t.Context(), noon); err != nil || got != c.want {
			t.Errorf("%d wrong: alarm %q, want %q (%v)", c.wrong, got, c.want, err)
		}
		if got != "" && !strings.Contains(text, "7 mailboxes") {
			t.Error(text)
		}
	}
}

func TestLook_SaysWhatFails(t *testing.T) {
	no := errors.New("no")
	fails := Watch{Count: func(context.Context) (int, int, error) { return 0, 0, no }}
	if err := fails.look(t.Context(), time.Now()); !errors.Is(err, no) {
		t.Error(err)
	}
	fails = Watch{
		Count: func(context.Context) (int, int, error) { return 100, 1, nil },
		Raise: func(context.Context, string, string, string) error { return no },
	}
	if err := fails.look(t.Context(), time.Now()); !errors.Is(err, no) {
		t.Error(err)
	}
}
