package signinhelp

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// An iPhone that has no Mac looks for one by itself (docs/contracts/sign-in-help-find-v1.md). ioGrid says which iPhone
// may, and which Mac is asked. The Mac lets it in, or not.

const (
	letIn = "let-in"

	// apart is how far the clock of an iPhone may be from ours.
	apart = 30 * time.Second
	// mostInARow is how often one iPhone may ask within a pause: an answer can get lost, and a Mac can go.
	mostInARow = 3
	pause      = 30 * time.Second
	// mostInAnHour is how many questions of one iPhone go on to a Mac.
	mostInAnHour = 30
	// letInWithin is what one Mac has. It only writes something down.
	letInWithin = 4 * time.Second
	// mostMacs is how many are asked for one iPhone.
	mostMacs = 10
)

var (
	noneFree = refusal(http.StatusServiceUnavailable, "none_free", "No Mac is free now. Try again later.")
	badFind  = refusal(http.StatusBadRequest, "bad_question", "The question did not arrive whole. Ask again.")
	clock    = refusal(http.StatusConflict, "clock", "The clock of the iPhone is wrong.")
)

// Hash is the SHA-256 of a key, a ticket or a place. All three are random, so nobody can guess what it is of.
type Hash = [sha256.Size]byte

// Tickets are those that ioGrid takes, by their SHA-256.
type Tickets map[Hash]Ticket

// Ticket is good for so many iPhones, until then.
type Ticket struct {
	Phones int
	Until  time.Time
}

// ReadTickets reads the setting: `<SHA-256 in hex>=<how many iPhones>,<until>`, several with spaces between them. An
// error says nothing of what stands there.
func ReadTickets(setting string) (Tickets, error) {
	all := Tickets{}
	for i, text := range strings.Fields(setting) {
		wrong := fmt.Errorf("ticket %d is not <SHA-256 in hex>=<how many iPhones>,<until, as 2027-01-31T18:00:00Z>", i+1)
		sum, its, _ := strings.Cut(text, "=")
		many, until, _ := strings.Cut(its, ",")
		raw, err := hex.DecodeString(sum)
		if err != nil || len(raw) != sha256.Size {
			return nil, wrong
		}
		t := Ticket{}
		// A shell writes this when the ticket is not there.
		if Hash(raw) == sha256.Sum256(nil) {
			return nil, fmt.Errorf("ticket %d is the SHA-256 of nothing", i+1)
		}
		if t.Phones, err = strconv.Atoi(many); err != nil || t.Phones < 1 {
			return nil, wrong
		}
		if t.Until, err = time.Parse(time.RFC3339, until); err != nil {
			return nil, wrong
		}
		if _, twice := all[Hash(raw)]; twice {
			return nil, fmt.Errorf("ticket %d stands there twice", i+1)
		}
		all[Hash(raw)] = t
	}
	return all, nil
}

// of returns the ticket that a question brings. One that is not there, or is no ticket, is never looked up.
func (t Tickets) of(s *search) (Ticket, bool) {
	if s == nil || s.ticket == nil {
		return Ticket{}, false
	}
	its, ok := t[*s.ticket]
	return its, ok
}

// Phones are the iPhones that came with a ticket or a pass once. Store keeps them.
type Phones interface {
	// Mac says whether this iPhone is one of them, and at which place it was last: its hash, if there is one.
	Mac(ctx context.Context, phone Hash) (known bool, place []byte, err error)
	// Add makes it one of them as long as fewer than most came with this ticket. It is true when it is one of them now.
	Add(ctx context.Context, phone, ticket Hash, most int) (bool, error)
	// Sit makes it one of them as long as few enough came with this seat, none of them within a day, and fewer than
	// newInADay new seats within a day. It returns good when it is one of them now, or else what was full.
	Sit(ctx context.Context, phone, seat Hash, newInADay int) (step string, err error)
	// Was writes down at which place it is.
	Was(ctx context.Context, phone, place Hash) error
}

// search is a question that has all that it needs.
type search struct {
	phone  Hash
	what   string // it brings: aTicket, aPass or "", and here is the one or the other
	ticket *Hash  // nil without one
	pass   string // as it came
	time   uint64
	toMac  []byte      // the question without ticket and pass, and without anything else that is not in the contract
	signed func() bool // by the iPhone
}

// readSearch takes a question apart. It is nil when that is none.
func readSearch(question []byte) *search {
	var q struct {
		V      int    `json:"v"`
		Phone  string `json:"phone"`
		Time   uint64 `json:"time"`
		Nonce  string `json:"nonce"`
		Ticket string `json:"ticket"`
		Sig    string `json:"sig"`
	}
	if json.Unmarshal(question, &q) != nil || q.V != 1 {
		return nil
	}
	phone, nonce, sig := raw(q.Phone, ed25519.PublicKeySize), raw(q.Nonce, 16), raw(q.Sig, ed25519.SignatureSize)
	if phone == nil || nonce == nil || sig == nil {
		return nil
	}
	toMac, _ := json.Marshal(map[string]any{"v": 1, "phone": q.Phone, "time": q.Time, "nonce": q.Nonce, "sig": q.Sig})
	s := &search{
		phone: sha256.Sum256(phone), time: q.Time, toMac: toMac,
		signed: func() bool { return ed25519.Verify(phone, findWords(q.Time, nonce, phone), sig) },
	}
	switch len(q.Ticket) {
	case 0:
	case base64.RawURLEncoding.EncodedLen(32):
		s.what = aTicket
		if its := raw(q.Ticket, 32); its != nil {
			sum := Hash(sha256.Sum256(its))
			s.ticket = &sum
		}
	default:
		s.what, s.pass = aPass, q.Ticket
	}
	return s
}

// raw returns the bytes of a text in base64url without =, and nil when they are not so many.
func raw(text string, size int) []byte {
	b, err := base64.RawURLEncoding.Strict().DecodeString(text)
	if err != nil || len(b) != size || len(text) != base64.RawURLEncoding.EncodedLen(size) {
		return nil
	}
	return b
}

// findWords is what the iPhone signs.
func findWords(at uint64, nonce, phone []byte) []byte {
	return slices.Concat([]byte("iogrid sign-in help 1 find\x00"), binary.BigEndian.AppendUint64(nil, at), nonce, phone)
}

// finder has what the iPhones have asked.
type finder struct {
	tickets Tickets
	passes  Passes
	phones  Phones
	seats   seatLimiter // before limit
	limit   limiter     // for those with a ticket of ours, or a good pass
	others  limiter     // for all else: a flood of them shuts out none of those

	mu    sync.Mutex
	asked map[Hash]*asker // by the iPhone. Only those that came with a ticket or a pass get in here, so there are never many
}

// asker is one iPhone. Its times are the newest ones, the oldest of them first.
type asker struct {
	calls []time.Time // of all its questions
	went  []time.Time // of those that went on to a Mac
	runs  *found      // its search that is not over
}

// found is a search of an iPhone, which another question of it waits for.
type found struct {
	over chan struct{} // closed: the answer is there
	answer
}

// untilFree says how long it takes until one more may come, when most may come within this time. 0: now.
func untilFree(came []time.Time, most int, within time.Duration) time.Duration {
	if len(came) < most {
		return 0
	}
	return max(0, time.Until(came[len(came)-most].Add(within)))
}

// withNow keeps the newest ones, and no more than that.
func withNow(came []time.Time, most int) []time.Time {
	came = append(came, time.Now())
	return slices.Clone(came[max(0, len(came)-most):])
}

// tooOften says how long to wait. Only an iPhone on the list hears it, or one could try tickets and passes with it.
func tooOften(wait time.Duration) answer {
	seconds := int64((wait + time.Second - 1) / time.Second)
	in := fmt.Sprintf("%d s", seconds)
	if seconds > 60 {
		in = fmt.Sprintf("%d min", (seconds+59)/60)
	}
	a := refusal(http.StatusTooManyRequests, enough.code, "That was too often. Try again in "+in+".")
	a.retryAfter = strconv.FormatInt(seconds, 10)
	return a
}

func (d *Door) find(w http.ResponseWriter, r *http.Request) {
	a := d.found(r)
	// Here a limit alone says that. Anybody can come as often as he likes, so what it refuses is in no log.
	if a.code != enough.code {
		d.log.Info("an iPhone looked for a Mac", slog.String("ended", a.code))
	}
	a.write(w)
}

// found goes the same way, and says the same, whether there is any ticket or key at all or not.
func (d *Door) found(r *http.Request) answer {
	f := &d.finder
	question, no := read(r)
	s := readSearch(question)
	limit := &f.others
	var seat *Hash
	step := refused
	if s != nil && s.what == aPass {
		seat, step = f.passes.seat(s.pass, time.Now())
	}
	// One pass may come from many addresses. What is too much of it counts as if it brought none.
	if seat != nil {
		if step = f.seats.allow(*seat); step != good {
			seat = nil
		}
	}
	if _, ok := f.tickets.of(s); ok || seat != nil {
		limit = &f.limit
	}
	who := sharedserver.Caller(sharedserver.ClientIP(r.Header, r.RemoteAddr))
	if who == "" {
		d.unknown.Seen(d.log, r.RemoteAddr)
	}
	switch {
	case !d.may(limit, who):
		return enough
	case no.status != 0:
		return no
	case s == nil || !s.signed():
		return badFind
	case s.time > 1<<40 || time.Since(time.Unix(int64(s.time), 0)).Abs() > apart: //nolint:gosec // it is not that large
		return clock
	}
	// It goes on when the iPhone goes away: another question of it may wait for this one, and see line.Server.Help.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), answerWithin)
	defer cancel()
	may, step, err := f.may(ctx, s, seat, step)
	if s.what != "" {
		brought.WithLabelValues(s.what, step).Inc()
	}
	if err != nil {
		d.log.Error("nobody knows whether an iPhone may look for a Mac", slog.String("error", err.Error()))
		return macFailed
	} else if !may {
		return noneFree
	}
	return d.once(ctx, s)
}

// may says whether this iPhone is on the list, and puts it there when its ticket is good, or its pass. seat is that of a
// good pass, and step what became of the pass so far. It also returns what became of the ticket or the pass in the end.
func (f *finder) may(ctx context.Context, s *search, seat *Hash, step string) (is bool, _ string, err error) {
	known, _, err := f.phones.Mac(ctx, s.phone)
	if err != nil {
		return false, notKnown, err
	}
	t, isTicket := f.tickets.of(s)
	if isTicket = isTicket && time.Now().Before(t.Until); isTicket {
		step = good
	}
	switch {
	case len(f.tickets) == 0 && len(f.passes.Keys) == 0:
		return false, step, nil // without any ticket or key there is nobody, also not who came before
	case known || !isTicket && seat == nil:
		return known, step, nil
	case isTicket:
		if is, err = f.phones.Add(ctx, s.phone, *s.ticket, t.Phones); !is {
			step = refused
		}
	default:
		step, err = f.phones.Sit(ctx, s.phone, *seat, f.passes.NewSeats)
		if is = step == good; !is && err == nil {
			f.seats.refuse(*seat, step)
		}
	}
	if err != nil {
		return false, notKnown, err
	}
	return is, step, nil
}

// once searches for this iPhone. Two searches of it at the same time are one: it never gets two places by that.
func (d *Door) once(ctx context.Context, s *search) answer {
	f := &d.finder
	runs, isNew, no := f.begin(s.phone, len(d.lines.ForOthers()) > 0)
	switch {
	case runs == nil:
		return no
	case !isNew:
		select {
		case <-runs.over:
			return runs.answer
		case <-ctx.Done():
			return macFailed
		}
	}
	defer func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.asked[s.phone].runs = nil
		close(runs.over)
	}()
	runs.answer = d.search(ctx, s)
	return runs.answer
}

// begin counts one more question of this iPhone. It returns its search that runs already, or a new one, which the caller
// has to do. Without a search it says why there is none.
func (f *finder) begin(phone Hash, isMacThere bool) (runs *found, isNew bool, no answer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	its := f.asked[phone]
	if its == nil {
		its = &asker{}
		if f.asked == nil {
			f.asked = map[Hash]*asker{}
		}
		f.asked[phone] = its
	}
	wait := untilFree(its.calls, mostInARow, pause)
	if its.runs == nil {
		wait = max(wait, untilFree(its.went, mostInAnHour, time.Hour))
	}
	if wait > 0 {
		return nil, false, tooOften(wait)
	}
	its.calls = withNow(its.calls, mostInARow)
	switch {
	case its.runs != nil:
		return its.runs, false, answer{}
	case !isMacThere:
		return nil, false, noneFree
	}
	its.went = withNow(its.went, mostInAnHour)
	its.runs = &found{over: make(chan struct{}), answer: macFailed}
	return its.runs, true, answer{}
}

// search asks one Mac after the other, first the one where the iPhone was before. An iPhone has one place: when nobody
// knows whether a Mac has let it in, no other one is asked, and this one is the first the next time. So each is
// written down before it is asked, or a crash of ours could give the iPhone a second place.
func (d *Door) search(ctx context.Context, s *search) answer {
	phones := d.finder.phones
	_, before, err := phones.Mac(ctx, s.phone)
	places := d.lines.ForOthers()
	rand.Shuffle(len(places), func(i, j int) { places[i], places[j] = places[j], places[i] })
	was := func(p string) bool { h := placeHash(p); return bytes.Equal(h[:], before) }
	if i := slices.IndexFunc(places, was); i > 0 {
		places[0], places[i] = places[i], places[0]
	}
	for _, place := range places[:min(len(places), mostMacs)] {
		if err == nil && !was(place) {
			err = phones.Was(ctx, s.phone, placeHash(place))
		}
		if err != nil {
			break
		}
		if a, sure := d.letIn(ctx, place, s.toMac, was(place)); !sure {
			return macFailed
		} else if a.status == http.StatusOK {
			return a
		}
	}
	if err == nil && len(before) == len(Hash{}) {
		err = phones.Was(ctx, s.phone, Hash(before)) // its Mac may only be asleep
	}
	if err != nil {
		d.log.Error("nobody knows where an iPhone has its place", slog.String("error", err.Error()))
		return macFailed
	}
	return noneFree
}

func placeHash(place string) Hash { return sha256.Sum256([]byte(place)) }

// letIn asks one Mac. sure is false when the iPhone may have a place there now, and nobody says so. was is true when it
// had one there: then it still has it while the Mac has too much to do, or cannot say it.
func (d *Door) letIn(ctx context.Context, place string, question []byte, was bool) (a answer, sure bool) {
	ctx, cancel := context.WithTimeout(ctx, letInWithin)
	defer cancel()
	resp, err := d.lines.Help(ctx, place, letIn, question)
	switch {
	case errors.Is(err, line.ErrGone):
		return noneFree, true
	case errors.Is(err, line.ErrBusy):
		return enough, !was // it was not asked
	case err != nil:
		return macFailed, false
	}
	said := resp.StatusCode
	a = passed(letIn, resp)
	return a, a.status == http.StatusOK || said != http.StatusOK && (said != http.StatusBadGateway || !was)
}
