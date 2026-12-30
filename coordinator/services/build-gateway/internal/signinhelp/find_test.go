package signinhelp

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
)

// list is a Store without a database. It cannot show what happens at the same moment: that is in
// store_integration_test.go.
type list struct {
	mu     sync.Mutex
	came   map[Hash]Hash // the ticket of an iPhone
	places map[Hash][]byte
	err    error
}

func (l *list) Mac(_ context.Context, phone Hash) (bool, []byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, known := l.came[phone]
	return known, l.places[phone], l.err
}

func (l *list) Add(_ context.Context, phone, ticket Hash, most int) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, t := range l.came {
		if t == ticket {
			n++
		}
	}
	if n >= most {
		return false, l.err
	}
	l.came[phone] = ticket
	return true, l.err
}

func (l *list) Was(_ context.Context, phone, place Hash) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.places[phone] = place[:]
	return l.err
}

// one is a made-up Mac.
type one struct {
	others bool
	says   func(ctx context.Context, question string) (*http.Response, error)
	asked  []string
}

// macs are those that have a line, by their place.
type macs struct {
	line.Lines
	mu    sync.Mutex
	there map[string]*one
}

func (m *macs) Helps(place string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.there[place] != nil
}

func (m *macs) ForOthers() (places []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for place, mac := range m.there {
		if mac.others {
			places = append(places, place)
		}
	}
	return places
}

func (m *macs) Help(ctx context.Context, place, what string, question []byte) (*http.Response, error) {
	m.mu.Lock()
	mac := m.there[place]
	if mac == nil || what != "let-in" {
		m.mu.Unlock()
		return nil, line.ErrGone
	}
	mac.asked = append(mac.asked, string(question))
	m.mu.Unlock()
	return mac.says(ctx, string(question))
}

// asked is how often each of these Macs was asked.
func (m *macs) asked(places ...string) (all []int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, place := range places {
		all = append(all, len(m.there[place].asked))
	}
	return all
}

func yes(place string) func(context.Context, string) (*http.Response, error) {
	return answers(200, words, `{"v":1,"place":"`+place+`"}`)
}

func answers(status int, kind, body string) func(context.Context, string) (*http.Response, error) {
	return func(ctx context.Context, _ string) (*http.Response, error) { return says(status, kind, body)(ctx) }
}

func fails(err error) func(context.Context, string) (*http.Response, error) {
	return func(context.Context, string) (*http.Response, error) { return nil, err }
}

func at(n int) string { return fmt.Sprintf("%032x", n) }

var ticket = []byte("a ticket of this test, 32 bytes.")

type seeker struct {
	*macs
	*list
	door *Door
	h    http.Handler
	log  bytes.Buffer
}

// newSeeker has a ticket for two iPhones and an hour, and Macs at the places 1 and up to macs that say yes. It is made
// in a bubble of synctest.
func newSeeker(count int) *seeker {
	w := &seeker{macs: &macs{there: map[string]*one{}}, list: &list{came: map[Hash]Hash{}, places: map[Hash][]byte{}}}
	for n := range count {
		w.there[at(n+1)] = &one{others: true, says: yes(at(n + 1))}
	}
	tickets := Tickets{sha256.Sum256(ticket): {Phones: 2, Until: time.Now().Add(time.Hour)}}
	w.door = New(slog.New(slog.NewJSONHandler(&w.log, nil)), w.macs, tickets, w.list)
	w.h = behindTheServer(w.door.Mount)
	return w
}

func (w *seeker) find(question string) (int, string) {
	r := httptest.NewRequest(http.MethodPost, "/v1/sign-in-help/find", strings.NewReader(question))
	r.Header.Set("X-Forwarded-For", address)
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, r)
	return rec.Code, rec.Body.String()
}

// wants says what the iPhone has to hear: the place, or the code of a refusal.
func (w *seeker) wants(t *testing.T, when, question, want string) {
	t.Helper()
	status, body := w.find(question)
	if (status == 200) != (len(want) == 32 || want == "place") || !strings.Contains(body, `"`+want+`"`) {
		t.Errorf("%s: %d %s, want %s", when, status, body, want)
	}
}

type iPhone struct{ ed25519.PrivateKey }

func newIPhone() iPhone {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	return iPhone{key}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// looks is its question of now, with these 32 bytes as its ticket, or without one.
func (p iPhone) looks(ticket []byte) string {
	nonce, public, now := make([]byte, 16), p.Public().(ed25519.PublicKey), uint64(time.Now().Unix()) //nolint:gosec // it is not negative
	_, _ = rand.Read(nonce)
	q := map[string]any{"v": 1, "phone": b64(public), "time": now, "nonce": b64(nonce), "sig": b64(ed25519.Sign(p.PrivateKey, findWords(now, nonce, public)))}
	if ticket != nil {
		q["ticket"] = b64(ticket)
	}
	raw, _ := json.Marshal(q)
	return string(raw)
}

func TestFindingIsAsTheVectorsSay(t *testing.T) {
	file, err := os.ReadFile("../../../../../docs/contracts/sign-in-help-find-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	type refused struct {
		Name, Body, Code string
		Now              int64
		Status           int
	}
	var v struct {
		Ticket string
		Sum    string `json:"ticket_sha256"`
		Phone  struct {
			Public string `json:"public_key"`
		}
		Question struct {
			Time                       int64
			Nonce, Signed, Body, ToMac string
		}
		Answer   struct{ Body string }
		Wrong    []refused `json:"wrong_questions"`
		NoneFree refused   `json:"none_free"`
	}
	var more struct {
		Question struct {
			ToMac string `json:"to_the_mac"`
		}
	}
	if err := errors.Join(json.Unmarshal(file, &v), json.Unmarshal(file, &more)); err != nil || len(v.Wrong) == 0 {
		t.Fatal(err)
	}
	bytesOf := func(text string) []byte {
		b, err := base64.RawURLEncoding.DecodeString(text)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if sum := sha256.Sum256(bytesOf(v.Ticket)); hex.EncodeToString(sum[:]) != v.Sum {
		t.Errorf("the ticket has the sum %x", sum)
	}
	if got := findWords(uint64(v.Question.Time), bytesOf(v.Question.Nonce), bytesOf(v.Phone.Public)); b64(got) != v.Question.Signed { //nolint:gosec // of a file
		t.Errorf("signed: %q", got)
	}
	if string(noneFree.body) != v.NoneFree.Body || noneFree.status != v.NoneFree.Status || noneFree.code != v.NoneFree.Code {
		t.Errorf("none free: %d %s", noneFree.status, noneFree.body)
	}
	world := func(t *testing.T, now int64) *seeker {
		time.Sleep(time.Until(time.Unix(now, 0)))
		w := newSeeker(1)
		w.there[at(1)].says = answers(200, words, v.Answer.Body)
		tickets, err := ReadTickets(v.Sum + "=1," + time.Now().Add(time.Hour).Format(time.RFC3339))
		if err != nil {
			t.Fatal(err)
		}
		w.door.finder.tickets = tickets
		return w
	}
	for _, c := range v.Wrong {
		synctest.Test(t, func(t *testing.T) {
			w := world(t, c.Now)
			if status, body := w.find(c.Body); status != c.Status || !strings.Contains(body, `"code":"`+c.Code+`"`) {
				t.Errorf("%s: %d %s", c.Name, status, body)
			}
			if len(w.came) != 0 || w.asked(at(1))[0] != 0 {
				t.Errorf("%s: it has used the ticket, or a Mac was asked", c.Name)
			}
		})
	}
	synctest.Test(t, func(t *testing.T) {
		w := world(t, v.Question.Time)
		if status, body := w.find(v.Question.Body); status != 200 || body != v.Answer.Body {
			t.Errorf("%d %s", status, body)
		}
		var got, want any
		if len(w.there[at(1)].asked) != 1 {
			t.Fatal("the Mac was not asked once")
		}
		err := errors.Join(json.Unmarshal([]byte(w.there[at(1)].asked[0]), &got), json.Unmarshal([]byte(more.Question.ToMac), &want))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("the Mac got %v, %v", got, err)
		}
	})
}

func TestWhoMayLook(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(1)
		first, second, third := newIPhone(), newIPhone(), newIPhone()
		wrong := bytes.Repeat([]byte{1}, 32)
		for when, its := range map[string][]byte{"without a ticket": nil, "with a wrong one": wrong, "with half of it": ticket[:16], "with an empty one": {}} {
			w.wants(t, when, newIPhone().looks(its), "none_free")
		}
		if len(w.came) != 0 {
			t.Error("one of them is on the list")
		}
		w.wants(t, "the first", first.looks(ticket), at(1))
		w.wants(t, "the second", second.looks(ticket), at(1))
		w.wants(t, "the third", third.looks(ticket), "none_free")
		// Who is on the list stays there, whatever becomes of the ticket.
		time.Sleep(time.Hour)
		w.wants(t, "the first without its ticket", first.looks(nil), at(1))
		w.wants(t, "the second with another one", second.looks(wrong), at(1))
		w.wants(t, "the third again", third.looks(ticket), "none_free")
		if got := w.asked(at(1)); got[0] != 4 {
			t.Errorf("the Mac was asked %d times", got[0])
		}
		for _, q := range w.there[at(1)].asked {
			if strings.Contains(q, "ticket") || strings.Contains(q, b64(ticket)) || strings.Contains(q, b64(wrong)) {
				t.Errorf("the Mac got a ticket: %s", q)
			}
		}

		over := newSeeker(1)
		time.Sleep(time.Hour - time.Nanosecond)
		over.wants(t, "at its last moment", newIPhone().looks(ticket), at(1))
		time.Sleep(time.Nanosecond)
		over.wants(t, "with one that is over", newIPhone().looks(ticket), "none_free")

		// Nobody finds one while there is no ticket at all, also not who has found one before.
		w.door.finder.tickets = Tickets{}
		w.wants(t, "without a setting", first.looks(ticket), "none_free")
		nobody := httptest.NewRecorder()
		r := chi.NewRouter()
		Off(r)
		r.ServeHTTP(nobody, httptest.NewRequest(http.MethodPost, "/v1/sign-in-help/find", strings.NewReader(first.looks(ticket))))
		if nobody.Code != 503 || nobody.Body.String() != string(noneFree.body) {
			t.Errorf("switched off: %d %s", nobody.Code, nobody.Body)
		}

		// Nothing of all that is in the log.
		log := w.log.String()
		if !strings.Contains(log, `"msg":"an iPhone looked for a Mac","ended":"answered"}`) || !strings.Contains(log, `"ended":"none_free"}`) {
			t.Errorf("the log: %s", log)
		}
		for _, not := range []string{b64(ticket), string(ticket), address, at(1), b64(first.Public().(ed25519.PublicKey)), fmt.Sprintf("%x", sha256.Sum256(ticket))} {
			if strings.Contains(log, not) {
				t.Errorf("%s is in the log", not)
			}
		}
	})
}

// The database is away: nobody gets in by that, and the iPhone hears that it is not its fault.
func TestNobodyKnows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(1)
		phone := newIPhone()
		w.err = errors.New("no database")
		w.wants(t, "without a database", phone.looks(ticket), "mac_failed")
		if status, got := w.door.search(t.Context(), readSearch([]byte(phone.looks(ticket)))); got.code != "mac_failed" || status != "" {
			t.Errorf("a search without it: %s", got.code)
		}
		if got := w.asked(at(1)); got[0] != 0 {
			t.Error("the Mac was asked")
		}
	})
}

// The answer can get lost, and an app can ask twice at the same moment. Both are one search.
func TestAnIPhoneIsSearchedForOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(5)
		for place, mac := range w.there {
			mac.says = func(ctx context.Context, q string) (*http.Response, error) {
				time.Sleep(time.Second)
				return yes(place)(ctx, q)
			}
		}
		total := func() (n int) {
			for _, a := range w.asked(at(1), at(2), at(3), at(4), at(5)) {
				n += a
			}
			return n
		}
		phone := newIPhone()
		got := make(chan string, 8)
		for range cap(got) {
			go func() {
				_, body := w.find(phone.looks(ticket))
				got <- body
			}()
		}
		first := <-got
		for range cap(got) - 1 {
			if next := <-got; next != first || !strings.Contains(first, `"place"`) {
				t.Errorf("%s and %s", first, next)
			}
		}
		time.Sleep(again - time.Second)
		if _, next := w.find(phone.looks(ticket)); next != first || total() != 1 {
			t.Errorf("%s after %d questions to Macs", next, total())
		}
		// Later a Mac is asked again, and always the one where it is.
		for i := range 10 {
			time.Sleep(again + time.Second)
			if _, next := w.find(phone.looks(nil)); next != first || total() != 2+i {
				t.Errorf("%s after %d questions to Macs", next, total())
			}
		}
		// Its Mac goes away: another one, at once.
		w.macs.mu.Lock()
		for place := range w.there {
			if strings.Contains(first, place) {
				delete(w.there, place)
			}
		}
		w.macs.mu.Unlock()
		if status, next := w.find(phone.looks(nil)); status != 200 || next == first {
			t.Errorf("without its Mac: %d %s", status, next)
		}
	})
}

func TestWhichMacsAreAsked(t *testing.T) {
	no := func(status int, code string) func(context.Context, string) (*http.Response, error) {
		return answers(status, words, said(code))
	}
	silent := func(ctx context.Context, _ string) (*http.Response, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	half := func(ctx context.Context, q string) (*http.Response, error) {
		r, _ := yes(at(1))(ctx, q)
		r.Body = io.NopCloser(io.MultiReader(strings.NewReader("half"), errReader{}))
		return r, nil
	}
	for name, c := range map[string]struct {
		first     func(context.Context, string) (*http.Response, error)
		sure, new bool // that the iPhone has no place there: one that was there before, and one that was not
	}{
		"no place":              {no(503, "none_free"), true, true},
		"off":                   {no(423, "off"), true, true},
		"its clock":             {no(409, "clock"), true, true},
		"it cannot":             {no(502, "mac_failed"), false, true},
		"it does not know that": {answers(404, "", ""), true, true},
		"its line is gone":      {fails(line.ErrGone), true, true},
		"its line is full":      {fails(line.ErrBusy), false, true},
		"it breaks off":         {fails(line.ErrProgram), false, false},
		"it says nothing":       {silent, false, false},
		"half an answer":        {half, false, false},
		"a page":                {answers(200, "text/html", "<script>"), false, false},
		"too long":              {answers(200, words, strings.Repeat("x", maxAnswer+1)), false, false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newSeeker(1)
				w.there[at(1)].says = c.first
				phone := newIPhone()
				want := "none_free"
				if !c.new {
					want = "mac_failed"
				}
				w.wants(t, "a new one", phone.looks(ticket), want)
			})
			synctest.Test(t, func(t *testing.T) {
				w := newSeeker(2)
				w.there[at(1)].says = c.first
				phone := newIPhone()
				// It was at the first one before.
				w.came[sha256.Sum256(phone.Public().(ed25519.PublicKey))] = Hash{}
				before := placeHash(at(1))
				w.places[sha256.Sum256(phone.Public().(ed25519.PublicKey))] = before[:]
				begin := time.Now()
				if c.sure {
					w.wants(t, "it says no", phone.looks(nil), at(2))
					return
				}
				w.wants(t, "nobody knows", phone.looks(nil), "mac_failed")
				if took := time.Since(begin); took > letInWithin {
					t.Errorf("it took %v", took)
				}
				// It may have a place there. So this one is asked first, and it is there.
				w.there[at(1)].says = yes(at(1))
				time.Sleep(again + time.Second)
				w.wants(t, "the next time", phone.looks(nil), at(1))
				if got := w.asked(at(2)); got[0] != 0 {
					t.Error("the other one was asked")
				}
			})
		})
	}

	// It is written down before the Mac is asked: whatever happens then, the next question goes there first.
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(3)
		phone := newIPhone()
		for place, mac := range w.there {
			mac.says = func(ctx context.Context, q string) (*http.Response, error) {
				_, was, _ := w.Mac(ctx, sha256.Sum256(phone.Public().(ed25519.PublicKey)))
				if h := placeHash(place); !bytes.Equal(was, h[:]) {
					t.Errorf("a Mac was asked before that was written down")
				}
				return yes(place)(ctx, q)
			}
		}
		w.wants(t, "the first time", phone.looks(ticket), "place")
	})
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(3)
		// The owner of this one has not said yes, or its program is from before that.
		w.there[at(1)].others = false
		w.there[at(2)].says, w.there[at(3)].says = no(503, "none_free"), no(503, "none_free")
		w.wants(t, "none has a place", newIPhone().looks(ticket), "none_free")
		if got := w.asked(at(1), at(2), at(3)); !reflect.DeepEqual(got, []int{0, 1, 1}) {
			t.Errorf("asked: %v", got)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(3 * mostMacs)
		asked := 0
		for _, mac := range w.there {
			mac.says = func(ctx context.Context, q string) (*http.Response, error) {
				asked++
				return no(503, "none_free")(ctx, q)
			}
		}
		phone := newIPhone()
		// Its own Mac sleeps. When that is back it is the first again, whoever has said no meanwhile.
		before := placeHash(at(1000))
		w.came[sha256.Sum256(phone.Public().(ed25519.PublicKey))] = Hash{}
		w.places[sha256.Sum256(phone.Public().(ed25519.PublicKey))] = before[:]
		w.wants(t, "many without a place", phone.looks(ticket), "none_free")
		if asked != mostMacs {
			t.Errorf("%d were asked", asked)
		}
		w.there[at(1000)] = &one{others: true, says: yes(at(1000))}
		time.Sleep(again + time.Second)
		w.wants(t, "its own is back", phone.looks(nil), at(1000))
	})
}

func TestThirtyInAnHour(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(0)
		phone, other := newIPhone(), newIPhone()
		// While no Mac is there none is asked, so it counts for nothing, and the first one that comes is found at once.
		for range 2 * mostInAnHour {
			time.Sleep(time.Second)
			w.wants(t, "no Mac", phone.looks(ticket), "none_free")
		}
		w.there[at(1)] = &one{others: true, says: yes(at(1))}
		for range mostInAnHour {
			w.wants(t, "one of thirty", phone.looks(ticket), at(1))
			time.Sleep(again + time.Second)
		}
		w.wants(t, "one more", phone.looks(ticket), "enough")
		w.wants(t, "of another iPhone", other.looks(ticket), "enough")
		if got := w.asked(at(1)); got[0] != mostInAnHour {
			t.Errorf("the Mac was asked %d times", got[0])
		}
		time.Sleep(time.Hour)
		w.wants(t, "in the next hour", other.looks(nil), at(1))
	})
}

// The shared entrance may give every caller the same address.
func TestAFloodWithoutATicketShutsNobodyOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(1)
		for i := range mostOfOne {
			question := newIPhone().looks(nil)
			if i%2 == 0 {
				question = "{}"
			}
			if status, body := w.find(question); status == 429 {
				t.Fatalf("question %d: %s", i, body)
			}
		}
		w.wants(t, "one more", newIPhone().looks(nil), "enough")
		w.wants(t, "one that is none", "{}", "enough")
		w.wants(t, "one with a ticket", newIPhone().looks(ticket), at(1))
		// And one to a Mac by its place.
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v1/sign-in-help/"+at(2)+"/ask", strings.NewReader("{}"))
		r.Header.Set("X-Forwarded-For", address)
		w.h.ServeHTTP(rec, r)
		if rec.Code != 503 {
			t.Errorf("a question to a Mac: %d", rec.Code)
		}
	})
}

func TestASearchThatIsNone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(1)
		good := newIPhone().looks(ticket)
		if status, body := w.find(good[:len(good)-1] + `,"later":"` + strings.Repeat("x", maxQuestion) + `"}`); status != 413 || !strings.Contains(body, `"bad_question"`) {
			t.Errorf("too long: %d %s", status, body)
		}
		for _, q := range []string{"", "[]", "\xff", strings.Replace(good, `"time":`, `"time":-`, 1), strings.Replace(good, `"time":`, `"time":99999999999999999999`, 1)} {
			w.wants(t, q, q, "bad_question")
		}
		w.wants(t, "a field of later", good[:len(good)-1]+`,"later":1}`, at(1))
		if got := w.there[at(1)].asked; len(got) != 1 || strings.Contains(got[0], "later") {
			t.Errorf("the Mac got %q", got)
		}

		conn, from := connect(t, w.door.Mount)
		begin := time.Now()
		go func() {
			_, _ = io.WriteString(conn, "POST /v1/sign-in-help/find HTTP/1.1\r\nHost: x\r\nContent-Length: 400\r\n\r\nhalf")
		}()
		resp, err := http.ReadResponse(from, nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if took := time.Since(begin); resp.StatusCode != 408 || took > questionWithin+time.Second {
			t.Errorf("half a question: %d after %v", resp.StatusCode, took)
		}
	})
}

// Whoever hangs up leaves the search to the next question of the same iPhone.
func TestASearchGoesOnWithoutTheIPhone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(1)
		w.there[at(1)].says = func(ctx context.Context, q string) (*http.Response, error) {
			select {
			case <-time.After(time.Second):
				return yes(at(1))(ctx, q)
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		phone := newIPhone()
		ctx, hangUp := context.WithCancel(t.Context())
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/sign-in-help/find", strings.NewReader(phone.looks(ticket)))
		go w.h.ServeHTTP(httptest.NewRecorder(), r)
		time.Sleep(time.Millisecond)
		hangUp()
		w.wants(t, "again", phone.looks(ticket), at(1))
		if got := w.asked(at(1)); got[0] != 1 {
			t.Errorf("the Mac was asked %d times", got[0])
		}
	})
}

func TestReadTickets(t *testing.T) {
	sum := strings.Repeat("0a", 32)
	other := strings.Repeat("0b", 32)
	got, err := ReadTickets("\n " + sum + "=2,2027-01-05T04:40:00Z  " + other + "=1,2027-01-05T08:40:00+04:00\n")
	until := time.Date(2027, 1, 5, 4, 40, 0, 0, time.UTC)
	if err != nil || len(got) != 2 {
		t.Fatalf("%v, %v", got, err)
	}
	for hash, phones := range map[string]int{sum: 2, other: 1} {
		b, _ := hex.DecodeString(hash)
		if its := got[Hash(b)]; its.Phones != phones || !its.Until.Equal(until) {
			t.Errorf("%s: %+v", hash, its)
		}
	}
	for _, empty := range []string{"", " \n"} {
		if got, err := ReadTickets(empty); err != nil || len(got) != 0 {
			t.Errorf("%q: %v, %v", empty, got, err)
		}
	}
	for _, wrong := range []string{
		"x", sum, sum + "=2", sum + "=,2027-01-05T04:40:00Z", sum + "=0,2027-01-05T04:40:00Z", sum + "=-1,2027-01-05T04:40:00Z",
		sum + "=2,tomorrow", sum + "=2,2027-01-05", sum[2:] + "=2,2027-01-05T04:40:00Z", sum + "0a=2,2027-01-05T04:40:00Z",
		sum + "=2,2027-01-05T04:40:00Z " + sum + "=3,2027-01-05T04:40:00Z",
	} {
		if _, err := ReadTickets(wrong); err == nil || strings.Contains(err.Error(), "0a0a") {
			t.Errorf("%q: %v", wrong, err)
		}
	}
}
