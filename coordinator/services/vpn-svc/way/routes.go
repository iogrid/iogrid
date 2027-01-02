package way

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"golang.org/x/time/rate"

	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

const (
	codeHolds = 10 * time.Minute
	// deviceToken begins the credential of a device; that of a computer begins otherwise.
	deviceToken = "iogvd_"
)

// words are all that the ends and we say to each other.
type words struct {
	T string `json:"t"`
	V int    `json:"v,omitempty"`

	STUN    []string    `json:"stun,omitempty"`
	Devices *[]string   `json:"devices,omitempty"`
	Homes   *[]homeHere `json:"homes,omitempty"`

	Conn   uint32 `json:"conn,omitempty"`
	Key    string `json:"key,omitempty"`
	PSK    string `json:"psk,omitempty"`
	Device string `json:"device,omitempty"`
	Name   string `json:"name,omitempty"`
	Home   string `json:"home,omitempty"`
	Why    string `json:"why,omitempty"`
	Direct *bool  `json:"direct,omitempty"`
	// Hide: this device tells the home no address of its own, so no direct way leads there.
	Hide bool `json:"hide,omitempty"`

	// Reach and V6 are how an end looks from outside; Customers: the owner of this computer has said yes to customers;
	// Pass is that of a customer's door, whole, for the computer that checks it once more; At is where the line of the other
	// end comes from, when that is somebody else's.
	Reach     string `json:"reach,omitempty"`
	V6        bool   `json:"v6,omitempty"`
	Customers bool   `json:"customers,omitempty"`
	Pass      string `json:"pass,omitempty"`
	At        string `json:"at,omitempty"`

	// Guests: whom a home may have let in; Shares: we bring guests to a home like this one; Guest: this one is a guest;
	// Takes: how many a home lets in now; OnlyGuests: it is not there for its owner's own devices; Waits: why it lets
	// in none although its owner has said yes. Lists: its program keeps guests off the hosts on our lists.
	Guests     *[]string `json:"guests,omitempty"`
	Shares     bool      `json:"shares,omitempty"`
	Guest      bool      `json:"guest,omitempty"`
	Takes      int       `json:"takes,omitempty"`
	OnlyGuests bool      `json:"only_guests,omitempty"`
	Waits      string    `json:"waits,omitempty"`
	Lists      bool      `json:"lists,omitempty"`
}

type homeHere struct {
	ID   string `json:"id"`
	Line uint32 `json:"line"`
}

func (w words) bytes() []byte {
	b, err := json.Marshal(w)
	if err != nil {
		panic(err) // nothing in it can fail
	}
	return b
}

func compare(a, b string) int { return cmp.Compare(a, b) }

// Mount adds the routes. Those under /internal are for our own services only: the caller has made sure whose account
// it is.
func (h *Hub) Mount(r chi.Router) {
	r.Get("/v1/vpn/way", h.way)
	r.Group(func(r chi.Router) {
		r.Use(h.ours)
		r.Get("/internal/v1/vpn/way/computers", h.computers)
		r.Get("/internal/v1/vpn/way/carriers", h.carriers)
	})
	h.MountOff(r)
	if h.cfg.OnlyDoors {
		return
	}
	r.Post("/v1/vpn/devices", h.join)
	r.Group(func(r chi.Router) {
		r.Use(h.ours)
		r.Post("/internal/v1/vpn/accounts/{account}/device-codes", h.newCode)
		r.Get("/internal/v1/vpn/accounts/{account}/devices", h.list)
		r.Delete("/internal/v1/vpn/accounts/{account}/devices/{id}", h.remove)
		if h.cfg.Guests != nil {
			r.Delete("/internal/v1/vpn/accounts/{account}/homes/{id}/guests", h.stopSharing)
			r.Get("/internal/v1/vpn/accounts/{account}/shared", h.shared)
		}
	})
}

// MountOff adds the one route that is there while everything else here is off: whoever leaves us leaves no device behind.
func (h *Hub) MountOff(r chi.Router) {
	r.With(h.ours).Delete("/internal/v1/vpn/accounts/{account}", h.removeAll)
}

// ours lets our own services through.
func (h *Hub) ours(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !svcauth.Allowed(r, h.cfg.ServiceToken) {
			svcauth.Refuse(w, h.cfg.ServiceToken)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func hash(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

// way opens the line of a home, of a device or of a door.
func (h *Hub) way(w http.ResponseWriter, r *http.Request) {
	l, err := h.who(r)
	if err != nil {
		if providerauth.RefuseKind(w, err) {
			return
		}
		if errors.Is(err, errOff) {
			http.NotFound(w, r)
			return
		}
		if errors.Is(err, ErrNoPass) {
			svcauth.Error(w, http.StatusUnauthorized, "pass", "this pass does not count, or not any more")
			return
		}
		if errors.Is(err, ErrNoDevice) || errors.Is(err, providerauth.ErrInvalid) {
			svcauth.Error(w, http.StatusUnauthorized, "unauthenticated", "this computer or device is not known here")
			return
		}
		a := fault.New(r, err, fault.TryAgain)
		svcauth.Error(w, a.Status, a.Code, a.Message)
		return
	}
	socket, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{protocol}, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return // it has been answered
	}
	defer func() { _ = socket.CloseNow() }()
	if socket.Subprotocol() != protocol {
		_ = socket.Close(websocket.StatusPolicyViolation, "the protocol is "+protocol)
		return
	}
	l.socket = socket
	// The request's own limit of time is not meant for this.
	ctx, cancel := sharedserver.UntilStop(context.WithoutCancel(r.Context()))
	defer cancel()
	if err := l.hello(ctx); err != nil {
		_ = socket.Close(websocket.StatusPolicyViolation, "it has not said who it is")
		return
	}
	err = h.serve(ctx, l)
	h.cfg.Log.Debug("a line of the VPN has ended", slog.Bool("home", l.home), slog.Any("error", err))
	if ctx.Err() != nil {
		_ = socket.Close(websocket.StatusGoingAway, "come back in a moment")
	}
}

// errOff: a device comes while the VPN through a home is off. It hears what it hears where nothing of this is on, because a
// device that is not known goes away for good.
var errOff = errors.New("way: the VPN through a home is off")

func (h *Hub) who(r *http.Request) (*line, error) {
	token := svcauth.Bearer(r.Header)
	if isPass(token) {
		return h.door(r.Context(), token, h.caller(r))
	}
	guest, isGuest := strings.CutPrefix(token, guestToken)
	rest, ok := strings.CutPrefix(token, deviceToken)
	if h.cfg.OnlyDoors && (isGuest || ok) {
		return nil, errOff
	}
	if isGuest {
		l, err := h.guest(r.Context(), token, guest)
		if err == nil {
			l.address = h.caller(r)
		}
		return l, err
	}
	if !ok {
		id, limited, err := h.shows(r.Context(), token)
		if err != nil {
			return nil, err
		}
		is, err := h.cfg.Computer(r.Context(), id)
		if err != nil {
			return nil, err
		}
		if is.Owner == "" {
			return nil, providerauth.ErrInvalid // nobody's computer has no devices
		}
		return &line{home: true, id: id, credential: token, account: is.Owner, address: h.caller(r), limited: limited, barred: limited || h.bars(is.Owner, is),
			country: strings.ToLower(is.Country), ready: make(chan struct{}, 1)}, nil
	}
	id, _, _ := strings.Cut(rest, "_")
	d, err := h.cfg.Store.Device(r.Context(), id)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare(hash(token), d.SecretHash) != 1 {
		return nil, ErrNoDevice
	}
	if err := h.cfg.Store.Seen(r.Context(), id); err != nil {
		h.cfg.Log.Warn("when a device came is not written down", slog.String("error", err.Error()))
	}
	return &line{id: d.ID, account: d.Account, key: d.PublicKey, name: d.Name, ready: make(chan struct{}, 1)}, nil
}

// hello reads the first words of an end.
func (l *line) hello(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	kind, message, err := l.socket.Read(ctx)
	if err != nil {
		return err
	}
	var said words
	if kind != websocket.MessageText || json.Unmarshal(message, &said) != nil || said.V != 1 {
		return errors.New("way: no words that we know")
	}
	want := "device"
	l.hides = said.Hide
	if l.home {
		want = "home"
		if l.key, err = key(said.Key); err != nil {
			return err
		}
		l.wants, l.onlyGuests, l.waits = min(max(said.Takes, 0), mostTakes), said.OnlyGuests, why(said.Waits)
		l.hasLists, l.customers = said.Lists, said.Customers
	}
	l.first = said
	if said.T != want {
		return fmt.Errorf("way: it is a %s and says %q", want, said.T)
	}
	return nil
}

func key(s string) ([]byte, error) {
	k, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(k) != 32 || slices.Max(k) == 0 {
		return nil, errors.New("way: no key")
	}
	return k, nil
}

// hear takes the words of an end.
func (h *Hub) hear(ctx context.Context, l *line, message []byte) error {
	var said words
	if len(message) > 4096 || json.Unmarshal(message, &said) != nil {
		return errors.New("way: no words")
	}
	switch {
	case said.T == "connect" && !l.home:
		if err := l.asks.Wait(ctx); err != nil {
			return err
		}
		if l.door != nil && !time.Now().Before(l.door.Expires) {
			return ErrNoPass // as check says it, which may be a moment late
		}
		h.introduce(l, said.Home)
	case said.T == "reach":
		h.mu.Lock()
		h.seenAs(l, said)
		h.mu.Unlock()
	case (said.T == "takes" || said.T == "stopped") && l.home:
		if err := l.asks.Wait(ctx); err != nil {
			return err
		}
		if said.T == "stopped" {
			h.homeStopped(ctx, l)
		} else {
			h.ownDevices(l, !said.OnlyGuests)
			h.takesCustomers(l, said.Customers)
			h.homeTakes(ctx, l, said.Takes, said.Waits)
		}
	case said.T == "no" && l.home:
		// The home does not let it in: another key than before stands behind the name of the device.
		h.mu.Lock()
		if m := h.meetings[said.Conn]; m != nil && m.home == l {
			why := "refused"
			if m.device.door != nil && said.Why == "pass" {
				why = said.Why
			}
			m.device.say(words{T: "no", Conn: said.Conn, Why: why})
			delete(h.meetings, said.Conn)
		}
		h.mu.Unlock()
	case said.T == "way" && l.home && said.Direct != nil:
		h.mu.Lock()
		if m := h.meetings[said.Conn]; m != nil && m.home == l && m.direct != *said.Direct {
			m.direct = *said.Direct
			if m.direct && !m.isCounted {
				m.isCounted = true
				h.opens.WithLabelValues(m.device.kind(), "direct").Inc()
			}
			h.ways.WithLabelValues(fmt.Sprint(m.direct)).Inc()
		}
		h.mu.Unlock()
	}
	return nil // whatever is newer than this program is nothing
}

// ---- Codes and devices ----

// No letter or number that is taken for another one.
const letters = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

func newCode() string {
	var b strings.Builder
	for b.Len() < 11 {
		if b.Len() == 5 {
			b.WriteByte('-')
		}
		var one [1]byte
		_, _ = rand.Read(one[:])
		// 248 is a multiple of 31: each letter is as likely as any other.
		if one[0] < 248 {
			b.WriteByte(letters[int(one[0])%len(letters)])
		}
	}
	return b.String()
}

// tidy makes the code of what somebody has typed.
func tidy(code string) string {
	code = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == '-' {
			return -1
		}
		return unicode.ToUpper(r)
	}, code)
	if len(code) != 10 {
		return ""
	}
	return code[:5] + "-" + code[5:]
}

func (h *Hub) newCode(w http.ResponseWriter, r *http.Request) {
	code := newCode()
	until := time.Now().Add(codeHolds).UTC().Truncate(time.Second)
	if err := h.cfg.Store.AddCode(r.Context(), hash(code), chi.URLParam(r, "account"), until); err != nil {
		h.failed(w, r, err)
		return
	}
	h.codes.WithLabelValues("made").Inc()
	answer(w, http.StatusCreated, map[string]any{"code": code, "expires_at": until})
}

func (h *Hub) join(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	who := h.caller(r)
	if h.wrong.tooMany(who) {
		h.codes.WithLabelValues("refused").Inc()
		svcauth.Error(w, http.StatusTooManyRequests, "too_many", "too many wrong codes; wait a minute")
		return
	}
	var ask struct {
		Code      string `json:"code"`
		Name      string `json:"name"`
		PublicKey string `json:"public_key"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&ask); err != nil {
		svcauth.Error(w, http.StatusBadRequest, "invalid_argument", "this is no order for a device")
		return
	}
	public, err := key(ask.PublicKey)
	if err != nil {
		svcauth.Error(w, http.StatusBadRequest, "invalid_argument", "the key of the device is none")
		return
	}
	name := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, ask.Name))
	if letters := []rune(name); len(letters) > 60 {
		name = string(letters[:60])
	}
	id := uuid.NewString()
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	token := deviceToken + id + "_" + base64.RawURLEncoding.EncodeToString(secret)
	d, err := h.cfg.Store.UseCode(r.Context(), hash(tidy(ask.Code)), Device{ID: id, Name: cmp.Or(name, "device"), PublicKey: public, SecretHash: hash(token)})
	switch {
	case errors.Is(err, ErrNoCode):
		h.wrong.count(who)
		h.codes.WithLabelValues("wrong").Inc()
		svcauth.Error(w, http.StatusNotFound, "no_such_code", "this code is not valid any more; ask for a new one on your page")
	case errors.Is(err, ErrTooMany):
		h.codes.WithLabelValues("full").Inc()
		svcauth.Error(w, http.StatusConflict, "too_many_devices", fmt.Sprintf("there are %d devices already; remove one on your page first", MostDevices))
	case err != nil:
		h.failed(w, r, err)
	default:
		h.codes.WithLabelValues("used").Inc()
		answer(w, http.StatusCreated, map[string]string{"device": d.ID, "name": d.Name, "credential": token})
	}
}

// caller is the line of the internet that a call comes from: its address, or in IPv6 the /56 that one home may have for
// itself. It is "" when the entry in front does not pass the address on, and then nobody knows who stands at which line.
func (h *Hub) caller(r *http.Request) string {
	address := sharedserver.ClientIP(r.Header, r.RemoteAddr)
	who := sharedserver.Caller(address)
	if who == "" {
		h.unknown.Seen(h.cfg.Log, address)
	}
	if p, err := netip.ParsePrefix(who); err == nil {
		return netip.PrefixFrom(p.Addr(), 56).Masked().String()
	}
	return who
}

// wrongCodes counts those of each address: ten, and then one in six seconds. Without an address ("") it counts none:
// that would be one count for everybody, and whoever sends wrong codes would keep all others out. What nobody can guess is
// the code itself: it has 31^10 possibilities, lives for ten minutes, and an account has one at a time.
type wrongCodes struct {
	mu  sync.Mutex
	all map[string]*rate.Limiter
}

func (t *wrongCodes) tooMany(who string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	l := t.all[who]
	return l != nil && l.Tokens() < 1
}

func (t *wrongCodes) count(who string) {
	if who == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.all) > 10_000 || t.all == nil {
		t.all = map[string]*rate.Limiter{}
	}
	if t.all[who] == nil {
		t.all[who] = rate.NewLimiter(rate.Every(6*time.Second), 10)
	}
	t.all[who].Allow()
}

type deviceShown struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	CreatedAt time.Time  `json:"created_at"`
	LastSeen  *time.Time `json:"last_seen_at,omitempty"`
	Here      bool       `json:"here"`
	// Home is the computer that it goes through now, and Direct whether straight to it.
	Home   string `json:"home,omitempty"`
	Direct *bool  `json:"direct,omitempty"`
}

func (h *Hub) list(w http.ResponseWriter, r *http.Request) {
	account := chi.URLParam(r, "account")
	devices, err := h.cfg.Store.Devices(r.Context(), account)
	if err != nil {
		h.failed(w, r, err)
		return
	}
	shown := make([]deviceShown, 0, len(devices))
	h.mu.Lock()
	for _, d := range devices {
		s := deviceShown{ID: d.ID, Name: d.Name, CreatedAt: d.CreatedAt, Here: h.devices[d.ID] != nil}
		if d.LastSeen.Unix() > 0 {
			s.LastSeen = &d.LastSeen
		}
		newest := uint32(0)
		for id, m := range h.meetings {
			if m.device.id == d.ID && id > newest {
				newest = id
				s.Home, s.Direct = m.home.id, &m.direct
			}
		}
		if s.Direct != nil {
			direct := *s.Direct
			s.Direct = &direct
		}
		shown = append(shown, s)
	}
	homes := h.homesOf(&line{account: account})
	h.mu.Unlock()
	answer(w, http.StatusOK, map[string]any{"devices": shown, "homes": homes, "not_offered_in": h.cfg.NotOfferedIn})
}

func (h *Hub) remove(w http.ResponseWriter, r *http.Request) {
	account, id := chi.URLParam(r, "account"), chi.URLParam(r, "id")
	err := h.cfg.Store.Remove(r.Context(), account, id)
	if errors.Is(err, ErrNoDevice) {
		svcauth.Error(w, http.StatusNotFound, "not_found", "there is no such device")
		return
	}
	if err != nil {
		h.failed(w, r, err)
		return
	}
	h.removed(account, id)
	w.WriteHeader(http.StatusNoContent)
}

// removeAll is for whoever deletes their account. It may be called again and again.
func (h *Hub) removeAll(w http.ResponseWriter, r *http.Request) {
	account := chi.URLParam(r, "account")
	gone, err := h.cfg.Store.RemoveAll(r.Context(), account)
	if err != nil {
		h.failed(w, r, err)
		return
	}
	for _, id := range gone {
		h.removed(account, id)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Hub) failed(w http.ResponseWriter, r *http.Request, err error) {
	a := fault.New(r, err, fault.TryAgain)
	svcauth.Error(w, a.Status, a.Code, a.Message)
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// Homes says which computer shows a credential: providers-svc knows the keys, and which of them may give their
// internet away at all.
func Homes(providersURL, serviceToken string) func(ctx context.Context, credential string) (id string, err error) {
	return computers(providersURL, serviceToken, providerauth.KindBandwidth)
}

// Works says the same of every computer, whatever work it is there for. What it may do for a customer is asked where the
// pass is given.
func Works(providersURL, serviceToken string) func(ctx context.Context, credential string) (id string, err error) {
	return computers(providersURL, serviceToken, providerauth.EveryKind)
}

func computers(providersURL, serviceToken, kind string) func(ctx context.Context, credential string) (id string, err error) {
	keys := providerauth.RemoteKeys(providersURL, serviceToken, kind)
	return func(ctx context.Context, credential string) (string, error) {
		return providerauth.Verify(ctx, credential, keys)
	}
}
