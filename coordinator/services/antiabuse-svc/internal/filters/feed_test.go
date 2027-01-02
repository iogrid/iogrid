package filters_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/filters"
	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/filters/destroylist"
	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/filters/phishtank"
)

func TestAFeedThatFailsIsAskedAgainSoon(t *testing.T) {
	var log bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(before)
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		began, asked := time.Now(), []time.Duration{}
		go filters.KeepFresh(ctx, "a feed", 6*time.Hour, 5*time.Minute, func(context.Context) error {
			if asked = append(asked, time.Since(began)); len(asked) < 3 {
				return errors.New("no way")
			}
			return nil
		})
		time.Sleep(7 * time.Hour)
		cancel()
		synctest.Wait()
		if len(asked) != 4 || asked[1] != 5*time.Minute || asked[2] != 10*time.Minute || asked[3] != 6*time.Hour+10*time.Minute {
			t.Errorf("asked at %v", asked)
		}
	})
	if got := strings.Count(log.String(), "no way"); got != 2 {
		t.Errorf("the log speaks of %d failures, want 2: %s", got, &log)
	}
}

// The address of PhishTank has our key in it, and the error goes into the log.
func TestTheKeyIsNotInTheError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	err := phishtank.New(phishtank.Options{FeedURL: srv.URL + "/data/a-key/online-valid.json"}).Refresh(t.Context())
	if err == nil || strings.Contains(err.Error(), "a-key") {
		t.Errorf("got %v", err)
	}
}

// What is not the whole list takes the one from before away from nobody, and is none where there is no other. Without a
// number in its options each list asks for as many hosts as it is known to have.
func TestAListThatIsTooShortIsNone(t *testing.T) {
	type feed interface {
		filters.Backend
		Refresh(context.Context) error
		Start(context.Context)
		Disable()
		Hosts() filters.Hosts
		LastSync() time.Time
	}
	for name, c := range map[string]struct {
		open                    func(url string, least int, open ...string) feed
		before, row, mid, after string
		least                   int
		// fill is nothing in that list, and as many bytes of it as there can be.
		fill      string
		mostBytes int
	}{
		"phishtank": {func(url string, least int, open ...string) feed {
			return phishtank.New(phishtank.Options{FeedURL: url, Least: least, Open: open})
		}, "[", `{"url":"https://h%d.example/x"}`, ",", "]", 3_000, " ", 64 << 20},
		"destroylist": {func(url string, least int, open ...string) feed {
			return destroylist.New(destroylist.Options{FeedURL: url, Least: least, Open: open})
		}, "# Destroylist | 1 domains | 2027-01-01 20:15 UTC\n", "h%d.example", "\n", "\n", 30_000, "#\n", 8 << 20},
	} {
		var hosts atomic.Int64
		fill := ""
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			rows := make([]string, hosts.Load())
			for i := range rows {
				rows[i] = fmt.Sprintf(c.row, i)
			}
			_, _ = fmt.Fprint(w, c.before+fill+strings.Join(rows, c.mid)+c.after)
		}))
		f := c.open(srv.URL, 0)
		closed := func() bool {
			return f.CheckURL(t.Context(), "https://h7.example:443/").Match && f.CheckDomain(t.Context(), "h7.example").Match
		}
		hosts.Store(int64(c.least) - 1)
		if err := f.Refresh(t.Context()); err == nil || len(f.Hosts()) != 0 || !f.LastSync().IsZero() || closed() {
			t.Errorf("%s: with one host too few it has %d: %v", name, len(f.Hosts()), err)
		}
		hosts.Store(int64(c.least))
		if err := f.Refresh(t.Context()); err != nil || len(f.Hosts()) != c.least || !closed() {
			t.Errorf("%s: with %d hosts it has %d: %v", name, c.least, len(f.Hosts()), err)
		}
		at := f.LastSync()
		for _, few := range []int64{0, 1, int64(c.least) - 1} {
			hosts.Store(few)
			if err := f.Refresh(t.Context()); err == nil || len(f.Hosts()) != c.least || !f.LastSync().Equal(at) || !closed() {
				t.Errorf("%s: after an answer with %d hosts it has %d of %v: %v", name, few, len(f.Hosts()), f.LastSync(), err)
			}
		}
		if f = c.open(srv.URL, 1); f.Refresh(t.Context()) != nil {
			t.Errorf("%s: a test cannot ask for less", name)
		}
		// Nor one that is too long: of too many addresses, or of too many bytes.
		hosts.Store(filters.Most)
		if err := f.Refresh(t.Context()); err != nil || len(f.Hosts()) != filters.Most {
			t.Errorf("%s: with the most that it can have it has %d: %v", name, len(f.Hosts()), err)
		}
		f = c.open(srv.URL, 1)
		hosts.Store(filters.Most + 1)
		if err := f.Refresh(t.Context()); !errors.Is(err, filters.ErrTooMany) || len(f.Hosts()) != 0 {
			t.Errorf("%s: with one too many it has %d: %v", name, len(f.Hosts()), err)
		}
		hosts.Store(int64(c.least) - 1)
		fill = strings.Repeat(c.fill, c.mostBytes/len(c.fill)+1)
		if err := f.Refresh(t.Context()); err == nil || !strings.Contains(err.Error(), "longer than") || len(f.Hosts()) != 0 {
			t.Errorf("%s: with too many bytes it has %d: %v", name, len(f.Hosts()), err)
		}
		fill = ""
		// What the operator opens, and a list that is switched off.
		f = c.open(srv.URL, 1, "h7.example")
		if err := f.Refresh(t.Context()); err != nil || closed() || f.CheckURL(t.Context(), "https://h7.example/x").Match || len(f.Hosts()) != c.least-2 {
			t.Errorf("%s: h7.example is opened, and it has %d: %v", name, len(f.Hosts()), err)
		}
		f = c.open(srv.URL, 1)
		f.Disable()
		asked := srv.Config.Handler
		srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("%s is switched off, and it is loaded", name)
			asked.ServeHTTP(w, r)
		})
		if f.Start(t.Context()); f.Enabled() || closed() {
			t.Errorf("%s is switched off, and it closes", name)
		}
		time.Sleep(50 * time.Millisecond)
		srv.Close()
	}
}
