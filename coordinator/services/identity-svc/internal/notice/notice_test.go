package notice

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type call struct {
	method, path, body string
	header             http.Header
}

// service stands in for the notification service: it gives each call the next answer,
// and the last one again and again. An answer of 0 is none: the connection breaks.
type service struct {
	*Client
	mu        sync.Mutex
	calls     []call
	tokenFile string
}

type says struct {
	status int
	body   string
}

func newService(t *testing.T, answers ...says) *service {
	t.Helper()
	s := &service{tokenFile: filepath.Join(t.TempDir(), "token")}
	s.token(t, "first.pod-token\n")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.calls = append(s.calls, call{r.Method, r.URL.Path, string(body), r.Header})
		next := answers[min(len(s.calls), len(answers))-1]
		if next.status == 0 {
			panic(http.ErrAbortHandler)
		}
		w.Header().Set("Location", "/somewhere-else")
		w.WriteHeader(next.status)
		_, _ = io.WriteString(w, next.body)
	}))
	t.Cleanup(server.Close)
	var err error
	if s.Client, err = New(server.URL+"/", s.tokenFile); err != nil {
		t.Fatal(err)
	}
	s.again = time.Millisecond
	return s
}

// seen gives the calls until now. A call that was cut off ends without a word, so nothing but the lock puts
// what comes next after it.
func (s *service) seen() []call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

func (s *service) token(t *testing.T, text string) {
	t.Helper()
	if err := os.WriteFile(s.tokenFile, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

var unknown = says{404, `{"error":"not-found","message":"There is no such notice."}`}

func TestReady(t *testing.T) {
	for name, c := range map[string]struct {
		answers []says
		good    bool
		calls   int
	}{
		"it knows us":                          {[]says{unknown}, true, 1},
		"the network of a new pod":             {[]says{{}, unknown}, true, 2},
		"it starts just now":                   {[]says{{503, `{"error":"unavailable"}`}, unknown}, true, 2},
		"it is away":                           {[]says{{}}, false, 2},
		"it does not take our token":           {[]says{{401, `{"error":"unauthenticated"}`}}, false, 1},
		"another program at this address":      {[]says{{404, `404 page not found`}}, false, 1},
		"something that says yes to all calls": {[]says{{200, `{}`}}, false, 1},
		"it sends us elsewhere":                {[]says{{307, ``}}, false, 1},
	} {
		t.Run(name, func(t *testing.T) {
			s := newService(t, c.answers...)
			err := s.Ready(context.Background())
			if (err == nil) != c.good || len(s.seen()) != c.calls {
				t.Fatalf("after %d calls: %v; want %v after %d", len(s.seen()), err, c.good, c.calls)
			}
			for _, got := range s.seen() {
				if got.method != "GET" || got.path != "/v1/notices/00000000000000000000000000" || got.body != "" ||
					got.header.Get("Authorization") != "Bearer first.pod-token" {
					t.Errorf("the call was %+v", got)
				}
			}
		})
	}
}

// A service that takes the call and says nothing: somebody waits for this answer.
func TestReadyDoesNotHang(t *testing.T) {
	stop := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-stop }))
	defer server.Close()
	defer close(stop)
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte("t"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := New(server.URL, file)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := c.Ready(context.Background()); err == nil || time.Since(start) > 8*time.Second {
		t.Errorf("%v after %s", err, time.Since(start))
	}
}

func TestSendCode(t *testing.T) {
	const code, to = "012345", "ann@example.org"
	s := newService(t, says{}, says{202, `{"id":"01JFZ8Q3A1V7H2N5P8S4D6E9GK","state":"sent"}`})
	if err := s.SendCode(context.Background(), to, code, 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	if len(s.seen()) != 2 || s.seen()[0].body != s.seen()[1].body {
		t.Fatalf("the second try is not the same: %+v", s.seen())
	}
	key := s.seen()[0].header.Get("Idempotency-Key")
	if !regexp.MustCompile(`^[0-7][0-9A-HJKMNP-TV-Z]{25}$`).MatchString(key) || s.seen()[1].header.Get("Idempotency-Key") != key {
		t.Errorf("the names of the two tries: %q and %q", key, s.seen()[1].header.Get("Idempotency-Key"))
	}
	if got := s.seen()[1]; got.method != "POST" || got.path != "/v1/notices" || got.header.Get("Content-Type") != "application/json" ||
		got.header.Get("Prefer") != "wait=10" || got.header.Get("Authorization") != "Bearer first.pod-token" {
		t.Errorf("the call was %+v", got)
	}
	var sent struct {
		Notice    string
		To        map[string]string
		Language  string
		Values    map[string]any
		ExpiresAt time.Time
	}
	d := json.NewDecoder(strings.NewReader(s.seen()[1].body))
	d.DisallowUnknownFields() // so does the service
	if err := d.Decode(&sent); err != nil {
		t.Fatal(err)
	}
	if sent.Notice != "sign-in-code" || len(sent.To) != 1 || sent.To["mail"] != to || sent.Language != "en" ||
		len(sent.Values) != 2 || sent.Values["code"] != code || sent.Values["validMinutes"] != 10.0 {
		t.Errorf("sent: %s", s.seen()[1].body)
	}
	if left := time.Until(sent.ExpiresAt); left < 9*time.Minute || left > 10*time.Minute {
		t.Errorf("it ends in %s", left)
	}

	// Kubernetes puts a new token there every few minutes.
	s.token(t, "second.token")
	_ = s.SendCode(context.Background(), to, code, 10*time.Minute)
	last := s.seen()[len(s.seen())-1]
	if last.header.Get("Authorization") != "Bearer second.token" || last.header.Get("Idempotency-Key") == key {
		t.Errorf("the next mail has the token %q and the name of the first: %v", last.header.Get("Authorization"), last.header.Get("Idempotency-Key") == key)
	}
}

func TestSendCodeFails(t *testing.T) {
	const code, to = "012345", "ann@example.org"
	for name, c := range map[string]struct {
		token string
		says  says
		want  string
	}{
		"the mail was refused":    {"t", says{202, `{"id":"01J","state":"failed","reason":"recipient-refused"}`}, "01J was not sent: recipient-refused"},
		"the mail server is away": {"t", says{202, `{"id":"01J","state":"queued"}`}, "01J still waits"},
		"too many":                {"t", says{429, `{"error":"quota-exceeded"}`}, "429 quota-exceeded"},
		"no answer twice":         {"t", says{}, "no answer"},
		"words that are none":     {"t", says{422, `{"error":"no code 012345 for ann@example.org"}`}, "422 (no word)"},
		"it sends us elsewhere":   {"t", says{307, ``}, "307"},
		"no token":                {"", says{202, `{"state":"sent"}`}, "no token in it"},
		"a file that is no token": {"s3cret\nX-Other: 1", says{202, `{"state":"sent"}`}, "no token in it"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newService(t, c.says)
			s.token(t, c.token)
			err := s.SendCode(context.Background(), to, code, 10*time.Minute)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("%v, want %q", err, c.want)
			}
			for _, secret := range []string{code, to, "s3cret"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("the log would have %q: %v", secret, err)
				}
			}
		})
	}
}

// The service refuses an address with letters outside ASCII (invalid-recipient).
func TestSendCodeToADomainWithLetters(t *testing.T) {
	s := newService(t, says{202, `{"id":"01J","state":"sent"}`})
	if err := s.SendCode(context.Background(), "ann@b\u00fccher.example", "012345", 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	if body := s.seen()[0].body; !strings.Contains(body, `"ann@xn--bcher-kva.example"`) {
		t.Errorf("sent: %s", body)
	}
}

func TestNew(t *testing.T) {
	for address, good := range map[string]bool{
		"http://notices.example:8080": true, "https://notices.example/": true,
		"": false, "notices.example:8080": false, "ftp://notices.example": false, "http://": false,
		"http://user:password@notices.example": false, "http://notices.example/?a=b": false,
	} {
		if _, err := New(address, "/t"); (err == nil) != good {
			t.Errorf("%q: %v", address, err)
		} else if err != nil && strings.Contains(err.Error(), "password") {
			t.Errorf("the log would have the password: %v", err)
		}
	}
}
