package computer

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"runtime"
	"time"
)

// On a Mac a person signs in first, and what goes through the VPN is paid from their balance (the contract, "A Mac asks for
// an account"). The sign-in itself stays in the app; the service gets a key of its own, for this device alone.

// macAsks: Linux and Windows have only the number of the computer so far.
const macAsks = runtime.GOOS == "darwin"

// account is this computer as a device of a person.
type account struct {
	Device   string `json:"device"`
	Customer string `json:"customer"`
	Key      string `json:"key"`
	// Own is of WireGuard. It is a new one each time, or it would tell our server which number this computer had before.
	Own []byte `json:"own"`
	// For is who sat at the computer then. Somebody else does not use up their balance, nor see it.
	For string `json:"for,omitempty"`
}

// purse is a balance and what a GB costs, as texts: thousand-millionths of a GRID.
type purse struct {
	Available string `json:"available"`
	Price     string `json:"price_per_gb"`
}

var (
	accountID  = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
	accountKey = regexp.MustCompile(`^iog_[0-9A-Za-z_-]{16,120}$`)
	amount     = regexp.MustCompile(`^-?[0-9]{1,30}$`)
)

// askForAccount is for a computer on which nobody uses the VPN without one. The number of this computer stays in the file,
// because a paid month may be on it, and nothing here asks with it any more.
func (e *Engine) askForAccount() {
	e.asksForAccount, e.status.MonthReason = true, ""
	m := e.memory
	if m.isNew {
		m.Left = true
		e.keep()
	}
	if m.Account == nil && !m.Left {
		e.status.Reason = SignedOut
	}
}

// signedIn is the account of the person who sits here, or nil. It needs mu.
func (e *Engine) signedIn() *account {
	a := e.memory.Account
	if !e.asksForAccount || a == nil {
		return nil
	}
	if now := e.sits(); now != "" && a.For != "" && a.For != now {
		return nil
	}
	return a
}

// says is the status for the person who sits here. It needs mu.
func (e *Engine) says() Status {
	s := e.status
	s.WasOn = e.memory.WasOn
	if a := e.signedIn(); a != nil {
		s.SignedIn, s.Device, s.Available, s.Price = true, a.Device, e.purse.Available, e.purse.Price
	}
	return s
}

// me is who asks our server.
func (e *Engine) me() (who, error) {
	if !e.asksForAccount {
		return e.memory.who, nil // it never changes
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	a := e.signedIn()
	if a == nil {
		return who{}, SignedOut
	}
	return who{Number: a.Key, Key: a.Own, owner: a.Customer}, nil
}

// signIn takes the key that the app has got for this device. The VPN goes off if it was on for another one.
func (e *Engine) signIn(ctx context.Context, device, customer, key string) (Status, error) {
	own, err := newWho()
	if err != nil {
		return Status{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.sits()
	if a := e.memory.Account; a != nil && a.Key == key && a.Device == device && a.Customer == customer && a.For == now {
		return e.says(), nil
	}
	if err := e.belongsTo(&account{Device: device, Customer: customer, Key: key, Own: own.Key, For: now}); err != nil {
		return Status{}, err
	}
	e.asked = time.Time{}
	e.lookAfter(ctx, 0)
	return e.says(), nil
}

func (e *Engine) signOut() (Status, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.belongsTo(nil); err != nil {
		return Status{}, err
	}
	return e.says(), nil
}

// belongsTo needs mu. What cannot be written down has not happened: after the next start the key before would be here again.
func (e *Engine) belongsTo(a *account) error {
	m := e.memory
	was, left, on, wasOn := m.Account, m.Left, m.On, m.WasOn
	m.Account, m.Left, m.On, m.WasOn = a, a == nil, false, false
	if err := m.save(); err != nil {
		m.Account, m.Left, m.On, m.WasOn = was, left, on, wasOn
		return err
	}
	e.goOff()
	e.purse, e.status.PaidUntil = purse{}, ""
	return nil
}

// isOver says why our server has ended the VPN of this account, when no other try would change that.
func (e *Engine) isOver() Problem {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.asksForAccount && e.memory.Account == nil {
		return SignedOut
	}
	return e.over
}

// endsAll: these do not go away by another try, and whoever switched the VPN on does not expect it to come back by itself.
func (p Problem) endsAll() bool { return p == SignedOut || p == BalanceEmpty || p == AccountFrozen }

// hears keeps what our server says about the account in any answer. isHere: it is still the one that has asked.
func (e *Engine) hears(me who, b *purse, err error) (isHere bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	a := e.memory.Account
	if me.owner == "" || a == nil || a.Key != me.Number {
		return false
	}
	if b != nil {
		e.purse = *b
	}
	if problem(err) != SignedOut {
		return true
	}
	// The key has ended. The number of before is no way back, so this is all that is left to do with it.
	e.memory.Account, e.purse, e.status.PaidUntil = nil, purse{}, ""
	if !e.wish.isOn {
		e.status.State, e.status.Reason = Off, SignedOut
	}
	e.keep()
	e.wake()
	return false
}

// lookAtPurse asks how much is left: with the connection that is on, for then our server also says whether it has ended it,
// else with the account. It needs asking.
func (e *Engine) lookAtPurse(ctx context.Context) {
	me, err := e.me()
	if err != nil {
		return
	}
	e.mu.Lock()
	id := e.session
	e.mu.Unlock()
	if id == "" {
		p, err := e.ours.plan(ctx, me)
		if e.hears(me, p.Balance, err) && err == nil {
			e.mu.Lock()
			e.status.PaidUntil = p.until()
			e.mu.Unlock()
		}
		return
	}
	b, ended, err := e.ours.connection(ctx, me, id)
	if !e.hears(me, b, err) || ended == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.session == id {
		e.over = ended
		e.wake()
	}
}

// connection asks for the one that is on.
func (s *server) connection(ctx context.Context, me who, id string) (b *purse, ended Problem, err error) {
	status, body, err := s.ask(ctx, http.MethodGet, "/v1/vpn/sessions/"+id, nil, me.Number)
	if err != nil {
		return nil, "", err
	}
	b, ended, err = ofAccount(status, body)
	if err == nil && status != http.StatusOK {
		err = ServiceDown
	}
	return b, ended, err
}

// ofAccount reads what every answer to the key of an account may have in it. What it does not know is no error here.
func ofAccount(status int, body []byte) (b *purse, ended Problem, err error) {
	var said struct {
		Code    string `json:"code"`
		Ended   string `json:"ended"`
		Balance *purse `json:"balance"`
	}
	_ = json.Unmarshal(body, &said)
	if b = said.Balance; b != nil && (!amount.MatchString(b.Available) || !amount.MatchString(b.Price)) {
		b = nil
	}
	if why := Problem(said.Ended); why == BalanceEmpty || why == AccountFrozen {
		ended = why
	}
	code := Problem(said.Code)
	switch {
	case status == http.StatusUnauthorized && code != "": // without a code it is not from our server
		err = SignedOut
	case status == http.StatusPaymentRequired && code == BalanceEmpty, status == http.StatusForbidden && code == AccountFrozen:
		err = code
	case status == http.StatusTooManyRequests: // there is no free share here that could be used up
		err = ServiceDown
	}
	return b, ended, err
}
