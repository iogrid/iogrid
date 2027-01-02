package phishtank

import (
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const sampleFeed = `[
  {"url": "https://malicious.example.com/login"},
  {"url": "http://evil.test/phish"},
  {"url": "HTTPS://Mixed.Case.Example/"}
]`

func TestRefreshAndLookup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleFeed))
	}))
	defer srv.Close()

	b := New(Options{FeedURL: srv.URL, Refresh: time.Hour, Least: 3})
	if err := b.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh err: %v", err)
	}
	if b.Size() != 3 {
		t.Errorf("Size = %d, want 3", b.Size())
	}

	// Exact match
	r := b.CheckURL(context.Background(), "https://malicious.example.com/login")
	if !r.Match {
		t.Errorf("expected match for known phish URL; got %+v", r)
	}
	// Trailing slash normalised
	r = b.CheckURL(context.Background(), "https://mixed.case.example/")
	if !r.Match {
		t.Errorf("expected match (case + trailing slash normalised); got %+v", r)
	}
	// Miss
	r = b.CheckURL(context.Background(), "https://benign.example.com/")
	if r.Match {
		t.Errorf("expected no match for benign URL; got %+v", r)
	}
}

func TestRefresh_HTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	b := New(Options{FeedURL: srv.URL, Least: 3})
	if err := b.Refresh(context.Background()); err == nil {
		t.Fatal("Refresh should fail on 500")
	}
}

func TestCheckDomain_BeforeTheFeedHasCome(t *testing.T) {
	b := New(Options{FeedURL: "http://unused"})
	r := b.CheckDomain(context.Background(), "anything")
	if r.Match {
		t.Errorf("CheckDomain matches without a feed")
	}
}

func TestDisable_ShortCircuits(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(sampleFeed))
	}))
	defer srv.Close()
	b := New(Options{FeedURL: srv.URL, Least: 3})
	if err := b.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	b.Disable()
	r := b.CheckURL(context.Background(), "https://malicious.example.com/login")
	if r.Match || b.CheckDomain(context.Background(), "malicious.example.com").Match {
		t.Errorf("disabled backend should never match")
	}
}

// Without a key PhishTank has only the packed file, and it says when that was written.
func TestThePackedFeedIsAsOldAsItSays(t *testing.T) {
	var packed bytes.Buffer
	zip := gzip.NewWriter(&packed)
	_, _ = zip.Write([]byte(sampleFeed))
	_ = zip.Close()
	written := time.Now().Add(-3 * time.Hour).UTC().Truncate(time.Second)
	says, body := written, packed.Bytes()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Last-Modified", says.Format(http.TimeFormat))
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	b := New(Options{FeedURL: srv.URL, Least: 3})
	if err := b.Refresh(t.Context()); err != nil || b.Size() != 3 || !b.LastSync().Equal(written) {
		t.Fatalf("%v: %d addresses of %v, want 3 of %v", err, b.Size(), b.LastSync(), written)
	}
	for name, bad := range map[string][]byte{
		"half of it, packed":    packed.Bytes()[:packed.Len()/2],
		"half of it":            []byte(sampleFeed[:len(sampleFeed)-2]),
		"something else, in {}": []byte(`{"url":"https://evil.example/"}`),
		"a page":                []byte("<html>please wait</html>"),
	} {
		body = bad
		if err := b.Refresh(t.Context()); err == nil || b.Size() != 3 || !b.LastSync().Equal(written) {
			t.Errorf("%s: %v, %d addresses of %v", name, err, b.Size(), b.LastSync())
		}
	}
	// A date to come makes nothing young.
	says, body = time.Now().Add(time.Hour).UTC(), packed.Bytes()
	if err := b.Refresh(t.Context()); err != nil || b.LastSync().After(time.Now()) {
		t.Errorf("%v: it was written at %v", err, b.LastSync())
	}
}
