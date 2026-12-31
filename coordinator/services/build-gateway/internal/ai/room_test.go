package ai

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

// Somebody with a key of the website begins the largest bodies and sends nothing more. The others do not notice it.
func TestABodyThatDoesNotComeTakesNoRoom(t *testing.T) {
	w := newWorld(t, "gpt-oss-20b", answers)
	const stranger = "a-key-from-the-website-of-a-stranger"
	w.door.OnlyOn["33333333-3333-4333-8333-333333333333"] = []string{"pc-1"}
	w.door.Customers.(*auth.StaticValidator).Add(stranger, auth.Identity{WorkspaceID: "33333333-3333-4333-8333-333333333333", KeyName: "44444444-4444-4444-8444-444444444444"})
	for _, head := range []string{
		"audio/transcriptions HTTP/1.1\r\nContent-Type: multipart/form-data; boundary=x\r\nTransfer-Encoding: chunked",
		"audio/transcriptions HTTP/1.1\r\nContent-Type: multipart/form-data; boundary=x\r\nTransfer-Encoding: chunked",
		"audio/transcriptions HTTP/1.1\r\nContent-Type: multipart/form-data; boundary=x\r\nContent-Length: 26000000",
		"audio/transcriptions HTTP/1.1\r\nContent-Type: multipart/form-data; boundary=x\r\nContent-Length: 26000000",
		"chat/completions HTTP/1.1\r\nContent-Type: application/json\r\nContent-Length: 8000000",
	} {
		c, err := net.Dial("tcp", strings.TrimPrefix(w.url, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		if _, err := fmt.Fprint(c, "POST /v1/ai/"+head+"\r\nHost: x\r\nAuthorization: Bearer "+stranger+"\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(200 * time.Millisecond) // until the door reads them
	resp := w.ask("")
	said, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("another customer gets %d %s", resp.StatusCode, said)
	}
}

// whatIsKept is a sound of 20 MB that looks, while it is read, at how much the door keeps.
type whatIsKept struct {
	door *Door
	left int
	most int64
}

func (k *whatIsKept) Read(p []byte) (int, error) {
	k.door.mu.Lock()
	k.most = max(k.most, k.door.bytes)
	k.door.mu.Unlock()
	if k.left == 0 {
		return 0, io.EOF
	}
	n := min(k.left, len(p))
	k.left -= n
	return n, nil
}

// Of a customer without a computer, or without credit, nothing is kept: the answer is no, whatever the call says.
func TestWhoGetsNoAnswerTakesNoRoom(t *testing.T) {
	own := func(w *world) {
		w.door.Computer = func(context.Context, string) (Computer, error) { return Computer{Owner: "U", Checked: true}, nil }
	}
	for name, c := range map[string]struct {
		change func(*world)
		status int // 0: it is read
		code   string
	}{
		"has credit":         {func(*world) {}, 0, ""},
		"no computer":        {func(w *world) { w.door.OnlyOn = nil }, http.StatusServiceUnavailable, "model_not_ready"},
		"no credit":          {func(w *world) { w.has = credit.Account{} }, http.StatusPaymentRequired, "insufficient_credit"},
		"all of it is held":  {func(w *world) { w.has = credit.Account{Reserved: 1} }, http.StatusTooManyRequests, "credit_in_use"},
		"stopped":            {func(w *world) { w.has.Frozen = true }, http.StatusForbidden, "account_frozen"},
		"nobody can say it":  {func(w *world) { w.silent = errors.New("no answer") }, http.StatusServiceUnavailable, "try_again_later"},
		"no credit, own pc":  {func(w *world) { w.has = credit.Account{}; own(w) }, 0, ""},
		"no credit, a given": {func(w *world) { w.has = credit.Account{}; given(w) }, 0, ""},
	} {
		for _, path := range []string{"chat/completions", "audio/transcriptions", "audio/speech"} {
			w := newWorld(t, "gpt-oss-20b", answers)
			c.change(w)
			r := chi.NewRouter()
			w.door.Mount(r)
			sound := &whatIsKept{door: w.door, left: 20 << 20}
			ask := httptest.NewRequest(http.MethodPost, "/v1/ai/"+path, io.MultiReader(strings.NewReader("--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a\"\r\n\r\n"), sound))
			ask.Header.Set("Authorization", "Bearer "+aKey)
			ask.Header.Set("Content-Type", "multipart/form-data; boundary=x")
			got := httptest.NewRecorder()
			r.ServeHTTP(got, ask)
			if (sound.most > 0) != (c.status == 0) || c.status != 0 && (got.Code != c.status || !strings.Contains(got.Body.String(), `"`+c.code+`"`)) {
				t.Errorf("%s, %s: %d %s, and %d bytes were kept", name, path, got.Code, got.Body, sound.most)
			}
		}
	}
}

// given makes the key one that the operator has given out.
func given(w *world) {
	w.door.Customers.(*auth.StaticValidator).Add(aKey, auth.Identity{WorkspaceID: workspace, UserID: "u", KeyName: "ci", Given: true})
}

// The credit is asked for once in 30 seconds. A no is asked for again a second later, and Begin has the last word.
func TestTheCreditIsNotAskedForWithEachCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &world{has: credit.Account{Available: 1}}
		d := New(Options{Logger: slog.New(slog.DiscardHandler), Ledger: l})
		one, two := auth.Identity{WorkspaceID: "a", UserID: "u"}, auth.Identity{WorkspaceID: "b", UserID: "u"}
		asks := func(who auth.Identity, code string, looked int) {
			t.Helper()
			no := d.pays(t.Context(), who)
			if got := ""; (no == nil) != (code == "") || no != nil && no.code != code || l.looked != looked {
				if no != nil {
					got = no.code
				}
				t.Errorf("%q, want %q; asked %d times, want %d", got, code, l.looked, looked)
			}
		}
		asks(one, "", 1)
		l.has = credit.Account{}
		time.Sleep(29 * time.Second)
		asks(one, "", 1)
		asks(two, "insufficient_credit", 2)
		time.Sleep(time.Second)
		asks(one, "insufficient_credit", 3)
		asks(one, "insufficient_credit", 3)
		l.has = credit.Account{Available: 1} // somebody has paid
		time.Sleep(time.Second)
		asks(one, "", 4)
		l.silent = errors.New("no answer")
		asks(one, "", 4)
		asks(two, "try_again_later", 5)
		l.silent = nil
		asks(two, "", 6)
		time.Sleep(time.Minute)
		asks(two, "", 7)
		if len(d.paying) != 1 {
			t.Errorf("%d customers are remembered", len(d.paying))
		}
	})
}

// Somebody who sends a byte now and then is never idle, and keeps his room from the others for a while, not for good.
func TestABodyHasAnEnd(t *testing.T) {
	d := New(Options{})
	d.whole = 50 * time.Millisecond
	from, to := io.Pipe()
	r := httptest.NewRequest(http.MethodPost, "/", from)
	free := d.keep(r, auth.Identity{WorkspaceID: "a"}, 1)
	go func() {
		for {
			if _, err := to.Write([]byte("x")); err != nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	_, err := io.Copy(io.Discard, r.Body)
	_ = from.Close()
	if no := unread(err); no.status != http.StatusRequestTimeout {
		t.Errorf("%v: %+v", err, no)
	}
	if d.bytes == 0 {
		t.Error("nothing had arrived, so this proves nothing")
	}
	if free(); d.bytes != 0 || d.site != 0 || len(d.shares) != 0 {
		t.Errorf("afterwards: %d, %d, %v", d.bytes, d.site, d.shares)
	}
}

func TestRoom(t *testing.T) {
	d := New(Options{})
	of := func(workspace string, given bool) auth.Identity {
		return auth.Identity{WorkspaceID: workspace, Given: given}
	}
	// read is a body of n bytes that is times in memory.
	read := func(who auth.Identity, n int, times int64) (free func(), err error) {
		r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(make([]byte, n)))
		free = d.keep(r, who, times)
		_, err = io.Copy(io.Discard, r.Body)
		return free, err
	}
	has := func(who auth.Identity, n int, times int64) func() {
		t.Helper()
		free, err := read(who, n, times)
		if err != nil {
			t.Errorf("%s has room for %d bytes: %v", who.WorkspaceID, n, err)
		}
		return free
	}
	hasNot := func(why string, who auth.Identity, n int, times int64) {
		t.Helper()
		free, err := read(who, n, times)
		if free(); !errors.Is(err, errNoRoom) || unread(err) != full {
			t.Errorf("%s: %v", why, err)
		}
	}
	a, b, c, given, other := of("a", false), of("b", false), of("c", false), of("given", true), of("other", true)

	sound := has(a, maxSound+1<<20, 2) // the largest that there is
	question := has(a, 8<<20, 1)
	hasNot("one customer has a share", a, 1<<20, 1)
	next := has(b, 40<<20, 1)
	hasNot("all keys from the website have a share", c, 1<<20, 1)
	mine := has(given, maxShare, 1)
	hasNot("a customer of the operator has a share too", given, 1, 1)
	hasNot("the memory has an end", other, 1<<20, 1)
	next()
	last := has(c, 30<<20, 1)
	for _, free := range []func(){sound, question, mine, last} {
		free()
	}
	if d.bytes != 0 || d.site != 0 || len(d.shares) != 0 {
		t.Errorf("left: %d, %d, %v", d.bytes, d.site, d.shares)
	}
}
