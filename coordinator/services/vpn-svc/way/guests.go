package way

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"log/slog"
	"maps"
	mathrand "math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

// guestToken begins the credential of a guest: somebody at the VPN who goes out through a home that is not theirs
// (docs/contracts/vpn-way-v1.md, section 7, and ADR 0033).
const guestToken = "iogvg_"

const (
	// mostTakes is how many guests a home may let in at the same time, whatever it says.
	mostTakes = 50
	// arrives is how long a place at a home is kept for somebody who has just been given it.
	arrives = time.Minute
	// tries is how long a home and a device try before it counts that they find no way to each other.
	tries = 20 * time.Second
	// enoughShared in the last sharedDays is what gives the owner's account the month of the VPN for nothing.
	enoughShared = 24 * time.Hour
	sharedDays   = 7
)

// Guest is one connection through somebody else's home.
type Guest struct {
	// Session is its number in vpn_sessions, and Computer the home.
	Session, Computer string
	// PublicKey is its WireGuard key, 32 bytes, and SecretHash the SHA-256 of what it shows to come in.
	PublicKey, SecretHash []byte
}

// Guests keeps who may go out through somebody else's home.
type Guests interface {
	// Guest is one that still counts: ErrNoDevice when it has ended or is over, or when its customer is stopped.
	Guest(ctx context.Context, session string) (Guest, error)
	// GuestsOf are the sessions through this computer that still count.
	GuestsOf(ctx context.Context, computer string) ([]string, error)
	// GuestSeen notes that it is still there: it says until when a home's address was used by whom.
	GuestSeen(ctx context.Context, session string) error
	// EndGuests ends all sessions through this computer.
	EndGuests(ctx context.Context, computer string) error

	// SwitchOff remembers the owner's no from the website until the computer has written it down; then HasHeard forgets
	// it. IsOff reads it.
	SwitchOff(ctx context.Context, computer string) error
	HasHeard(ctx context.Context, computer string) error
	IsOff(ctx context.Context, computer string) (bool, error)

	// Shared adds to the time that a computer of this account was there for others today. SharedSince is that of the
	// last days, of all its computers.
	Shared(ctx context.Context, account, computer string, d time.Duration) error
	SharedSince(ctx context.Context, account string, days int) (time.Duration, error)
}

// Credential makes what a guest shows to come in, and the hash by which it is known again.
func Credential(session string) (credential string, secretHash []byte) {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret) // it never fails
	credential = guestToken + session + "_" + base64.RawURLEncoding.EncodeToString(secret)
	return credential, hash(credential)
}

func (h *Hub) guest(ctx context.Context, token, rest string) (*line, error) {
	if h.cfg.Guests == nil {
		return nil, ErrNoDevice
	}
	id, _, _ := strings.Cut(rest, "_")
	g, err := h.cfg.Guests.Guest(ctx, id)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare(hash(token), g.SecretHash) != 1 {
		return nil, ErrNoDevice
	}
	return &line{id: g.Session, through: g.Computer, key: g.PublicKey, ready: make(chan struct{}, 1)}, nil
}

// sees says whether a device, a guest or a door may know that this home is here.
func (l *line) sees(home *line) bool {
	if l.door != nil {
		return l.goesTo(home)
	}
	if home.barred {
		return false
	}
	if l.through != "" {
		return l.through == home.id && home.takes > 0
	}
	return l.account == home.account && !home.onlyGuests
}

// calls is how a device or a guest names a home. A guest never learns which computer it is, and a door knows its key.
func (l *line) calls(home *line) string {
	if l.door != nil {
		return text32(home.key)
	}
	if l.through != "" {
		return l.id
	}
	return home.id
}

// Place is a home that somebody may go out through now.
type Place struct {
	Computer string
	// Country is where it stands, two small letters.
	Country string
	// Key is its WireGuard key.
	Key string
}

// ErrNoHome: no home has a place now.
var ErrNoHome = errors.New("way: no home has a place for a guest now")

// Pick chooses a home for somebody, in one country or anywhere (""). It is one that has room; those come last through
// which nobody has got out yet, then those to which the last ones have found no way or only some do, then the ones with more
// guests. The place is kept for this session for a minute.
func (h *Hub) Pick(ctx context.Context, session, country string) (Place, error) {
	type choice struct {
		Place
		shut, far, guests, luck int
	}
	var all []choice
	h.mu.Lock()
	for id, l := range h.homes {
		if l.barred || l.isOutOfReach() || country != "" && country != l.country {
			continue
		}
		if n := h.guestsAt(l); n < l.takes {
			c := choice{Place{id, l.country, base64.StdEncoding.EncodeToString(l.key)}, 0, 0, n, mathrand.Int()}
			if !l.isOpen {
				c.shut = 1
			}
			if l.isFar || l.look.reach == "hard" && !l.look.v6 {
				c.far = 1
			}
			all = append(all, c)
		}
	}
	h.mu.Unlock()
	slices.SortFunc(all, func(a, b choice) int {
		return cmp.Or(cmp.Compare(a.shut, b.shut), cmp.Compare(a.far, b.far), cmp.Compare(a.guests, b.guests), cmp.Compare(a.luck, b.luck))
	})
	for _, c := range all[:min(len(all), 5)] {
		if h.cfg.Held != nil && h.cfg.Held(ctx, c.Computer) {
			continue
		}
		if h.keep(c.Computer, session) {
			return c.Place, nil
		}
	}
	return Place{}, ErrNoHome
}

// isOutOfReach: nobody comes straight to this home, so nobody is sent there.
func (l *line) isOutOfReach() bool { return l.look.reach == "none" && !l.look.v6 }

// Countries are those in which a home has room for a guest now, in two small letters. Anybody can read them, so they
// do not say how many homes there are.
func (h *Hub) Countries() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	all := []string{}
	for _, l := range h.homes {
		if !l.barred && !l.isOutOfReach() && l.country != "" && !slices.Contains(all, l.country) && h.guestsAt(l) < l.takes {
			all = append(all, l.country)
		}
	}
	slices.Sort(all)
	return all
}

// keep keeps a place at a home, if it still has one.
func (h *Hub) keep(computer, session string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	l := h.homes[computer]
	if l == nil || l.barred || h.guestsAt(l) >= l.takes {
		return false
	}
	if l.expected == nil {
		l.expected = map[string]time.Time{}
	}
	l.expected[session] = time.Now()
	return true
}

// guestsAt is how many guests are at a home or on their way to it.
func (h *Hub) guestsAt(home *line) int {
	n := 0
	for id, l := range h.devices {
		if l.through == home.id {
			n++
			delete(home.expected, id)
		}
	}
	maps.DeleteFunc(home.expected, func(_ string, at time.Time) bool { return time.Since(at) > arrives })
	return n + len(home.expected)
}

// ownDevices: a home says whether it is there for its owner's own devices. That is another yes than the one to guests.
func (h *Hub) ownDevices(l *line, yes bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if l.onlyGuests == !yes || h.homes[l.id] != l {
		return
	}
	l.onlyGuests = !yes
	maps.DeleteFunc(h.meetings, func(_ uint32, m *meeting) bool { return m.home == l && m.device.kind() == "own" })
	h.tellHomes(l.account)
}

// homeTakes: a home says how many guests it lets in from now on, and why none. 0 ends all that are there.
func (h *Hub) homeTakes(ctx context.Context, l *line, n int, waits string) {
	h.mu.Lock()
	l.wants, l.waits = min(max(n, 0), mostTakes), why(waits)
	h.mu.Unlock()
	h.settle(ctx, l)
}

// reasons are the words for why a home waits that the owner's page knows.
var reasons = []string{"battery", "elsewhere", "lists", "looks", "month", "paused"}

func why(waits string) string {
	if waits == "" || slices.Contains(reasons, waits) {
		return waits
	}
	return "other"
}

// mayShare says whether the computers of this account can be there for others.
func (h *Hub) mayShare(account string) bool {
	return h.cfg.Guests != nil && (slices.Contains(h.cfg.Hosts, Everybody) || slices.Contains(h.cfg.Hosts, account))
}

// settle makes how many guests a home gets out of what it says, of its owner's word from elsewhere, and of ours.
func (h *Hub) settle(ctx context.Context, l *line) {
	if !h.mayShare(l.account) {
		return
	}
	h.mu.Lock()
	n, noes, waits := l.wants, l.noes, l.waits != ""
	h.mu.Unlock()
	// A home that waits hears its owner's no as well.
	ours := ""
	if n > 0 || waits {
		may := h.mayTake(ctx, l)
		switch {
		case !may:
		// A computer that was off for long comes back with the program of then.
		case !l.hasLists:
			may, ours = false, "program"
		// People have asked for a home, and get none whose address says that it stands in a data center.
		case h.inDataCenter(l.id):
			may, ours = false, uplink.DataCenter
		}
		if !may {
			n = 0
		}
	}
	h.mu.Lock()
	n = min(n, l.wants)
	if l.noes != noes {
		n, ours = 0, "" // its owner has said no in the meantime
	}
	l.ours = ours
	had := l.takes
	if h.homes[l.id] != l || had == n {
		h.mu.Unlock()
		return
	}
	l.takes = n
	if n == 0 {
		h.allOver(l)
	} else {
		if had == 0 {
			l.since = time.Now()
		}
		h.tellGuests(l)
		h.visitIfDue(ctx, l)
	}
	h.mu.Unlock()
	if n == 0 {
		h.endGuests(ctx, l.id)
	}
}

// mayTake says whether a home that wants guests may have some.
func (h *Hub) mayTake(ctx context.Context, l *line) bool {
	off, err := h.cfg.Guests.IsOff(ctx, l.id)
	if err != nil {
		h.cfg.Log.Warn("nobody knows whether an owner has switched sharing off, so nobody is brought there", slog.String("error", err.Error()))
		return false
	}
	if off {
		h.mu.Lock()
		l.waits = "" // for its owner's page it is off already
		h.mu.Unlock()
		l.say(words{T: "stop"})
		return false
	}
	return h.cfg.Held == nil || !h.cfg.Held(ctx, l.id)
}

func (h *Hub) inDataCenter(id string) bool {
	if h.cfg.Uplink == nil {
		return false
	}
	u, known := h.cfg.Uplink(id)
	return known && u.Kind == uplink.DataCenter
}

// homeStopped: a home has written down its owner's no, so a later yes at the computer counts again.
func (h *Hub) homeStopped(ctx context.Context, l *line) {
	if h.cfg.Guests == nil {
		return
	}
	h.homeTakes(ctx, l, 0, "")
	if err := h.cfg.Guests.HasHeard(ctx, l.id); err != nil {
		h.cfg.Log.Warn("that a home has heard its owner's no is not written down", slog.String("error", err.Error()))
	}
}

// tellGuests tells the guests of a home whether it is here now. They wait for one that is away for a moment.
func (h *Hub) tellGuests(home *line) {
	for _, l := range h.devices {
		if l.through == home.id {
			l.say(words{T: "homes", Homes: h.homesOf(l)})
		}
	}
}

// allOver ends the guests of a home that is there for nobody any more.
func (h *Hub) allOver(home *line) {
	over := slices.Clone(home.guests)
	for id, l := range h.devices {
		if l.through == home.id && !slices.Contains(over, id) {
			over = append(over, id)
		}
	}
	for _, id := range over {
		h.guestOver(home, id)
	}
	home.expected = nil
}

func (h *Hub) endGuests(ctx context.Context, computer string) {
	limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := h.cfg.Guests.EndGuests(limited, computer); err != nil {
		h.cfg.Log.Warn("the connections through a home are over, and that is not written down", slog.String("error", err.Error()))
	}
}

// guestsOf are the guests whom a home may still have.
func (h *Hub) guestsOf(ctx context.Context, home string) ([]string, bool) {
	if h.cfg.Guests == nil {
		return []string{}, true
	}
	limited, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ids, err := h.cfg.Guests.GuestsOf(limited, home)
	if err != nil {
		h.cfg.Log.Warn("the guests of a home cannot be read", slog.String("error", err.Error()))
		return nil, false
	}
	return append([]string{}, ids...), true
}

// checkGuests looks once whether a home may still have guests, and these guests, and notes that it was there.
func (h *Hub) checkGuests(ctx context.Context, home *line) {
	if h.cfg.Guests == nil {
		return
	}
	h.settle(ctx, home)
	h.mu.Lock()
	before := slices.Clone(home.guests)
	tried, direct := false, false
	for _, m := range h.meetings {
		// A visit of ours comes through us in any case, which says nothing about the home.
		if m.home == home && !m.device.visitor {
			tried, direct = tried || time.Since(m.since) > tries, direct || m.direct
		}
	}
	home.isFar = !direct && (home.isFar || tried)
	shared := h.sharedNow(home)
	h.visitIfDue(ctx, home)
	h.mu.Unlock()
	if shared > 0 {
		if err := h.cfg.Guests.Shared(ctx, home.account, home.id, shared); err != nil {
			h.cfg.Log.Warn("that a home is there for others is not written down", slog.String("error", err.Error()))
		}
	}
	if len(before) == 0 {
		return
	}
	now, ok := h.guestsOf(ctx, home.id)
	if !ok {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, id := range before {
		if !slices.Contains(now, id) {
			h.guestOver(home, id)
		}
	}
}

// GuestsOver ends guests whose connections are over already. Their places are free for others at once.
func (h *Hub) GuestsOver(sessions []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, id := range sessions {
		var at *line
		for _, home := range h.homes {
			if _, comes := home.expected[id]; comes || slices.Contains(home.guests, id) {
				at = home
			}
		}
		h.guestOver(at, id)
	}
}

// guestOver ends everything of a guest at once, also what goes straight to the home.
func (h *Hub) guestOver(home *line, id string) {
	if home != nil {
		delete(home.expected, id)
		home.guests = slices.DeleteFunc(home.guests, func(g string) bool { return g == id })
		home.say(words{T: "removed", Device: id})
	}
	if l := h.devices[id]; l != nil && l.through != "" {
		h.forget(l)
		delete(h.devices, id) // it has no place any more, and is not introduced again while its line ends
		l.say(words{T: "gone", Why: "removed"})
		time.AfterFunc(2*time.Second, func() { l.close(ErrNoDevice) })
	}
}

// checkGuest looks once whether a guest still counts.
func (h *Hub) checkGuest(ctx context.Context, l *line) {
	if _, err := h.cfg.Guests.Guest(ctx, l.id); errors.Is(err, ErrNoDevice) {
		h.mu.Lock()
		h.guestOver(h.homes[l.through], l.id)
		h.mu.Unlock()
		return
	}
	if err := h.cfg.Guests.GuestSeen(ctx, l.id); err != nil {
		h.cfg.Log.Warn("until when a guest was there is not written down", slog.String("error", err.Error()))
	}
}

// shareShown is a computer whose owner shares, for the owner's page. Waits: why nobody can come now.
type shareShown struct {
	ID     string `json:"id"`
	Takes  int    `json:"takes"`
	Guests int    `json:"guests"`
	Waits  string `json:"waits,omitempty"`
}

func (h *Hub) sharesOf(account string) []shareShown {
	all := []shareShown{}
	for id, l := range h.homes {
		if waits := cmp.Or(l.waits, l.ours); l.account == account && !l.barred && (l.takes > 0 || waits != "") {
			all = append(all, shareShown{ID: id, Takes: l.takes, Guests: h.guestsAt(l), Waits: waits})
		}
	}
	slices.SortFunc(all, func(a, b shareShown) int { return cmp.Compare(a.ID, b.ID) })
	return all
}

// stopSharing is the owner's no from the website. The guests are out at once; the computer hears it now, or when it
// comes back, and writes it down. Nobody can say yes from here.
func (h *Hub) stopSharing(w http.ResponseWriter, r *http.Request) {
	account, id := chi.URLParam(r, "account"), chi.URLParam(r, "id")
	is, err := h.cfg.Computer(r.Context(), id)
	if err != nil {
		h.failed(w, r, err)
		return
	}
	if is.Owner != account || account == "" {
		svcauth.Error(w, http.StatusNotFound, "not_found", "there is no such computer")
		return
	}
	if err := h.cfg.Guests.SwitchOff(r.Context(), id); err != nil {
		h.failed(w, r, err)
		return
	}
	h.mu.Lock()
	if l := h.homes[id]; l != nil {
		l.noes++
		l.takes, l.waits, l.ours = 0, "", ""
		l.say(words{T: "stop"})
		h.allOver(l)
	}
	h.mu.Unlock()
	h.endGuests(r.Context(), id)
	w.WriteHeader(http.StatusNoContent)
}

// shared is what the owner's page shows: the computers that are there for others, where none can be, and whether the
// account has shared enough to have its month for nothing. Whose computers can be there for nobody reads what everybody
// reads while homes are off.
func (h *Hub) shared(w http.ResponseWriter, r *http.Request) {
	account := chi.URLParam(r, "account")
	if !h.mayShare(account) {
		svcauth.Error(w, http.StatusNotFound, "not_found", "the computers of this account can be there for nobody else")
		return
	}
	d, err := h.cfg.Guests.SharedSince(r.Context(), account, sharedDays)
	if err != nil {
		h.failed(w, r, err)
		return
	}
	h.mu.Lock()
	homes := h.sharesOf(account)
	h.mu.Unlock()
	answer(w, http.StatusOK, map[string]any{"homes": homes, "not_offered_in": h.cfg.NotOfferedIn,
		"minutes": int(d.Minutes()), "needs_minutes": int(enoughShared.Minutes()), "days": sharedDays, "enough": d >= enoughShared})
}
