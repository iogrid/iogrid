package filters_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/filters"
	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/filters/openphish"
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

// What answers in place of the feed takes the old list away from nobody.
func TestAnAnswerWithoutAnAddressIsNoFeed(t *testing.T) {
	type feed interface {
		Refresh(context.Context) error
		URLs() []string
		LastSync() time.Time
	}
	for name, c := range map[string]struct {
		open      func(url string) feed
		good, bad string
	}{
		"openphish": {func(url string) feed { return openphish.New(openphish.Options{FeedURL: url}) }, "https://evil.example/x\n", "<html>\nplease wait\n</html>"},
		"phishtank": {func(url string) feed { return phishtank.New(phishtank.Options{FeedURL: url}) }, `[{"url":"https://evil.example/x"}]`, `[]`},
	} {
		var broken atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if broken.Load() {
				_, _ = w.Write([]byte(c.bad))
				return
			}
			_, _ = w.Write([]byte(c.good))
		}))
		f := c.open(srv.URL)
		if err := f.Refresh(t.Context()); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		at := f.LastSync()
		broken.Store(true)
		if err := f.Refresh(t.Context()); !errors.Is(err, filters.ErrNoURL) {
			t.Errorf("%s: %v", name, err)
		}
		if got := f.URLs(); len(got) != 1 || got[0] != "https://evil.example/x" || !f.LastSync().Equal(at) {
			t.Errorf("%s: then it has %v of %v", name, got, f.LastSync())
		}
		srv.Close()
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
