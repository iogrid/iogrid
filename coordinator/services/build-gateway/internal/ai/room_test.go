package ai

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
)

// Somebody with a key of the website and no credit begins the largest bodies and sends nothing more. The others do not notice it.
func TestABodyThatDoesNotComeTakesNoRoom(t *testing.T) {
	w := newWorld(t, "gpt-oss-20b", answers)
	const stranger = "a-key-from-the-website-without-credit"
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
