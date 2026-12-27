package direct_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/iogrid/iogrid/coordinator/direct"
)

// Who wants to stay hidden goes over our service only, although a direct way would be there. No packet leaves for
// anybody else, so neither the home nor a STUN server learns the address.
func TestWhoStaysHidden(t *testing.T) {
	t.Parallel()
	w := newWorld(t, near(port, port))
	end := w.connect(func(c *direct.Config) { c.Hidden = true })
	local := httptest.NewServer(&direct.Local{End: end, Key: "key"})
	defer local.Close()
	w.get(local.URL+"/first", "GET /first host=localhost\n") // it waits for the home, and not at the door
	time.Sleep(2 * time.Second)                              // the others have found a direct way after a fifth of that
	w.get(local.URL+"/later", "GET /later host=localhost\n")
	if now := end.Nearest()[0].Now(); now.Way != direct.ByRelay {
		t.Errorf("%+v", now)
	}
	if n := w.udp.Load(); n != 0 {
		t.Errorf("%d packets went to others", n)
	}
	if n := w.doors.Load(); n != 0 {
		t.Errorf("%d requests went to the door", n)
	}
}

// A home that stays hidden is reached over our service, and no end sends a packet to anybody else.
func TestAHomeThatStaysHidden(t *testing.T) {
	t.Parallel()
	s := near(port, port)
	s.hidden = true
	w := newWorld(t, s)
	end := w.connect(nil)
	if _, now := w.waitFor(end, direct.ByRelay, 5*time.Second); now == nil {
		t.Fatal("not connected")
	}
	time.Sleep(2 * time.Second)
	w.get(w.local(end).URL+"/", "GET / host=localhost\n")
	if now := end.Nearest()[0].Now(); now.Way != direct.ByRelay || now.Type != direct.Hidden || w.udp.Load() != 0 || w.doors.Load() != 0 {
		t.Errorf("%+v, %d packets to others, %d requests at the door", now, w.udp.Load(), w.doors.Load())
	}
}

// A question to a model that has to be private is answered by a home or by nobody.
func TestAPrivateQuestionTakesNoDoor(t *testing.T) {
	t.Parallel()
	s := near(port, port)
	s.counted = &ledger{budget: 20}
	w := newWorld(t, s)
	ai := httptest.NewServer(&direct.LocalAI{Key: "key", Connect: func(model string) (*direct.End, error) {
		return w.connect(func(c *direct.Config) { c.Model, c.Hidden = model, true }), nil
	}})
	defer ai.Close()
	for _, one := range []struct{ path, question, want string }{
		{"/v1/chat/completions", `{"model":"small","messages":[{"role":"user","content":"hello"}]}`, `"hello"`},
		{"/v1/chat/completions", `{"model":"small","n_predict":99,"messages":[{"role":"user","content":"hello"}]}`, "not_private"},
		{"/v1/audio/transcriptions", "a sound", "not_private"},
	} {
		answer := must[*http.Response](t)(http.Post(ai.URL+one.path, "application/json", strings.NewReader(one.question))) //nolint:gosec,noctx // ours
		got := must[[]byte](t)(io.ReadAll(answer.Body))
		if _ = answer.Body.Close(); !strings.Contains(string(got), one.want) {
			t.Errorf("%s: %d %s", one.question, answer.StatusCode, got)
		}
	}
	if w.udp.Load() != 0 || w.doors.Load() != 0 {
		t.Errorf("%d packets to others, %d requests at the door", w.udp.Load(), w.doors.Load())
	}
}

// Without a door and without a home a request fails after a while, and says why.
func TestNoDoorAndNoHome(t *testing.T) {
	end := must[*direct.End](t)(direct.New(direct.Config{Hidden: true}))
	synctest.Test(t, func(t *testing.T) {
		began, w := time.Now(), httptest.NewRecorder()
		(&direct.Local{End: end}).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:4000/", nil))
		if took := time.Since(began); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "not_connected") || took > 16*time.Second {
			t.Errorf("after %s: %d %s", took, w.Code, w.Body)
		}
	})
}
