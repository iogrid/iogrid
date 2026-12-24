package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The key is for one address. Whoever answers there cannot send the device, and the key, elsewhere.
func TestNoRedirect(t *testing.T) {
	asked := make(chan string, 1)
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case asked <- r.Header.Get("Authorization"):
		default:
		}
	}))
	defer other.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer first.Close()
	d := newDemo(settings{url: "ws" + strings.TrimPrefix(first.URL, "http"), key: key})
	if _, err := d.connect(context.Background()); err == nil {
		t.Error("a connection by a detour")
	}
	select {
	case got := <-asked:
		t.Errorf("the other address was asked, with %q", got)
	default:
	}
}

// A program of Apple's that hangs is stopped when its time is over.
func TestStepHasALimit(t *testing.T) {
	from := time.Now()
	_, err := run(context.Background(), 50*time.Millisecond, "", "sleep", "20")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(from) > 10*time.Second {
		t.Errorf("after %s: %v", time.Since(from), err)
	}
}

// The screen program names the length of each picture. A wrong one must not take all the memory.
func TestScreenNamesALengthThatIsNone(t *testing.T) {
	for _, head := range [][]byte{{0xff, 0xff, 0xff, 0xff, 1, 1}, {0, 0, 0, 1, 1, 1}} {
		err := listen(bytes.NewReader(head), func(heard) {}, func(byte, bool, []byte) { t.Error("a picture") })
		if err == nil || !strings.Contains(err.Error(), "a picture of") {
			t.Errorf("%v: %v", head, err)
		}
	}
}
