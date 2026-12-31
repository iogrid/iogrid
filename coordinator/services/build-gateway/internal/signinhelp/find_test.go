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
	came   map[Hash]Hash        // the ticket of an iPhone
	seats  map[Hash][]time.Time // when the iPhones of a seat came
	locked map[Hash]bool        // seats
	sat    int                  // so often somebody asked for a seat
	places map[Hash][]byte
	err    error // of all it does
	wasErr error // of Was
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
	if _, known := l.came[phone]; known {
		return true, l.err
	}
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
	return errors.Join(l.err, l.wasErr)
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
	w.door = New(slog.New(slog.NewJSONHandler(&w.log, nil)), w.macs, tickets, Passes{}, w.list)
	w.h = behindTheServer(w.door.Mount)
	return w
}

func (w *seeker) find(question string) (int, string) {
	rec := w.answer(question)
	return rec.Code, rec.Body.String()
}

func (w *seeker) answer(question string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/v1/sign-in-help/find", strings.NewReader(question))
	r.Header.Set("X-Forwarded-For", address)
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, r)
	return rec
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
	file, err := os.ReadFile("../../../../../docs/contracts/sign-in-help-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	type refused struct {
		Name, Body, Code string
		Now              int64
		Status           int
		RetryAfter       string `json:"retry_after"`
	}
	var all struct {
		Phone struct {
			Public string `json:"public_key"`
		}
		Find struct {
			Ticket   string
			Sum      string `json:"ticket_sha256"`
			Question struct {
				Time                int64
				Nonce, Signed, Body string
				ToMac               string `json:"to_the_mac"`
			}
			Answer   struct{ Body string }
			Wrong    []refused `json:"wrong_questions"`
			NoneFree refused   `json:"none_free"`
			TooOften refused   `json:"too_often"`
		}
	}
	if err := json.Unmarshal(file, &all); err != nil || len(all.Find.Wrong) == 0 {
		t.Fatal(err)
	}
	v := all.Find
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
	if got := findWords(uint64(v.Question.Time), bytesOf(v.Question.Nonce), bytesOf(all.Phone.Public)); b64(got) != v.Question.Signed { //nolint:gosec // of a file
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
		err := errors.Join(json.Unmarshal([]byte(w.there[at(1)].asked[0]), &got), json.Unmarshal([]byte(v.Question.ToMac), &want))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("the Mac got %v, %v", got, err)
		}
		w.find(v.Question.Body)
		w.find(v.Question.Body)
		rec := w.answer(v.Question.Body)
		if rec.Code != v.TooOften.Status || rec.Body.String() != v.TooOften.Body || rec.Header().Get("Retry-After") != v.TooOften.RetryAfter {
			t.Errorf("the fourth time: %d %s %v", rec.Code, rec.Body, rec.Header())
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
		w.err, w.wasErr = nil, errors.New("no database")
		w.wants(t, "nobody can write down where it is", phone.looks(ticket), "mac_failed")
		if got := w.asked(at(1)); got[0] != 0 {
			t.Error("the Mac was asked")
		}
	})
}

// three asks for this iPhone three times, one after the other or at the same moment. It returns the answers.
func (w *seeker) three(phone iPhone, inARow bool) (all []string) {
	got := make(chan string, 3)
	for range 3 {
		ask := func() {
			status, body := w.find(phone.looks(ticket))
			got <- fmt.Sprint(status, " ", body)
		}
		if inARow {
			ask()
		} else {
			go ask()
		}
	}
	for range 3 {
		all = append(all, <-got)
	}
	return all
}

// An answer can get lost, and an app can ask twice at the same moment. However it asks: an iPhone has one place, and
// is one iPhone of its ticket.
func TestThreeQuestionsTakeOnePlace(t *testing.T) {
	for _, inARow := range []bool{true, false} {
		t.Run(fmt.Sprint("in a row: ", inARow), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newSeeker(5)
				for place, mac := range w.there {
					mac.says = func(ctx context.Context, q string) (*http.Response, error) {
						time.Sleep(time.Second)
						return yes(place)(ctx, q)
					}
				}
				want := 1
				if inARow {
					want = 3
				}
				before := make([]int, 5)
				for n := range 2 {
					all := w.three(newIPhone(), inARow)
					if all[0] != all[1] || all[1] != all[2] || !strings.HasPrefix(all[0], "200 ") {
						t.Errorf("iPhone %d heard %q", n, all)
					}
					now, times, macs := w.asked(at(1), at(2), at(3), at(4), at(5)), 0, 0
					for i := range now {
						if more := now[i] - before[i]; more > 0 {
							times, macs = times+more, macs+1
						}
					}
					if times != want || macs != 1 {
						t.Errorf("iPhone %d: %d Macs were asked, %d times", n, macs, times)
					}
					before = now
				}
				// The ticket is good for two, and these were two.
				if len(w.came) != 2 {
					t.Errorf("%d iPhones are on the list", len(w.came))
				}
				for _, a := range w.three(newIPhone(), inARow) {
					if !strings.Contains(a, `"none_free"`) {
						t.Errorf("the third iPhone: %s", a)
					}
				}
			})
		})
	}
}

// tooOften says how long the iPhone has to wait now, in seconds; "" when it need not.
func (w *seeker) tooOften(t *testing.T, question string) string {
	t.Helper()
	rec := w.answer(question)
	if wait := rec.Header().Get("Retry-After"); rec.Code == 429 && strings.Contains(rec.Body.String(), `"enough"`) && wait != "" {
		return wait
	} else if rec.Code == 429 || wait != "" {
		t.Errorf("%d %s, wait %q", rec.Code, rec.Body, wait)
	}
	return ""
}

// Three times within 30 seconds, and then it hears how long to wait. Nobody else hears that, whatever ticket he has.
func TestThePause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(1)
		phone := newIPhone()
		begin := time.Now()
		for i, c := range []struct {
			at   time.Duration
			wait string
		}{
			{0, ""}, {10 * time.Second, ""}, {20 * time.Second, ""},
			{20 * time.Second, "10"}, {25500 * time.Millisecond, "5"}, {30*time.Second - time.Nanosecond, "1"},
			// Who asks too early waits no longer for that.
			{30 * time.Second, ""}, {31 * time.Second, "9"}, {40 * time.Second, ""}, {50 * time.Second, ""}, {50 * time.Second, "10"},
			{30 * time.Minute, ""},
		} {
			time.Sleep(time.Until(begin.Add(c.at)))
			if got := w.tooOften(t, phone.looks(ticket)); got != c.wait {
				t.Errorf("question %d, after %v: wait %q, want %q", i, c.at, got, c.wait)
			}
		}
		if got := w.asked(at(1)); got[0] != 7 {
			t.Errorf("the Mac was asked %d times", got[0])
		}
		// The other iPhone has a pause of its own, also while no Mac is there.
		other := newIPhone()
		w.there = map[string]*one{}
		for _, want := range []string{"", "", "", "30"} {
			if got := w.tooOften(t, other.looks(ticket)); got != want {
				t.Errorf("the other one: wait %q, want %q", got, want)
			}
		}
		w.there[at(1)] = &one{others: true, says: yes(at(1))}

		tickets := w.door.finder.tickets
		over := bytes.Repeat([]byte{7}, 32)
		tickets[sha256.Sum256(over)] = Ticket{Phones: 9, Until: time.Now()}
		for when, its := range map[string][]byte{"without a ticket": nil, "a wrong one": make([]byte, 32), "one that is over": over, "one that is used up": ticket} {
			stranger := newIPhone()
			for i := range 5 {
				rec := w.answer(stranger.looks(its))
				if rec.Code != 503 || rec.Body.String() != string(noneFree.body) || rec.Header().Get("Retry-After") != "" {
					t.Errorf("%s, question %d: %d %s %v", when, i, rec.Code, rec.Body, rec.Header())
				}
			}
		}
	})
}

// It asks again at once, and need not wait for the pause.
func TestAfterALostAnswerItAsksAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(1)
		phone := newIPhone()
		w.there[at(1)].says = fails(line.ErrProgram)
		w.wants(t, "the answer is lost", phone.looks(ticket), "mac_failed")
		w.there[at(1)].says = yes(at(1))
		w.wants(t, "at once", phone.looks(ticket), at(1))
		// Its Mac goes, and another one comes.
		w.macs.mu.Lock()
		w.there = map[string]*one{at(2): {others: true, says: yes(at(2))}}
		w.macs.mu.Unlock()
		w.wants(t, "without its Mac", phone.looks(ticket), at(2))
	})
	// Later it is still the Mac where it is, of five.
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(5)
		phone := newIPhone()
		_, first := w.find(phone.looks(ticket))
		for range 20 {
			time.Sleep(time.Minute)
			if _, next := w.find(phone.looks(nil)); next != first {
				t.Errorf("%s after %s", next, first)
			}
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
		w.wants(t, "its own is back", phone.looks(nil), at(1000))
	})
}

// Each iPhone has an hour of its own, and hears how long it has to wait.
func TestThirtyInAnHour(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(0)
		phone, other := newIPhone(), newIPhone()
		// While no Mac is there none is asked, so it counts for nothing, and the first one that comes is found at once.
		for range 2 * mostInAnHour {
			time.Sleep(15 * time.Second)
			w.wants(t, "no Mac", phone.looks(ticket), "none_free")
		}
		w.there[at(1)] = &one{others: true, says: yes(at(1))}
		for range mostInAnHour {
			time.Sleep(15 * time.Second)
			w.wants(t, "one of thirty", phone.looks(ticket), at(1))
		}
		time.Sleep(15 * time.Second)
		// The first of the thirty was 30 times 15 seconds ago.
		if got := w.tooOften(t, phone.looks(ticket)); got != "3150" {
			t.Errorf("one more has to wait %q", got)
		}
		if _, body := w.find(phone.looks(ticket)); !strings.Contains(body, "Try again in 53 min.") {
			t.Errorf("it hears %s", body)
		}
		for range mostInAnHour {
			w.wants(t, "the other iPhone", other.looks(ticket), at(1))
			time.Sleep(15 * time.Second)
		}
		if got := w.asked(at(1)); got[0] != 2*mostInAnHour {
			t.Errorf("the Mac was asked %d times", got[0])
		}
		time.Sleep((3150-30*15)*time.Second - time.Nanosecond)
		if got := w.tooOften(t, phone.looks(ticket)); got != "1" {
			t.Errorf("at the last moment it has to wait %q", got)
		}
		time.Sleep(time.Nanosecond)
		w.wants(t, "after the time that it heard", phone.looks(ticket), at(1))
	})
}

// A question that brings no ticket is never looked up. The SHA-256 of nothing is what a shell writes when the ticket
// is not there.
func TestNothingIsNoTicket(t *testing.T) {
	nothing := sha256.Sum256(nil)
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(1)
		w.door.finder.tickets[nothing] = Ticket{Phones: 9, Until: time.Now().Add(time.Hour)}
		for when, its := range map[string][]byte{"without a ticket": nil, "an empty one": {}, "half of one": ticket[:16], "a longer one": append([]byte("x"), ticket...)} {
			w.wants(t, when, newIPhone().looks(its), "none_free")
		}
		if len(w.came) != 0 {
			t.Errorf("%d iPhones without a ticket are on the list", len(w.came))
		}
	})
	if got, err := ReadTickets(fmt.Sprintf("%x=2,2027-01-05T04:40:00Z", nothing)); err == nil || len(got) != 0 {
		t.Errorf("the setting takes it: %v", got)
	}
}

// From outside nobody can tell whether there is a ticket at all.
func TestNobodySeesWhetherThereIsATicket(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		with, without := newSeeker(1), newSeeker(1)
		without.door.finder.tickets = Tickets{}
		good := newIPhone().looks(nil)
		signed := strings.Index(good, `"sig":"`) + len(`"sig":"`)
		for _, q := range []string{
			"{}", "", "x", strings.Repeat("x", maxQuestion+1), good, newIPhone().looks(make([]byte, 32)),
			good[:signed] + "AAAA" + good[signed+4:], strings.Replace(good, `"v":1`, `"v":2`, 1),
		} {
			a, b := with.answer(q), without.answer(q)
			if a.Code != b.Code || a.Body.String() != b.Body.String() || !reflect.DeepEqual(a.Header(), b.Header()) {
				t.Errorf("%.40s: %d %s with a ticket, %d %s without", q, a.Code, a.Body, b.Code, b.Body)
			}
		}
		time.Sleep(time.Minute + time.Second)
		if a, b := with.answer(good), without.answer(good); a.Code != 409 || b.Code != 409 {
			t.Errorf("a question of a minute ago: %d with a ticket, %d without", a.Code, b.Code)
		}
		for i := range mostOfOne + 1 {
			if a, b := with.answer("{}"), without.answer("{}"); a.Code != b.Code {
				t.Errorf("question %d of a minute: %d with a ticket, %d without", i, a.Code, b.Code)
			}
		}
	})
}

// Anybody can call this as often as he likes.
func TestWhatALimitRefusesIsInNoLog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSeeker(1)
		empty := newSeeker(1)
		empty.door.finder.tickets = Tickets{}
		for range 5000 {
			w.find("{}")
			empty.find("{}")
		}
		for _, w := range []*seeker{w, empty} {
			if n := strings.Count(w.log.String(), "\n"); n != mostOfOne+1 {
				t.Errorf("%d lines of 5000 calls", n)
			}
		}
		// An iPhone that does not wait.
		time.Sleep(time.Minute + time.Second)
		w.log.Reset()
		phone := newIPhone()
		for range mostOfOne {
			w.find(phone.looks(ticket))
		}
		if n := strings.Count(w.log.String(), "\n"); n != 3 {
			t.Errorf("%d lines of three questions and many that came too early", n)
		}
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
