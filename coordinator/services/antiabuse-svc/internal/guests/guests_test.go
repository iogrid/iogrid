package guests

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/filters"
)

type feed struct {
	name  string
	hosts filters.Hosts
	at    time.Time
}

func (f *feed) Name() string         { return f.name }
func (f *feed) Hosts() filters.Hosts { return f.hosts }
func (f *feed) LastSync() time.Time  { return f.at }

func TestTheListHasTheHostsOfEverySource(t *testing.T) {
	now := time.Now()
	one := &feed{"one", filters.Hosts{"203.0.113.7", "evil.example", "login.bank.example"}, now.Add(-time.Hour)}
	other := &feed{"the other", filters.Hosts{"evil.example", "www.evil.example"}, now.Add(-5 * time.Hour)}
	l := &Lists{Sources: []Feed{one, other}, Closed: []string{"closed.example"}}
	got, err := l.list(now)
	want := []string{"203.0.113.7", "evil.example", "login.bank.example", "www.evil.example"}
	if err != nil || !slices.Equal(got.Hosts, want) || !slices.Equal(got.Domains, []string{"closed.example"}) {
		t.Errorf("got %+v, %v", got, err)
	}
	if got.AgeSecs != 5*3600 {
		t.Errorf("it is %d seconds old, and its oldest source 5 hours", got.AgeSecs)
	}

	// A source that has loaded again is in the next answer.
	other.hosts, other.at = filters.Hosts{"evil.example", "new.example"}, now
	if next, err := l.list(now); err != nil || next.Hash == got.Hash || !slices.Contains(next.Hosts, "new.example") || next.AgeSecs != 3600 {
		t.Errorf("then %+v, %v", next, err)
	}
}

// A home that is open on half of what we know is worse than one that is closed for a day.
func TestWithoutOneOfThemThereIsNoList(t *testing.T) {
	now := time.Now()
	here, missing := &feed{"here", filters.Hosts{"a.example"}, now}, &feed{name: "the other"}
	for name, sources := range map[string][]Feed{
		"nothing":             nil,
		"one has not come":    {here, missing},
		"and it is the first": {missing, here},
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
	l := &Lists{Sources: []Feed{here, missing}}
	for _, want := range []int{503, 200} {
		w := httptest.NewRecorder()
		l.Handle(w, httptest.NewRequest("GET", Path, nil))
		if w.Code != want {
			t.Errorf("with %d hosts of the other: %d %s", len(missing.hosts), w.Code, w.Body)
		}
		missing.hosts, missing.at = filters.Hosts{"b.example"}, now
	}
}
