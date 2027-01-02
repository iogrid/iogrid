package direct

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/ai"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	shared "github.com/iogrid/iogrid/coordinator/shared/direct"
)

const (
	// oldestDoor is the first version of a door that may ask.
	oldestDoor = "1.0"

	mostUnits  = 1000 // of a pass
	leastUnits = 20   // for less nobody opens a way
	share      = 4    // one part of so many of the free credit at most: the next pass and another order find something

	mostNot    = 8
	largestAsk = 4 << 10

	// settling is what a pass may take that is begun in the ledger, also when its customer has gone. givingBack comes
	// after it.
	settling   = 15 * time.Second
	givingBack = 5 * time.Second

	// namedAgain is how often the log names a computer that misses the receipts of many.
	namedAgain = time.Hour
)

var jtiRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Door knows who a customer is, and which computers his calls may go to.
type Door interface {
	Caller(r *http.Request) (auth.Identity, *ai.No)
	Places(ctx context.Context, who auth.Identity, model string, passes func(ctx context.Context, runs []string) (map[string]map[string]int, error)) ([]ai.Place, *ai.No)
}

// Passes gives out the passes.
type Passes struct {
	Table  *Table
	Door   Door
	Ledger ai.Ledger
	Ways   Ways
	Signer interface {
		Sign(p shared.Pass) (string, error)
		Public() shared.Keys
	}
	Way     string   // where a door is introduced to its computer
	STUN    []string // two, with which a door finds out how it looks from outside
	Through bool     // the same call can still be made over our server
	Log     *slog.Logger

	mu    sync.Mutex
	named map[string]time.Time // when the log named a computer, see namedAgain
}

// Mount attaches the routes of the doors.
func (p *Passes) Mount(r chi.Router) {
	r.Get("/v1/direct/start", p.start)
	r.Get("/v1/direct/keys", p.keys)
	r.Post("/v1/direct/passes", p.ask)
}

func (p *Passes) start(w http.ResponseWriter, _ *http.Request) {
	answer(w, http.StatusOK, map[string]any{"stun": p.STUN, "oldest_door": oldestDoor})
}

// keys are asked for by computers and by vpn-svc, which keep them for a day.
func (p *Passes) keys(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "max-age=600")
	answer(w, http.StatusOK, p.Signer.Public())
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// question is what a door asks for.
type question struct {
	Kind  string   `json:"kind"`
	Model string   `json:"model"`
	Key   string   `json:"key"`
	Signs string   `json:"signs"`
	Not   []string `json:"not"`
	network
}

func (p *Passes) ask(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	who, no := p.Door.Caller(r)
	if no == nil {
		no = oldEnough(r.Header.Get("Iogrid-Door"))
	}
	var q question
	var from, signs [32]byte
	if no == nil {
		from, signs, no = read(w, r, &q)
	}
	if no != nil {
		no.Write(w)
		return
	}
	given, no := p.give(r.Context(), who, q, from, signs)
	if no != nil {
		no.Write(w)
		return
	}
	answer(w, http.StatusCreated, given)
}

func oldEnough(door string) *ai.No {
	oldest, _ := readVersion(oldestDoor)
	switch v, ok := readVersion(door); {
	case !ok:
		return wrong("The header Iogrid-Door has to say which version your door has.")
	case slices.Compare(v[:], oldest[:]) < 0:
		return ai.Refused(http.StatusBadRequest, "door_too_old", "This door is too old: ioGrid takes "+oldestDoor+" and newer. Please put a newer one in its place.", 0)
	}
	return nil
}

func wrong(message string) *ai.No {
	return ai.Refused(http.StatusBadRequest, "bad_request", message, 0)
}

func read(w http.ResponseWriter, r *http.Request, q *question) (from, signs [32]byte, no *ai.No) {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, largestAsk)).Decode(q); err != nil {
		return from, signs, wrong("The request cannot be read.")
	}
	from, okFrom := key32(q.Key)
	signs, okSigns := key32(q.Signs)
	switch {
	case q.Kind != shared.AI:
		return from, signs, wrong("kind has to be ai: nothing else goes directly yet.")
	case !okFrom || !okSigns:
		return from, signs, wrong("key and signs have to be keys of 32 bytes in base64url.")
	case q.Reach != "" && q.Reach != usual && q.Reach != hard && q.Reach != none:
		return from, signs, wrong("reach has to be usual, hard or none.")
	case len(q.Not) > mostNot || slices.ContainsFunc(q.Not, func(jti string) bool { return !jtiRe.MatchString(jti) }):
		return from, signs, wrong("not has to be a list of at most 8 passes.")
	}
	return from, signs, nil
}

// pass is what a door gets.
type pass struct {
	Pass     string    `json:"pass"`
	Computer string    `json:"computer"`
	Way      string    `json:"way"`
	Run      string    `json:"run"`
	Expires  time.Time `json:"expires_at"`
	Most     int64     `json:"most"`
}

var (
	noAnswer = ai.Refused(http.StatusServiceUnavailable, "try_again_later", "ioGrid cannot give out a pass at the moment. Please try again in 10 seconds.", 10*time.Second)
	notReady = ai.Refused(http.StatusServiceUnavailable, "model_not_ready", "No computer with this model is there at the moment. Please try again in 30 seconds.", 30*time.Second)
)

// give writes the row before it asks the ledger, and signs after both. So no pass is out that nobody would settle, and
// nothing is held that no row gives back, wherever this service dies. The limits are asked with the row: who is above them
// costs the ledger nothing.
func (p *Passes) give(ctx context.Context, who auth.Identity, q question, from, signs [32]byte) (pass, *ai.No) {
	switch missing, err := p.Table.missing(ctx, who.WorkspaceID, who.UserID); {
	case err != nil:
		return pass{}, p.fault(ctx, err)
	case missing:
		p.Log.WarnContext(ctx, "a workspace gets no pass: receipts of its doors are missing", "workspace_id", who.WorkspaceID)
		return pass{}, ai.Refused(http.StatusForbidden, "receipts_missing",
			"Your door has used computers of three owners in 24 hours and not said how much. Please look whether it was stopped while it was at work, or write to us.", 0)
	}
	places, no := p.Door.Places(ctx, who, q.Model, p.Table.doors)
	if no != nil {
		return pass{}, no
	}
	place, here, no := p.choose(ctx, who, q, signs, places)
	if no != nil {
		return pass{}, no
	}

	gone := ctx
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settling)
	defer cancel()
	issued := p.Table.now().Truncate(time.Second).UTC()
	g := given{
		jti: newJTI(), workspace: who.WorkspaceID, key: who.KeyName, orderedBy: who.UserID, run: place.Run, provider: place.Provider,
		owner: place.Owner, kind: q.Kind, signs: signs, issued: issued, expires: issued.Add(shared.Longest),
	}
	more, err := p.Table.insert(ctx, g)
	switch {
	case errors.Is(err, errTooMany):
		return pass{}, ai.Refused(http.StatusTooManyRequests, "too_many_passes",
			fmt.Sprintf("At most %d ways to computers can be open for one API key at the same time. An unused one ends after 10 minutes.", perKey), time.Minute)
	case errors.Is(err, errOwes):
		return pass{}, p.noWay()
	case errors.Is(err, builds.ErrWorkspaceClosed):
		return pass{}, notReady
	case err != nil:
		return pass{}, p.fault(ctx, err)
	}
	if g.most, g.own, no = p.begin(ctx, g, more); no != nil {
		return pass{}, no
	}
	stands, err := p.Table.stands(ctx, g)
	text := ""
	if err == nil && stands {
		text, err = p.Signer.Sign(shared.Pass{
			JTI: g.jti, From: from, Signs: signs, To: here.key, ToID: shared.ComputerMark(g.jti, g.provider), Kind: g.kind, Run: g.run, For: place.For, Most: g.most, Own: g.own, Issued: issued, Expires: g.expires,
		})
	}
	if err != nil || !stands || gone.Err() != nil { // or nobody is there any more to take it
		p.back(ctx, g)
		switch {
		case err != nil:
			return pass{}, p.fault(ctx, err)
		case !stands:
			return pass{}, notReady
		}
		return pass{}, noAnswer
	}
	p.Log.InfoContext(ctx, "a pass", "pass", g.jti, "model", q.Model, "most", g.most, "free", g.own, "passed_on", here.how == over)
	return pass{text, base64.RawURLEncoding.EncodeToString(here.key[:]), p.Way, g.run, g.expires, g.most}, nil
}

func (p *Passes) fault(ctx context.Context, err error) *ai.No {
	p.Log.ErrorContext(ctx, "a pass could not be given out", "error", err.Error())
	return noAnswer
}

// found is a computer that the door can reach.
type found struct {
	key [32]byte
	how how
}

// choose takes the best place that the door can reach: one of those that it has a pass to before all others, so that a
// tunnel stays where it is; then one that it reaches directly; then the order of the places. A computer that misses
// receipts comes after all that do not, and one where this workspace or this door has too many open is left out.
func (p *Passes) choose(ctx context.Context, who auth.Identity, q question, signs [32]byte, places []ai.Place) (ai.Place, found, *ai.No) {
	without, has, owes, err := p.Table.before(ctx, who.WorkspaceID, who.KeyName, q.Kind, q.Not, signs)
	if err != nil {
		return ai.Place{}, found{}, p.fault(ctx, err)
	}
	misses, err := p.Table.misses(ctx, who.WorkspaceID, providers(places))
	if err != nil {
		return ai.Place{}, found{}, p.fault(ctx, err)
	}
	p.name(ctx, misses)
	places = slices.DeleteFunc(places, func(at ai.Place) bool {
		return without[at.Provider] || misses[at.Provider].here >= missingHere || owes[at.Run] > mostOwed
	})
	if len(places) == 0 {
		return ai.Place{}, found{}, p.noWay()
	}
	all, err := p.Ways.Computers(ctx, providers(places))
	if err != nil {
		p.Log.ErrorContext(ctx, "nobody knows which computers can be reached directly", "error", err.Error())
		return ai.Place{}, found{}, p.noWay()
	}
	here := map[string]found{}
	passedOn := false
	for _, c := range all {
		key, ok := key32(c.Key)
		if f := (found{key, between(q.network, c.network)}); ok && c.Customers && f.how != not {
			here[c.ID] = f
			passedOn = passedOn || f.how == over
		}
	}
	if passedOn {
		if free, err := p.Ways.Carriers(ctx); err != nil || free <= 0 {
			if err != nil {
				p.Log.WarnContext(ctx, "nobody knows whether a computer can pass on, so none does", "error", err.Error())
			}
			for id, f := range here {
				if f.how == over {
					delete(here, id)
				}
			}
		}
	}
	places = slices.DeleteFunc(places, func(at ai.Place) bool { _, ok := here[at.Provider]; return !ok })
	if len(places) == 0 {
		return ai.Place{}, found{}, p.noWay()
	}
	place := slices.MinFunc(places, func(a, b ai.Place) int {
		return slices.Compare(order(a, has, here, misses), order(b, has, here, misses))
	})
	return place, here[place.Provider], nil
}

// order is smaller for a better place. Of two with the same the first one is taken.
func order(at ai.Place, has []string, here map[string]found, misses map[string]misses) []int {
	last := 0
	if misses[at.Provider].allOver >= missingAllOver {
		last = 1
	}
	before := slices.Index(has, at.Run)
	if before < 0 {
		before = len(has)
	}
	return []int{last, misses[at.Provider].here, before, int(straight - here[at.Provider].how)}
}

// providers are the computers of these places, each once.
func providers(places []ai.Place) (ids []string) {
	for _, at := range places {
		if !slices.Contains(ids, at.Provider) {
			ids = append(ids, at.Provider)
		}
	}
	return ids
}

// name writes down which computers miss the receipts of many workspaces, each once in an hour. This service runs once, so
// its memory is enough for that.
func (p *Passes) name(ctx context.Context, all map[string]misses) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.Table.now()
	maps.DeleteFunc(p.named, func(_ string, at time.Time) bool { return now.Sub(at) >= namedAgain })
	for provider, m := range all {
		if _, lately := p.named[provider]; lately || m.allOver < missingAllOver {
			continue
		}
		if p.named == nil {
			p.named = map[string]time.Time{}
		}
		p.named[provider] = now
		p.Log.WarnContext(ctx, "a computer says of many workspaces that they used it and did not sign, so it is chosen last", "provider_id", provider, "workspaces", m.allOver)
	}
}

func (p *Passes) noWay() *ai.No {
	message := "No computer with this model can be reached directly from your network at the moment."
	if !p.Through {
		message += " Please try again in 30 seconds."
	}
	return ai.Refused(http.StatusServiceUnavailable, "no_direct_way", message, 30*time.Second).Through(p.Through)
}

// begin holds as much as a pass may have and the customer can pay. A call that the ledger refuses is not written there, so
// the next, smaller question has the same number. more: see insert.
func (p *Passes) begin(ctx context.Context, g given, more int) (most int64, own bool, no *ai.No) {
	units := mostUnits
	for {
		free, err := p.Ledger.Begin(ctx, ai.Charge{
			Call: g.jti, Workspace: g.workspace, Key: g.key, OrderedBy: g.orderedBy, Run: g.run, Provider: g.provider, Owner: g.owner,
			Units: units, Leave: leaves(units, more), Hold: givenUp,
		})
		if err == nil {
			return int64(units), free, nil
		}
		refused := (*credit.Refusal)(nil)
		if !errors.As(err, &refused) {
			p.Log.ErrorContext(ctx, "the ledger does not answer, so there is no pass either", "pass", g.jti, "error", err.Error())
			p.back(ctx, g) // it may have heard the question
			return 0, false, ai.RefusedBy(err)
		}
		if units = less(units, more, refused); units == 0 {
			if err := p.Table.forget(ctx, g.jti); err != nil {
				p.Log.WarnContext(ctx, "the row of a pass that the ledger refuses stays for a minute", "pass", g.jti, "error", err.Error())
			}
			return 0, false, ai.RefusedBy(err)
		}
	}
}

// leaves is what has to stay free beside a pass of so many units: the other parts of the credit, and the least for each
// door that may still come. The smallest pass takes also the last of it.
func leaves(units, more int) int {
	if units <= leastUnits {
		return 0
	}
	return max((share-1)*units, more*leastUnits)
}

// less is what to ask for when units were too many: what fits into the free credit, when the ledger says how much that
// is, else half. 0: nothing smaller helps.
func less(units, more int, no *credit.Refusal) int {
	switch no.Code {
	case credit.Insufficient, credit.TryLater, credit.DailyLimit:
	default:
		return 0
	}
	if units <= leastUnits {
		return 0
	}
	next := units / 2
	if price := no.Needed / credit.Amount(units); no.Code != credit.DailyLimit && price > 0 {
		free := int(min(no.Available/price, share*mostUnits))
		next = min(free/share, free-more*leastUnits, units-1)
	}
	return max(next, leastUnits)
}

// back gives back what is held for a pass that nobody got. The row goes only when the ledger has taken that: it may also
// hear of the pass only after this, and then the row says it again, in a later round.
func (p *Passes) back(ctx context.Context, g given) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), givingBack)
	defer cancel()
	var err error
	if !g.own {
		err = p.Ledger.End(ctx, g.jti, g.workspace, 0)
	}
	if err == nil {
		err = p.Table.forget(ctx, g.jti)
	}
	if err != nil {
		p.Log.WarnContext(ctx, "what is held for a pass that nobody got goes back a little later", "pass", g.jti, "error", errors.Join(err, p.Table.end(ctx, g.jti)).Error())
	}
}

func newJTI() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // it never returns an error
	return hex.EncodeToString(b)
}
