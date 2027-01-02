package guests

import (
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

type feed struct {
	urls []string
	at   time.Time
}

func (f feed) URLs() []string      { return f.urls }
func (f feed) LastSync() time.Time { return f.at }

func TestTheListHasTheHostsOfEveryFeed(t *testing.T) {
	now := time.Now()
	got, ok := Lists{
		Feeds: []Feed{
			feed{[]string{"https://login.bank.example/a", "http://login.bank.example/b", "https://evil.pages.dev/", "https://BÜCHER.example/x"}, now.Add(-5 * time.Hour)},
			feed{[]string{"http://203.0.113.7:8080/x", "https://dots.example.:443/"}, now.Add(-time.Hour)},
			// It was loaded last, and nothing came: that says nothing about the age of the others.
			feed{nil, now},
		},
		Closed: []string{"closed.example"},
	}.list(now)
	want := []string{"203.0.113.7", "dots.example", "evil.pages.dev", "login.bank.example", "xn--bcher-kva.example"}
	if !ok || !slices.Equal(got.Hosts, want) || !slices.Equal(got.Domains, []string{"closed.example"}) {
		t.Errorf("got %+v, %v", got, ok)
	}
	if got.AgeSecs != 3600 {
		t.Errorf("it is %d seconds old, want 3600", got.AgeSecs)
	}
}

// One bad page there would close it to every guest.
func TestAHostOfManyPeopleStaysOpen(t *testing.T) {
	for _, address := range []string{
		"https://docs.google.com/forms/d/x", "https://bit.ly/x", "https://github.com/x/y", "https://s3.amazonaws.com/x/y.html",
		"https://github.io/x", "https://t.me/x", "https://www.paypal.com/x",
	} {
		if got := hostOf(address); got != "" {
			t.Errorf("%s closes %s", address, got)
		}
	}
	for address, want := range map[string]string{"https://x.github.io/": "x.github.io", "https://x.s3.amazonaws.com/y": "x.s3.amazonaws.com", "https://paypal.com.evil.example/": "paypal.com.evil.example"} {
		if got := hostOf(address); got != want {
			t.Errorf("%s closes %q, want %q", address, got, want)
		}
	}
}

func TestWithoutAFeedThereIsNoList(t *testing.T) {
	for name, l := range map[string]Lists{
		"nothing":             {},
		"no feed":             {Feeds: []Feed{feed{}}, Closed: []string{"closed.example"}},
		"only what is shared": {Feeds: []Feed{feed{[]string{"https://bit.ly/x"}, time.Now()}}},
	} {
		w := httptest.NewRecorder()
		l.Handle(w, httptest.NewRequest("GET", Path, nil))
		if w.Code != 503 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	w := httptest.NewRecorder()
	Lists{Feeds: []Feed{feed{[]string{"https://evil.example/x"}, time.Now()}}}.Handle(w, httptest.NewRequest("GET", Path, nil))
	if w.Code != 200 {
		t.Errorf("with a feed: %d %s", w.Code, w.Body)
	}
}
