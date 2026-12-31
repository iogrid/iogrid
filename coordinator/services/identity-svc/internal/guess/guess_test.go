package guess

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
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

// What billing-svc reads (internal/server/credit.go, raise), and nothing that says who.
func TestBilling(t *testing.T) {
	status := http.StatusOK
	var names []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || r.Method != http.MethodPost || r.URL.Path != "/v1/alarms" ||
			r.Header.Get("Authorization") != "Bearer token" {
			t.Errorf("%s %s %v", r.Method, r.URL, err)
		}
		names = names[:0]
		for name := range in {
			names = append(names, name)
		}
		slices.Sort(names)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	raise := Billing(srv.URL, "token")
	if err := raise(t.Context(), "k", "r", "t"); err != nil || !slices.Equal(names, []string{"kind", "reference", "text"}) {
		t.Errorf("%v %v", names, err)
	}
	status = http.StatusServiceUnavailable
	if raise(t.Context(), "k", "r", "t") == nil {
		t.Error("an alarm that was not taken counts as taken")
	}
}
