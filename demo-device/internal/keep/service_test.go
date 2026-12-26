package keep_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/keep"
	"github.com/iogrid/iogrid/demo-device/internal/keep/madeup"
)

// quick makes the pauses of a test short, and gives a phone with an opening.
func quick(t *testing.T) (*madeup.Service, *keep.Service) {
	t.Helper()
	pauses, begins, silence, answer := keep.Pauses, keep.Beginning, keep.Silence, keep.Answer
	keep.Pauses, keep.Beginning, keep.Silence, keep.Answer = []time.Duration{time.Millisecond, 5 * time.Millisecond}, time.Second, 400*time.Millisecond, 400*time.Millisecond
	t.Cleanup(func() { keep.Pauses, keep.Beginning, keep.Silence, keep.Answer = pauses, begins, silence, answer })
	service := madeup.New()
	t.Cleanup(service.Close)
	return service, opened(t, service)
}

func opened(t *testing.T, service *madeup.Service) *keep.Service {
	t.Helper()
	s, err := keep.New(service.Open())
	must(t, err)
	return s
}

func aPackage(t *testing.T, content string) string {
	at := filepath.Join(t.TempDir(), "package")
	must(t, os.WriteFile(at, []byte(content), 0o600))
	return at
}

var its = keep.Head{Recipe: "android-1", System: "34"}

func soon() time.Time { return time.Now().Add(2 * time.Second) }

func calls(service *madeup.Service, from int) string {
	return strings.Join(service.Calls()[from:], ", ")
}

func TestOpenings(t *testing.T) {
	service, s := quick(t)
	must(t, s.Begin(t.Context()))
	if s.Data != nil || s.Every != 300 || s.Ends != 600 || s.Most != 1<<30 {
		t.Errorf("a new phone: %+v", s.Terms)
	}
	must(t, s.Save(t.Context(), s.Number(aPackage(t, "one"), its), soon(), 0))
	must(t, s.Save(t.Context(), s.Number(aPackage(t, "two"), its), soon(), 100_000))
	must(t, s.Done(t.Context(), soon(), "", nil))
	if service.Done() != `{"last_save":2}` {
		t.Errorf("the last word: %s", service.Done())
	}
	s = opened(t, service)
	must(t, s.Begin(t.Context()))
	if s.Data == nil || s.Data.Version != 2 || s.Data.Recipe != "android-1" || s.Data.System != "34" {
		t.Errorf("the next opening: %+v", s.Data)
	}
	to := aPackage(t, "something that is longer than the package")
	must(t, s.Fetch(t.Context(), to))
	if raw, err := os.ReadFile(to); err != nil || string(raw) != "two" {
		t.Errorf("it gets %q, %v", raw, err)
	}
	must(t, s.Done(t.Context(), soon(), keep.Unreadable, nil))
	if service.Done() != `{"last_save":0,"why":"unreadable"}` {
		t.Errorf("the last word: %s", service.Done())
	}
}

// Each of these is tried again, and in the end it counts once.
func TestTriesAgain(t *testing.T) {
	for name, fault := range map[string]madeup.Fault{
		"no answer": {Cut: true}, "an answer that is lost": {Lost: true}, "busy": {Status: 429}, "too slow": {Status: 408}, "broken": {Status: 500},
		"away": {Status: 502}, "not yet": {Status: 503}, "late": {Status: 504}, "full": {Status: 507}, "it hangs": {After: 20 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			service, _ := quick(t)
			service.Keep(madeup.Version{Recipe: "android-1", System: "34", Package: []byte("before")})
			s := opened(t, service)
			for _, call := range []string{"POST /begin", "GET /data", "PUT /data", "POST /done"} {
				service.Fails(call, fault, fault)
			}
			must(t, s.Begin(t.Context()))
			to, begun := aPackage(t, ""), time.Now()
			must(t, s.Fetch(t.Context(), to))
			if long := time.Since(begun); long > 10*time.Second {
				t.Errorf("a service that says nothing holds it for %v", long)
			}
			if raw, _ := os.ReadFile(to); string(raw) != "before" {
				t.Errorf("it gets %q", raw)
			}
			must(t, s.Save(t.Context(), s.Number(aPackage(t, strings.Repeat("after", 9999)), its), time.Now().Add(5*time.Second), 0))
			must(t, s.Done(t.Context(), time.Now().Add(5*time.Second), "", nil))
			if all := service.Versions(); len(all) != 2 || !bytes.HasPrefix(all[1].Package, []byte("after")) || service.Done() != `{"last_save":1}` {
				t.Errorf("%d versions, %s", len(all), service.Done())
			}
		})
	}
}

// The service can answer before the end of a package has been read here. Then the line still reads it when the call is over, and may use
// nothing that others change. Only -race sees it.
func TestReadsOnAfterTheAnswer(t *testing.T) {
	service, s := quick(t)
	must(t, s.Begin(t.Context()))
	service.Fails("PUT /data", madeup.Fault{Status: 507})
	body := lateEnd{strings.NewReader(strings.Repeat("a", 50_000)), make(chan struct{})}
	begun := time.Now()
	if err := s.Puts(t.Context(), body, 50_000); err == nil || time.Since(begun) > time.Second {
		t.Fatalf("no early answer: %v after %v", err, time.Since(begun))
	}
	close(body.over)
	keep.Silence, keep.Answer = 401*time.Millisecond, 401*time.Millisecond
	time.Sleep(50 * time.Millisecond) // it reads the end now
}

type lateEnd struct {
	io.Reader
	over chan struct{}
}

func (l lateEnd) Read(b []byte) (int, error) {
	n, err := l.Reader.Read(b)
	if err == io.EOF {
		select {
		case <-l.over:
		case <-time.After(2 * time.Second):
		}
	}
	return n, err
}

// And with each of these there is no sense in another try.
func TestStops(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 405, 409, 410, 411, 418, 301} {
		service, s := quick(t)
		must(t, s.Begin(t.Context()))
		from := len(service.Calls())
		service.Fails("PUT /data", madeup.Fault{Status: status})
		err := s.Save(t.Context(), s.Number(aPackage(t, "x"), its), soon(), 0)
		var refused *keep.Refused
		if !errors.As(err, &refused) || refused.Status != status || !keep.Stops(err) || len(service.Calls()) != from+1 {
			t.Errorf("%d: %v after %s", status, err, calls(service, from))
		}
		if len(service.Versions()) != 0 || s.Counts() != 0 {
			t.Error("it counts")
		}
	}
	service, s := quick(t)
	service.Most = 10
	must(t, s.Begin(t.Context()))
	from := len(service.Calls())
	if err := s.Save(t.Context(), s.Number(aPackage(t, "far too long"), its), soon(), 0); !errors.Is(err, keep.ErrTooLarge) || len(service.Calls()) != from {
		t.Errorf("too large, and sent all the same: %v, %s", err, calls(service, from))
	}
	service.Fails("PUT /data", madeup.Fault{Status: 413})
	if err := s.Save(t.Context(), s.Number(aPackage(t, "short"), its), soon(), 0); !errors.Is(err, keep.ErrTooLarge) || keep.Stops(err) {
		t.Errorf("too large for the service: %v", err)
	}
	service.Fails("PUT /data", madeup.Fault{Status: 503}, madeup.Fault{Status: 503}, madeup.Fault{Status: 503}, madeup.Fault{Status: 503}, madeup.Fault{Status: 503})
	if err := s.Save(t.Context(), s.Number(aPackage(t, "short"), its), time.Now().Add(8*time.Millisecond), 0); err == nil || keep.Stops(err) {
		t.Errorf("it is late, and that is not the end of all saves: %v", err)
	}
}

// Two machines for one phone: the older one cannot spoil what the newer one has, whenever it comes back.
func TestOldOpening(t *testing.T) {
	service, old := quick(t)
	must(t, old.Begin(t.Context()))
	must(t, old.Save(t.Context(), old.Number(aPackage(t, "old"), its), soon(), 0))
	late := old.Number(aPackage(t, "late"), its)
	next := opened(t, service)
	must(t, next.Begin(t.Context()))
	must(t, next.Save(t.Context(), next.Number(aPackage(t, "new"), its), soon(), 0))
	var refused *keep.Refused
	if err := old.Save(t.Context(), late, soon(), 0); !errors.As(err, &refused) || refused.Code != "not_newest" {
		t.Errorf("the old one saves: %v", err)
	}
	if err := old.Done(t.Context(), soon(), "", nil); err == nil {
		t.Error("the old one ends the new one")
	}
	if all := service.Versions(); len(all) != 2 || string(all[1].Package) != "new" {
		t.Errorf("%d versions", len(all))
	}
	// The key of the order opens nothing a second time, for an app that has read it.
	address, key := service.Open()
	mine, err := keep.New(address, key)
	must(t, err)
	must(t, mine.Begin(t.Context()))
	thief, err := keep.New(address, key)
	must(t, err)
	if err := thief.Begin(t.Context()); !errors.As(err, &refused) || refused.Code != "key_spent" {
		t.Errorf("the key is good for two: %v", err)
	}
}

func TestFetchWrong(t *testing.T) {
	service, _ := quick(t)
	service.Keep(madeup.Version{Recipe: "android-1", System: "34", Package: []byte("the data of the phone")})
	s := opened(t, service)
	must(t, s.Begin(t.Context()))
	to := aPackage(t, "")
	service.Fails("GET /data", madeup.Fault{Wrong: true}, madeup.Fault{Cut: true})
	must(t, s.Fetch(t.Context(), to)) // the line, and the next time it is right
	from := len(service.Calls())
	service.Fails("GET /data", slices.Repeat([]madeup.Fault{{Wrong: true}}, 3)...)
	if err := s.Fetch(t.Context(), to); !errors.Is(err, keep.ErrUnreadable) || len(service.Calls()) != from+3 {
		t.Errorf("wrong again and again: %v after %s", err, calls(service, from))
	}
	service.Fails("GET /data", slices.Repeat([]madeup.Fault{{Status: 503}}, 999)...)
	begun := time.Now()
	if err := s.Fetch(t.Context(), to); err == nil || errors.Is(err, keep.ErrUnreadable) || time.Since(begun) > 5*time.Second {
		t.Errorf("a service that is away for good is no fault of the data: %v", err)
	}
}

func TestEnds(t *testing.T) {
	service, s := quick(t)
	must(t, s.Begin(t.Context()))
	service.Fails("PUT /data", madeup.Fault{After: time.Minute})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	begun := time.Now()
	if err := s.Save(ctx, s.Number(aPackage(t, "x"), its), time.Now().Add(time.Hour), 0); !errors.Is(err, context.DeadlineExceeded) || time.Since(begun) > 5*time.Second {
		t.Errorf("a save that nobody waits for: %v after %v", err, time.Since(begun))
	}
	// 40 KB at 400 kbit/s are 0.8 s, less what goes at once.
	begun = time.Now()
	must(t, s.Save(t.Context(), s.Number(aPackage(t, strings.Repeat("x", 40_000)), its), soon(), 400))
	if long := time.Since(begun); long < 400*time.Millisecond {
		t.Errorf("a save beside the pictures takes all of the line: %v", long)
	}
}

func TestAddress(t *testing.T) {
	for _, wrong := range []string{"", "phones", "http://example.org/v1", "ftp://127.0.0.1/", "https://", "https://example.org/v1?x=1", "https://example.org/#x"} {
		if _, err := keep.New(wrong, "key"); err == nil {
			t.Errorf("%q is taken", wrong)
		}
	}
	s, err := keep.New("https://nobody.invalid/v1", "key")
	must(t, err)
	pauses, begins := keep.Pauses, keep.Beginning
	keep.Pauses, keep.Beginning = []time.Duration{time.Millisecond}, 0
	defer func() { keep.Pauses, keep.Beginning = pauses, begins }()
	if err := s.Begin(t.Context()); err == nil || strings.Contains(err.Error(), "nobody.invalid") || strings.Contains(err.Error(), "key") {
		t.Errorf("the log of the order says: %v", err)
	}
	// A key goes to nobody else, also when a proxy says so with the code that a browser follows.
	asked := make(chan string, 9)
	other := madeup.New()
	defer other.Close()
	other.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- r.URL.Path
		if r.URL.Path != "/elsewhere" {
			http.Redirect(w, r, "/elsewhere", http.StatusSeeOther)
		}
	})
	s, err = keep.New(other.URL, "key")
	must(t, err)
	if err := s.Begin(t.Context()); err == nil || len(asked) != 1 {
		t.Errorf("it goes on elsewhere: %v, %d calls", err, len(asked))
	}
}
