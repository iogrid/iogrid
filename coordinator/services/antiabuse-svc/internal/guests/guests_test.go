package guests

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

type feed struct {
	name string
	urls []string
	at   time.Time
}

func (f *feed) Name() string        { return f.name }
func (f *feed) URLs() []string      { return f.urls }
func (f *feed) LastSync() time.Time { return f.at }

func TestTheListHasTheHostsOfEverySource(t *testing.T) {
	now := time.Now()
	addresses := &feed{"addresses", []string{"https://login.bank.example/a", "http://login.bank.example/b", "https://evil.pages.dev/", "https://BÜCHER.example/x", "http://203.0.113.7:8080/x", "https://dots.example.:443/"}, now.Add(-time.Hour)}
	names := &feed{"names", []string{"evil.example", "www.evil.example", "login.bank.example", "github.io"}, now.Add(-5 * time.Hour)}
	l := &Lists{Sources: []Source{{addresses, 5}, {names, 3}}, Closed: []string{"closed.example"}}
	got, err := l.list(now)
	want := []string{"203.0.113.7", "dots.example", "evil.example", "evil.pages.dev", "login.bank.example", "www.evil.example", "xn--bcher-kva.example"}
	if err != nil || !slices.Equal(got.Hosts, want) || !slices.Equal(got.Domains, []string{"closed.example"}) {
		t.Errorf("got %+v, %v", got, err)
	}
	if got.AgeSecs != 5*3600 {
		t.Errorf("it is %d seconds old, and its oldest source 5 hours", got.AgeSecs)
	}

	// A source that has loaded again is in the next answer.
	names.urls, names.at = append(names.urls, "new.example"), now
	if next, err := l.list(now); err != nil || next.Hash == got.Hash || !slices.Contains(next.Hosts, "new.example") || next.AgeSecs != 3600 {
		t.Errorf("then %+v, %v", next, err)
	}
}

// One bad page there would close it to every guest.
func TestAHostOfManyPeopleStaysOpen(t *testing.T) {
	for _, address := range []string{
		"https://docs.google.com/forms/d/x", "https://bit.ly/x", "https://github.com/x/y", "https://s3.amazonaws.com/x/y.html",
		"https://github.io/x", "https://t.me/x", "https://www.paypal.com/x", "https://paypal.com/x", "www.jotform.com", "gravatar.com", "com",
	} {
		if got := hostOf(address); got != "" {
			t.Errorf("%s closes %s", address, got)
		}
	}
	for address, want := range map[string]string{
		"https://x.github.io/": "x.github.io", "https://x.s3.amazonaws.com/y": "x.s3.amazonaws.com",
		"https://paypal.com.evil.example/": "paypal.com.evil.example", "x.pages.dev": "x.pages.dev", "www.evil.example": "www.evil.example",
	} {
		if got := hostOf(address); got != want {
			t.Errorf("%s closes %q, want %q", address, got, want)
		}
	}
}

// A list of two hundred hosts looks like one and is none.
func TestWithoutOneOfThemThereIsNoList(t *testing.T) {
	now := time.Now()
	whole := func() *feed { return &feed{"whole", []string{"a.example", "b.example", "c.example"}, now} }
	for name, sources := range map[string][]Source{
		"nothing":             nil,
		"one has not come":    {{whole(), 3}, {&feed{name: "the other"}, 3}},
		"and it is the first": {{&feed{name: "the other"}, 3}, {whole(), 3}},
		"one has too few":     {{whole(), 3}, {&feed{"the other", []string{"d.example", "https://e.example/"}, now}, 3}},
		"the same host often": {{whole(), 3}, {&feed{"the other", []string{"https://d.example/1", "https://d.example/2", "https://d.example/3"}, now}, 3}},
		"only what is shared": {{whole(), 3}, {&feed{"the other", []string{"https://bit.ly/x", "https://t.me/x", "https://youtu.be/x"}, now}, 3}},
		"nobody said how few": {{whole(), 3}, {&feed{name: "the other"}, 0}},
	} {
		l := &Lists{Sources: sources, Closed: []string{"closed.example"}}
		w := httptest.NewRecorder()
		l.Handle(w, httptest.NewRequest("GET", Path, nil))
		if w.Code != 503 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
		if _, err := l.list(now); len(sources) > 0 && (err == nil || !strings.Contains(err.Error(), "the other")) {
			t.Errorf("%s: the log says %v", name, err)
		}
	}
	shrinks := whole()
	l := &Lists{Sources: []Source{{shrinks, 3}}}
	for _, want := range []int{200, 503} {
		w := httptest.NewRecorder()
		l.Handle(w, httptest.NewRequest("GET", Path, nil))
		if w.Code != want {
			t.Errorf("with %d hosts: %d %s", len(shrinks.urls), w.Code, w.Body)
		}
		shrinks.urls, shrinks.at = shrinks.urls[:2], now.Add(time.Minute)
	}
}
