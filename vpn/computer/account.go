package computer

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"time"
)

// A person signs in first, and what goes through the VPN is paid from their balance (the contract, "The VPN asks for an
// account"). The sign-in itself stays in the app; the service gets a key of its own, for this device alone. In a container
// there is nobody who could sign in (container.go).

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

// askForAccount is for a computer on which nobody uses the VPN without one. With keepsMonth a month that is paid on the
// number goes on until it is over (number.go). Without it the number stays in the file, because a paid month may be on it,
// and nothing here asks with it any more.
func (e *Engine) askForAccount(keepsMonth bool) {
	e.asksForAccount, e.status.MonthReason = true, ""
	m := e.memory
	if keepsMonth {
		e.takeOver()
		if e.isPaid() {
			e.status.PaidUntil = m.Paid
		}
	}
	if m.isNew {
		m.Left = true
		e.keep()
	}
	if m.Account == nil && !m.Left && !e.mayBePaid() {
		e.status.Reason = SignedOut
	}
}

// person is who sits here, or who asks where nobody does: on a server, or where several people have a screen each.
func (e *Engine) person(asks string) string { return cmp.Or(e.sits(), asks) }

// signedIn is the account of this person, or nil. It needs mu.
func (e *Engine) signedIn(asks string) *account {
	a := e.memory.Account
	if !e.asksForAccount || a == nil {
		return nil
	}
	if now := e.person(asks); now != "" && a.For != "" && a.For != now {
		return nil
	}
	return a
}

// Other is how somebody else of this computer is before the one who asks.
type Other string

const (
	// Sits: they sit at the screen, and nobody signs in for them. Only root and an administrator are let in to hear this.
	Sits Other = "sits"
	// Uses: nobody has the computer alone, and its VPN is paid by them now. A sign-in takes it over.
	Uses Other = "uses"
)

// other needs mu.
func (e *Engine) other(asks string) Other {
	if !e.asksForAccount || asks == "" {
		return ""
	}
	if now := e.sits(); now != "" {
		if now != asks {
			return Sits
		}
		return "" // and the account of whoever sat here before gives way
	}
	if a := e.memory.Account; a != nil && a.For != "" && a.For != asks {
		return Uses
	}
	return ""
}

// says is the status for this person. It needs mu.
func (e *Engine) says(asks string) Status {
	s := e.status
	s.WasOn, s.Other = e.memory.WasOn, e.other(asks)
	switch a := e.signedIn(asks); {
	case a != nil:
		s.SignedIn, s.Device = true, a.Device
		if asks == "" || a.For == "" || a.For == asks { // root may switch it, and has no business with the balance
			s.Available, s.Price = e.purse.Available, e.purse.Price
		}
	case e.asksForAccount && !e.mayBePaid(): // what our server says about the number is for nobody then
		s.Used, s.Free, s.PaidUntil, s.Devices, s.MonthReason = 0, 0, "", 0, ""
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
	a := e.signedIn("")
	if a == nil && e.isPaid() {
		return e.memory.who, nil
	}
	if a == nil {
		return who{}, SignedOut
	}
	return who{Number: a.Key, Key: a.Own, owner: a.Customer}, nil
}

// signIn takes the key that the app has got for this device. The VPN goes off if it was on for another one. While a month is
// paid on the number it takes none, or whoever signs in would lose that month. And it takes none for somebody else: they would
// see and use up the balance of whoever brings it.
func (e *Engine) signIn(ctx context.Context, asks, device, customer, key string) (Status, error) {
	e.mu.Lock()
	isForAnother := e.other(asks) == Sits
	e.mu.Unlock()
	if isForAnother {
		return Status{}, NotAllowed
	}
	if err := e.clearNumber(ctx); err != nil && !problem(err).endsAll() {
		return Status{}, err
	}
	own, err := newWho()
	if err != nil {
		return Status{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.other(asks) == Sits { // since our server was asked
		return Status{}, NotAllowed
	}
	if e.mayBePaid() {
		return e.says(asks), nil
	}
	now := e.person(asks)
	if a := e.memory.Account; a != nil && a.Key == key && a.Device == device && a.Customer == customer && a.For == now {
		return e.says(asks), nil
	}
	if err := e.belongsTo(&account{Device: device, Customer: customer, Key: key, Own: own.Key, For: now}); err != nil {
		return Status{}, err
	}
	e.asked = time.Time{}
	e.lookAfter(ctx, 0)
	return e.says(asks), nil
}

func (e *Engine) signOut(asks string) (Status, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch {
	case e.other(asks) == Sits:
		return Status{}, NotAllowed
	case e.mayBePaid(), e.other(asks) == Uses:
		return e.says(asks), nil // this person is not signed in, and what the other one has goes on
	}
	if err := e.belongsTo(nil); err != nil {
		return Status{}, err
	}
	return e.says(asks), nil
}

// belongsTo needs mu. What cannot be written down has not happened: after the next start the key before would be here again.
func (e *Engine) belongsTo(a *account) error {
	m := e.memory
	was, status := *m, e.status
	// An account of before that could not be opened would be here again after this one.
	m.Account, m.Sealed, m.Left, m.On, m.WasOn = a, nil, a == nil, false, false
	if a != nil {
		e.leaveNumber() // not before: until then a month that our server finds after all is still here
	}
	if err := m.save(); err != nil {
		*m, e.status = was, status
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
	if e.asksForAccount && e.memory.Account == nil && !e.mayBePaid() {
		return cmp.Or(e.over, SignedOut)
	}
	return e.over
}

// endsAll: these do not go away by another try, and whoever switched the VPN on does not expect it to come back by itself.
func (p Problem) endsAll() bool {
	return p == SignedOut || p == BalanceEmpty || p == AccountFrozen || p == MonthEnded
}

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
