package destroylist

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/filters"
)

const good = "# Destroylist - Primary Active | plain | 124,947 domains | 2027-01-01 20:15 UTC\n# https://list.example\n\nevil.example\nwww.bad.example\r\n"

func TestItIsAsOldAsItsFirstLineSays(t *testing.T) {
	says, code := good, http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(says))
	}))
	defer srv.Close()
	f := New(Options{FeedURL: srv.URL, Least: 2})
	if !f.LastSync().IsZero() || len(f.Hosts()) != 0 {
		t.Fatal("it has something before it is loaded")
	}
	if err := f.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	same := func(after string) {
		t.Helper()
		want := time.Date(2027, 1, 1, 20, 15, 0, 0, time.UTC)
		if now := time.Now(); want.After(now) {
			want = now // a clock that is behind
		}
		if got := f.LastSync(); want.Sub(got).Abs() > time.Minute || !slices.Equal(f.Hosts(), filters.Hosts{"evil.example", "www.bad.example"}) {
			t.Errorf("after %s: %v of %v", after, f.Hosts(), got)
		}
	}
	same("it has come")
	for after, bad := range map[string]string{
		"a page":                 "<html>\nplease wait\n</html>",
		"nothing":                "",
		"names without a date":   "evil.example\nother.example\n",
		"a date without a name":  "# Destroylist | 2027-01-01 20:15 UTC\n\n",
		"one name too few":       "# Destroylist | 2027-01-02 20:15 UTC\nevil.example\nevil.example\nbit.ly\n",
		"a line that never ends": good + string(make([]byte, 1<<20)),
	} {
		says = bad
		if err := f.Refresh(t.Context()); err == nil {
			t.Errorf("%s is a list", after)
		}
		same(after)
	}
	says, code = good+"other.example\n", http.StatusBadGateway
	if err := f.Refresh(t.Context()); err == nil {
		t.Error("an answer that is an error is a list")
	}
	same("an error")
	srv.Close()
	if err := f.Refresh(t.Context()); err == nil {
		t.Error("no answer is a list")
	}
	same("no answer")
}

// Nobody makes an old list young by a date that is still to come.
func TestADateToComeIsNow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("# Destroylist | 2999-01-01 00:00 UTC\nevil.example\n"))
	}))
	defer srv.Close()
	f := New(Options{FeedURL: srv.URL, Least: 1})
	if err := f.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := time.Since(f.LastSync()); got < 0 || got > time.Minute {
		t.Errorf("it is %v old", got)
	}
}
