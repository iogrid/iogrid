package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	pb "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/vpn/v1"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
)

// A month without a limit is paid at billing-svc from a balance that has an owner with a name, and used here by a
// customer who is only a number. The app makes a secret, and pays with a fingerprint of a fingerprint of it. It shows
// the secret here alone: with the first of the two we open the month at billing-svc, and we keep another one. The claim
// that billing-svc keeps is one more of the secret, so every device that has the secret can finish what another one began.
//
// Whoever shows the secret uses the month: that is how somebody takes it to five devices. They carry the secret from one
// to the other themselves. Each has a place of its own here, and the fingerprints of the places are made from the secret,
// so our books do not say which devices are of one person, and of none which balance has paid.
//
// A month is followed by the one that is paid with the next secret, which is a fingerprint of the one before. So a device
// has the same secret for ever, and a month that one of them buys is there for all.

// Months uses a paid month at billing-svc.
type Months interface {
	// Claim returns nil also when this claim has used the month before.
	Claim(ctx context.Context, open, claim string) error
}

// What Claim says when repeating it changes nothing.
var (
	errNotPaid   = errors.New("this month is not paid")
	errMonthUsed = errors.New("this month was used by somebody else")
)

// share is what a customer has used of this month's free share, and what that means. A paid tier and a paid month
// have no limit. With an error nobody knows, and then nobody is stopped.
func share(ctx context.Context, st store.Store, customer uuid.UUID, tier string) (used uint64, state pb.QuotaState, err error) {
	if !isFreeTier(tier) {
		return 0, pb.QuotaState_QUOTA_STATE_OK, nil
	}
	if used, err = st.SumCustomerBytesThisMonth(ctx, customer); err != nil {
		return 0, pb.QuotaState_QUOTA_STATE_OK, err
	}
	if state = computeQuotaState(tier, used); state == pb.QuotaState_QUOTA_STATE_OK {
		return used, state, nil
	}
	until, err := st.PaidUntil(ctx, customer)
	if err != nil || time.Now().Before(until) {
		return used, pb.QuotaState_QUOTA_STATE_OK, err
	}
	return used, state, nil
}

// shareOf is the same for a session that runs. That of a signed-in device has no free share, and its balance decides.
func shareOf(ctx context.Context, st store.Store, s *store.Session) (used uint64, state pb.QuotaState, err error) {
	if s.KeyID.Valid {
		return 0, pb.QuotaState_QUOTA_STATE_OK, nil
	}
	return share(ctx, st, s.CustomerID, "")
}

// letInByAMonth says of a customer who may connect that a paid month is why.
func letInByAMonth(used uint64, state pb.QuotaState) bool {
	return used >= FreeTierQuotaBytes && state == pb.QuotaState_QUOTA_STATE_OK
}

// takenOffMeanwhile ends the new session of such a customer if he was taken off the month after it had let him in. Taking
// off ends what it finds, and this is what came after it.
func takenOffMeanwhile(ctx context.Context, st store.Store, customer, session uuid.UUID) (used uint64, is bool) {
	used, state, err := share(ctx, st, customer, "")
	if err != nil || state != pb.QuotaState_QUOTA_STATE_EXHAUSTED {
		return used, false
	}
	// If this fails, nobody has told him yet whom to connect to, and nobody will.
	_ = st.TerminateSession(context.WithoutCancel(ctx), session, store.ExitReasonTakenOff)
	return used, true
}

const (
	pathMonths  = "/v1/vpn/months"
	pathTakeOff = "/v1/vpn/months/take-off"
)

// MountMonths registers the routes of the paid months.
func MountMonths(r chi.Router, st store.Store, customers APIKeyValidator, balances Balances, months Months, stops Stops, logger *slog.Logger) {
	m := monthRoutes{st, customers, balances, months, stops, logger}
	r.Post(pathMonths, m.use)
	r.Post(pathTakeOff, m.takeOff)
	r.Get("/v1/vpn/customers/{customerID}/plan", m.plan)
}

type monthRoutes struct {
	st        store.Store
	customers APIKeyValidator
	balances  Balances
	months    Months
	stops     Stops
	logger    *slog.Logger
}

var monthSecret = regexp.MustCompile(`^[0-9a-f]{64}$`)

func fingerprint(what string, of ...string) string {
	sum := sha256.Sum256([]byte("ioGrid VPN month, " + what + "\n" + strings.Join(of, "\n")))
	return hex.EncodeToString(sum[:])
}

// maxMonths is how many months can follow from one secret. After ten years the app takes a new one.
const maxMonths = 120

// monthCode is the secret of somebody's first month, and with it all that follow.
type monthCode string

// secrets are those of the months that follow from a code.
func (c monthCode) secrets() []string {
	all := []string{string(c)}
	for len(all) < maxMonths {
		all = append(all, fingerprint("next", all[len(all)-1]))
	}
	return all
}

// nameOf is what the devices of a month call the one that has this place. It is not made from the customer: his number has
// 16 digits, so somebody who knows all the rest of a fingerprint tries them all, and the number is all that his VPN asks for.
func nameOf(place string) string { return fingerprint("device", place)[:16] }

// opened is under which fingerprint a month is opened: that of its first place.
func opened(secret string) string { return fingerprint("used", secret) }

func placesOf(secrets []string) [][]string {
	all := make([][]string, len(secrets))
	for i, secret := range secrets {
		all[i] = []string{opened(secret)}
		for n := 2; n <= store.MonthPlaces; n++ {
			all[i] = append(all[i], fingerprint("used", secret, strconv.Itoa(n)))
		}
	}
	return all
}

// monthRequest is the body of both calls. The key is in it, as for a session: whoever buys a month before his first
// connection becomes a customer here. The secret is never in an address, which others write down.
type monthRequest struct {
	APIKey string `json:"api_key"`
	Secret string `json:"secret"`
	// Kind is what the other devices read in the list.
	Kind string `json:"kind"`
	// Back puts a device on the month again that was taken off it.
	Back bool `json:"back"`
	// Device is which one to take off; without it the one that asks.
	Device string `json:"device"`
}

var deviceKind = regexp.MustCompile(`^(iphone|ipad|mac|windows|android|linux)?$`)

func (m monthRoutes) read(w http.ResponseWriter, r *http.Request) (in monthRequest, customer uuid.UUID, device, ok bool) {
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil || in.APIKey == "" || !monthSecret.MatchString(in.Secret) || !deviceKind.MatchString(in.Kind) {
		respondError(w, http.StatusBadRequest, "api_key and secret (64 hex) are needed; kind is iphone, ipad, mac, windows, android or linux")
		return in, customer, false, false
	}
	var unpaid error
	key, err := m.customers.Validate(fromWith(r, m.paid(in.Secret, &unpaid)), in.APIKey)
	if errors.Is(err, errNetworkStopped) {
		// A paid month would have been let in from there, so the trouble is the code.
		if errors.Is(unpaid, errNotPaid) {
			respondError(w, http.StatusNotFound, "this month is not paid")
			return in, customer, false, false
		}
		err = unpaid
	}
	if err != nil && !errors.Is(err, errInvalidKey) {
		respondFault(w, r, err)
		return in, customer, false, false
	}
	customer, idErr := uuid.Parse(key.Customer)
	if err != nil || idErr != nil || customer == uuid.Nil {
		respondError(w, http.StatusUnauthorized, "invalid api_key")
		return in, customer, false, false
	}
	return in, customer, key.Device != "", true
}

// paid tells the limit of new numbers whether the month of this secret is paid, and its name there. To ask, it claims the
// month as open does: the same claim again is the same use, and the month begins only when it is written down here. In why
// it leaves what billing-svc has said to a month that is not paid.
func (m monthRoutes) paid(secret string, why *error) func(context.Context) (name string, isPaid bool) {
	name := opened(secret)
	return func(ctx context.Context) (string, bool) {
		if n, err := m.st.MonthsOpened(ctx, []string{name}); err == nil && n > 0 {
			return name, true
		}
		*why = m.months.Claim(ctx, fingerprint("open", secret), fingerprint("whose", secret))
		return name, *why == nil || errors.Is(*why, errMonthUsed)
	}
}

// use takes the secret of a paid month and gives the device a place on it, and on all that are paid after it.
func (m monthRoutes) use(w http.ResponseWriter, r *http.Request) {
	in, customer, device, ok := m.read(w, r)
	if !ok {
		return
	}
	// Whoever hangs up now would have a month that is used up and not written down.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	secrets := monthCode(in.Secret).secrets()
	var first []string
	for _, secret := range secrets {
		first = append(first, opened(secret))
	}
	n, err := m.st.MonthsOpened(ctx, first)
	if err != nil {
		respondFault(w, r, err)
		return
	}
	var on []store.MonthDevice
	var complete bool
	for {
		if n > 0 {
			// Before it opens another one: whoever has no place here does not get the first one there.
			if on, err = m.st.JoinMonths(ctx, customer, placesOf(secrets[:n]), in.Kind, in.Back); err != nil {
				m.noPlace(w, r, err, listOf(on, customer))
				return
			}
		}
		if complete = n == maxMonths; complete {
			break
		}
		after := ""
		if n > 0 {
			after = first[n-1]
		}
		err = m.open(ctx, customer, secrets[n], after, in.Kind)
		if errors.Is(err, errMonthUsed) && n == 0 && m.opens(ctx, first[:1]) {
			err = nil // another device of this month was a moment faster, and there is room for both
		}
		if err != nil {
			break
		}
		n++
	}
	switch {
	case n > 0:
		if complete = complete || errors.Is(err, errNotPaid); !complete {
			m.logger.Warn("whether a next month is paid: nobody knows, and the app asks again", slog.String("error", err.Error()))
		}
	case errors.Is(err, errNotPaid):
		respondError(w, http.StatusNotFound, "this month is not paid")
		return
	case errors.Is(err, errMonthUsed):
		respondError(w, http.StatusConflict, "this month was used by somebody else")
		return
	default:
		// At billing-svc it can be used up by now. The app asks again and gets here again.
		respondFault(w, r, fmt.Errorf("a paid month is not written down: %w", err))
		return
	}
	m.answer(w, r, customer, device, &monthAnswer{Months: n, Complete: complete, Devices: listOf(on, customer)})
}

// open opens one month, if it is paid, and it follows the one that after names.
func (m monthRoutes) open(ctx context.Context, customer uuid.UUID, secret, after, kind string) error {
	// The claim is set once. Until January 2027 it was one of a customer. An app of that time sends no kind and throws
	// its month away at a 409, and its next try may reach a server of that time: so it gets the claim that both know.
	open, claims := fingerprint("open", secret), [2]string{fingerprint("whose", secret), fingerprint("whose", customer.String(), secret)}
	if kind == "" {
		claims[0], claims[1] = claims[1], claims[0]
	}
	err := m.months.Claim(ctx, open, claims[0])
	if errors.Is(err, errMonthUsed) {
		err = m.months.Claim(ctx, open, claims[1])
	}
	if err != nil {
		return err
	}
	return m.st.AddMonth(ctx, customer, opened(secret), after, kind)
}

// opens says whether a month that somebody has claimed is written down, now or within a second: between the two lies a call.
// An app of before January 2027 throws its month away when it hears that somebody else has used it.
func (m monthRoutes) opens(ctx context.Context, month []string) bool {
	for range 20 {
		if n, err := m.st.MonthsOpened(ctx, month); err == nil && n > 0 {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

// takeOff takes a device off the month and all that follow. Whoever has the secret can take off any of them.
func (m monthRoutes) takeOff(w http.ResponseWriter, r *http.Request) {
	in, customer, _, ok := m.read(w, r)
	if !ok {
		return
	}
	found, err := m.st.TakeOffMonths(r.Context(), placesOf(monthCode(in.Secret).secrets()), func(one store.MonthDevice) bool {
		if in.Device == "" {
			return one.Customer == customer
		}
		return nameOf(one.Place) == in.Device
	})
	switch {
	case err != nil:
		respondFault(w, r, err)
	case !found:
		respondError(w, http.StatusNotFound, "this device is not on this month")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// The codes of the three refusals, by which an app says it in the words of its reader.
const (
	codeMonthFull    = "month_full"
	codeMonthWornOut = "month_worn_out"
	codeTakenOff     = "taken_off"
)

func (m monthRoutes) noPlace(w http.ResponseWriter, r *http.Request, err error, devices []listedDevice) {
	var code, message string
	switch {
	case errors.Is(err, store.ErrMonthFull):
		code, message = codeMonthFull, fmt.Sprintf("%d devices use this month already. Take one of them off, then this one can use it.", store.MonthDevices)
	case errors.Is(err, store.ErrMonthWornOut):
		code, message = codeMonthWornOut, fmt.Sprintf("%d different devices have used this month, and it takes no more. One that was on it can come back; a new one can join the next month.", store.MonthPlaces)
	case errors.Is(err, store.ErrTakenOff):
		code, message = codeTakenOff, "This device was taken off the month. Enter the code of the month again to bring it back."
	default:
		respondFault(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": message, "devices": devices})
}

// listedDevice is one of the devices of a month, as whoever has the secret reads it.
type listedDevice struct {
	Device string `json:"device"`
	Kind   string `json:"kind"` // "" from an app that does not say it
	This   bool   `json:"this"` // the one that asks
}

func listOf(on []store.MonthDevice, customer uuid.UUID) []listedDevice {
	all := make([]listedDevice, 0, len(on))
	for _, one := range on {
		all = append(all, listedDevice{nameOf(one.Place), one.Kind, one.Customer == customer})
	}
	return all
}

// monthAnswer is what whoever shows the secret reads besides the plan.
type monthAnswer struct {
	// Months is how many are opened of this code. The next one is paid with the secret that follows that many times.
	Months int `json:"months"`
	// Complete is false while nobody knows whether one more is paid.
	Complete bool `json:"complete"`
	// Devices use the month that runs.
	Devices []listedDevice `json:"devices"`
}

// plan is what a customer has: until when he has paid, what he has used of the free share, and why his VPN is stopped if
// it is. A signed-in device has no free share, and reads its balance instead.
func (m monthRoutes) plan(w http.ResponseWriter, r *http.Request) {
	customer, err := uuid.Parse(chi.URLParam(r, "customerID"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "invalid customer id")
		return
	}
	m.answer(w, r, customer, isDevice(r), nil)
}

func (m monthRoutes) answer(w http.ResponseWriter, r *http.Request, customer uuid.UUID, device bool, month *monthAnswer) {
	type share struct {
		Used uint64 `json:"used_bytes"`
		Free uint64 `json:"free_bytes"`
	}
	var free *share
	var balance *purse
	if device {
		balance = purseOf(r.Context(), m.balances, customer)
	} else {
		used, err := m.st.SumCustomerBytesThisMonth(r.Context(), customer)
		if err != nil {
			respondFault(w, r, err)
			return
		}
		free = &share{used, FreeTierQuotaBytes}
	}
	until, err := m.st.PaidUntil(r.Context(), customer)
	if err != nil {
		respondFault(w, r, err)
		return
	}
	out := struct {
		PaidUntil *time.Time `json:"paid_until,omitempty"`
		*share
		Balance *purse      `json:"balance,omitempty"`
		Stopped *store.Stop `json:"stopped,omitempty"`
		*monthAnswer
	}{share: free, Balance: balance, monthAnswer: month}
	if m.stops != nil {
		is, err := m.stops.Of(r.Context(), customer)
		if err != nil {
			respondFault(w, r, err)
			return
		}
		if is != nil {
			as := asRead(customer, *is)
			out.Stopped = &as
		}
	}
	if time.Now().Before(until) {
		out.PaidUntil = &until
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// BillingMonths is Months at billing-svc.
type BillingMonths struct {
	url, token string
	client     *http.Client
}

func NewBillingMonths(baseURL, serviceToken string) *BillingMonths {
	return &BillingMonths{strings.TrimRight(baseURL, "/") + "/v1/credit/vpn-months/claim", serviceToken, &http.Client{Timeout: 5 * time.Second}}
}

// Claim implements Months. A "no" is one only with its code: a 404 without it comes from a version of billing-svc
// that sells no months.
func (b *BillingMonths) Claim(ctx context.Context, open, claim string) error {
	body, err := json.Marshal(map[string]string{"open": open, "claim": claim})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+b.token)
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("use a paid month: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	var no struct {
		Code string `json:"code"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&no)
	switch no.Code {
	case "unknown_month":
		return errNotPaid
	case "month_used":
		return errMonthUsed
	}
	return fmt.Errorf("use a paid month: billing-svc answered %d", resp.StatusCode)
}
