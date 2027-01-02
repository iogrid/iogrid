// Package account is the sign-in of a person on Windows and Linux: a code by mail, as in the iPhone app, and then a key of
// its own for the VPN of this computer (docs/contracts/account-app-v1.md). It runs as the person, in the window and in the
// command, and both use the same file of theirs. The key goes to the service of this computer, and is forgotten here.
package account

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/iogrid/iogrid/vpn/computer"
)

// Service is the VPN of this computer.
type Service interface {
	Status(ctx context.Context) (computer.Status, error)
	SignIn(ctx context.Context, device, customer, key string) (computer.Status, error)
	SignOut(ctx context.Context) (computer.Status, error)
}

// Sentence is something for the person to read.
type Sentence string

func (s Sentence) Error() string { return string(s) }

// After these the person tries again at once.
const (
	NoAddress Sentence = "That is not an email address."
	WrongCode Sentence = "That is not the code. Look at the newest mail."
	OldCode   Sentence = "This code is too old. Send a new one."
)

const (
	// InUse: the VPN of this computer is paid by somebody else of it now. Take is the way to use it oneself.
	InUse Sentence = "Somebody else uses the VPN of this computer now."
	// Stays: the key of this computer is still good, because nobody was signed in who could end it. The next sign-in here does.
	Stays Sentence = "Signed out. This computer is still in your account. To take it out, sign in here again and then sign out."
	// StillIn is for whoever takes the VPN away, where TakeOut has not worked.
	StillIn Sentence = "This computer is still in the ioGrid account that was signed in here. To take it out, install ioGrid VPN again, sign in, and then sign out."
)

// Step is how far the sign-in is.
type Step string

const (
	Email Step = "email"
	Code  Step = "code" // one has gone to the address
	In    Step = "in"
)

// State is what the window shows. Nothing secret is in it.
type State struct {
	Step  Step   `json:"step"`
	Email string `json:"email"`
	// Wrong stands at the field.
	Wrong string `json:"wrong"`
	// Problem is why this computer has no key yet, or what is with the account: a code of docs/contracts/vpn-computer-v1.md,
	// or a sentence of our server.
	Problem string `json:"problem"`
	// Available is what is left, in thousand-millionths of a GRID. "": not known yet.
	Available string `json:"available"`
	// IsGiftWaiting: the first GRID is on the way.
	IsGiftWaiting bool `json:"gift_waiting"`
}

// Account is the one of this person on this computer.
type Account struct {
	Server  string
	File    string // with the sign-in
	Name    string // of this computer, in the list of the person
	Service Service

	mu     sync.Mutex
	state  State
	secret string // binds the code to this program: whoever reads only the mail cannot use it
	heard  string // the last balance that the service has said
	word   word
	tried  time.Time

	sending, settling sync.Mutex
}

// word is what the service says about its key.
type word struct {
	isIn   bool
	device string
}

// Mine is the one of the person who runs this program.
func Mine(service Service) (*Account, error) {
	file, err := fileOf()
	if err != nil {
		return nil, err
	}
	return &Account{Server: cmp.Or(os.Getenv("IOGRID_VPN_SERVER"), "https://api.iogrid.org"), File: file, Name: name(), Service: service}, nil
}

// State is how it is now. The command of this person may have changed it meanwhile.
func (a *Account) State() State {
	in := a.read()
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.state
	switch {
	case in.Refresh != "":
		s.Step, s.Email = In, in.Email
	case a.secret != "" && s.Step == Code:
	default:
		s.Step, s.Available, s.IsGiftWaiting, s.Problem = Email, "", false, ""
	}
	return s
}

func (a *Account) set(change func(*State)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	change(&a.state)
}

// MARK: in

// SendCode sends one to this address, also once more.
func (a *Account) SendCode(ctx context.Context, email string) error {
	if !a.sending.TryLock() {
		return nil // a second tap
	}
	defer a.sending.Unlock()
	email = strings.TrimSpace(email)
	err := a.sendCode(ctx, email)
	a.set(func(s *State) {
		if s.Wrong = sentence(err); err == nil {
			s.Step, s.Email = Code, email
		}
	})
	return err
}

func (a *Account) sendCode(ctx context.Context, email string) error {
	if i := strings.LastIndexByte(email, '@'); i < 1 || i == len(email)-1 {
		return NoAddress
	}
	// It stays the same for one address. So a mail whose answer was lost on the way still has a good code.
	a.mu.Lock()
	if a.secret == "" || a.state.Email != email {
		secret := make([]byte, 32)
		_, _ = rand.Read(secret) // it never fails
		a.secret, a.state.Email = base64.StdEncoding.EncodeToString(secret), email
	}
	secret := a.secret
	a.mu.Unlock()
	return refused(a.ask(ctx, http.MethodPost, "/v1/auth/code", "", map[string]string{"email": email, "browser": secret}, nil), false)
}

// ChangeEmail goes back to the address.
func (a *Account) ChangeEmail() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.state, a.secret = State{}, ""
}

var digits = regexp.MustCompile(`^[0-9]{6}$`)

// UseCode signs in with the code from the mail, and gives this computer its key. An error is about the code. When only the
// key is missing the person is signed in all the same, and State says why.
func (a *Account) UseCode(ctx context.Context, code string) error {
	code = strings.Join(strings.Fields(code), "")
	a.mu.Lock()
	email, secret := a.state.Email, a.secret
	a.mu.Unlock()
	err := a.with(ctx, func(ctx context.Context, s *session) error {
		a.mu.Lock()
		isDone := a.secret != secret
		a.mu.Unlock()
		switch {
		case isDone:
			return nil // a second tap: the first one has used it
		case secret == "":
			return OldCode
		case !digits.MatchString(code):
			return WrongCode
		}
		var in bundle
		if err := a.ask(ctx, http.MethodPost, "/v1/auth/code/use", "", map[string]string{"email": email, "browser": secret, "code": code}, &in); err != nil {
			return refused(err, true)
		}
		*s = session{Email: email, Stays: s.Stays}
		if err := a.take(s, in); err != nil {
			return err
		}
		a.mu.Lock()
		a.state, a.secret = State{Step: In, Email: email}, ""
		a.mu.Unlock()
		a.settled(a.settle(ctx, s, false))
		_ = a.endOld(ctx, s)
		_ = a.look(ctx, s)
		return nil
	})
	a.set(func(s *State) { s.Wrong = cmp.Or(sentence(err), s.Wrong) })
	return err
}

// MARK: the key of this computer

// Settle gives this computer a key when it has none, and notices when somebody has ended it on another device: the service,
// our server and this sign-in have to speak of the same one. It asks nobody but the service when they do. From somebody else
// it takes nothing away: that is for a person to decide, with Take.
func (a *Account) Settle(ctx context.Context) error { return a.settleAll(ctx, false) }

// Take is for whoever wants to use the VPN of this computer while it is paid by somebody else of it.
func (a *Account) Take(ctx context.Context) error { return a.settleAll(ctx, true) }

func (a *Account) settleAll(ctx context.Context, takes bool) error {
	err := a.with(ctx, func(ctx context.Context, s *session) error { return a.settle(ctx, s, takes) })
	a.settled(err)
	return err
}

func (a *Account) settled(err error) {
	a.set(func(s *State) { s.Problem = problem(err) })
}

func (a *Account) settle(ctx context.Context, s *session, takes bool) error {
	if s.Refresh == "" {
		return nil
	}
	now, err := a.Service.Status(ctx)
	switch {
	case err != nil:
		return err
	case !now.SignedIn && now.PaidUntil != "": // the month that was paid before there were accounts goes first
		return nil
	case now.Other == computer.Sits:
		return computer.Refusal{Why: computer.NotAllowed} // the service would say so, and a key would be made for nothing
	case now.Other == computer.Uses && !takes:
		return InUse
	case now.SignedIn && now.Device == s.Device:
		return nil
	}
	var all struct {
		Devices []struct {
			ID string `json:"id"`
		} `json:"devices"`
	}
	if err := a.inside(ctx, s, http.MethodGet, "/api/v1/vpn/devices", nil, &all); err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, d := range all.Devices {
		ids[d.ID] = true
	}
	switch {
	case now.SignedIn && ids[now.Device]:
		s.Device = now.Device
		return a.keep(*s)
	case s.Device != "" && !ids[s.Device]:
		return a.leave(ctx, s, "This computer was signed out.")
	}
	return a.makeKey(ctx, s)
}

func (a *Account) makeKey(ctx context.Context, s *session) error {
	var made struct {
		ID       string `json:"id"`
		Customer string `json:"customer_id"`
		Key      string `json:"key"`
	}
	if err := a.inside(ctx, s, http.MethodPost, "/api/v1/vpn/devices", map[string]string{"name": a.Name}, &made); err != nil {
		return err
	}
	now, err := a.Service.SignIn(ctx, made.ID, made.Customer, made.Key)
	old := made.ID // nobody has this key, so it must not stay good
	if err == nil && now.SignedIn {
		old, s.Device = s.Device, made.ID
		err = a.keep(*s)
	}
	if old != "" {
		soon, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = a.end(soon, s, old)
	}
	return err
}

// Follow takes what the service has just said. Where it has no key for somebody who is signed in, they get one, and the
// next try is a minute later. While the VPN is somebody else's nothing is done: two windows would take it from each other.
func (a *Account) Follow(now computer.Status) {
	if now.Other != "" {
		return
	}
	a.mu.Lock()
	if now.Available != "" && now.Available != a.heard {
		a.heard, a.state.Available = now.Available, now.Available
	}
	said := word{now.SignedIn, now.Device}
	isTime := !now.SignedIn && now.PaidUntil == "" && (said != a.word || time.Since(a.tried) > time.Minute)
	if a.word = said; isTime {
		a.tried = time.Now()
	}
	a.mu.Unlock()
	if !isTime || a.read().Refresh == "" || !a.settling.TryLock() {
		return
	}
	go func() {
		defer a.settling.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		_ = a.Settle(ctx)
	}()
}

// MARK: what there is

// Look asks for the balance. Until the first GRID has come, each question asks for it too.
func (a *Account) Look(ctx context.Context) error {
	return a.with(ctx, a.look)
}

func (a *Account) look(ctx context.Context, s *session) error {
	if s.Refresh == "" {
		return nil
	}
	var b struct {
		Available string `json:"available"`
		Gift      string `json:"gift"`
		IsFrozen  bool   `json:"frozen"`
	}
	if err := a.inside(ctx, s, http.MethodGet, "/api/v1/vpn/balance", nil, &b); err != nil {
		return err
	}
	a.set(func(s *State) {
		s.Available, s.IsGiftWaiting = b.Available, b.Gift == "waiting"
		if b.IsFrozen {
			s.Problem = string(computer.AccountFrozen)
		} else if s.Problem == string(computer.AccountFrozen) {
			s.Problem = ""
		}
	})
	return nil
}

// MARK: out

// SignOut ends the key at our server first: without that a copy of it would stay good. Where that needs a new sign-in the person
// is signed out here all the same, and hears it: Stays.
func (a *Account) SignOut(ctx context.Context) error {
	err := a.with(ctx, func(ctx context.Context, s *session) error {
		now, err := a.Service.Status(ctx)
		if err != nil {
			return err
		}
		ended := a.endAll(ctx, s, now)
		if ended != nil && !errors.Is(ended, Stays) {
			return ended
		}
		if now.Other == "" { // else what the service has is not of this person
			if _, err := a.Service.SignOut(ctx); err != nil {
				return err
			}
		}
		_ = a.leave(ctx, s, "")
		return ended
	})
	a.set(func(s *State) { s.Wrong = sentence(err) })
	return err
}

// TakeOut is for the moment before the VPN is taken off this computer: it ends the key at our server, and the sign-in with it.
// With an error this computer is still in the account of this person, and their sign-in stays for the next time. Device is what
// the service has said about this computer, where that is known already.
func (a *Account) TakeOut(ctx context.Context, device string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	now, err := a.Service.Status(ctx)
	if err != nil {
		now = computer.Status{} // then there is what the file says
	}
	if _, err := os.Stat(a.File); errors.Is(err, os.ErrNotExist) && device == "" && (!now.SignedIn || now.Other != "") {
		return nil // this person has never signed in here
	}
	return a.within(ctx, 15*time.Second, func(ctx context.Context, s *session) error {
		if err := a.endAll(ctx, s, now, device); err != nil {
			if errors.Is(err, Stays) {
				_ = a.keep(*s)
			}
			return err
		}
		if now.SignedIn && now.Other == "" {
			_, _ = a.Service.SignOut(ctx) // it ends anyway in a moment, and until then it says what is true
		}
		return a.leave(ctx, s, "")
	})
}

// endAll ends what this person has of this computer in the account. What nobody could end, because the sign-in is over, is kept
// for the next one, and the answer is Stays.
func (a *Account) endAll(ctx context.Context, s *session, now computer.Status, more ...string) error {
	email, ours := s.Email, append(more, s.Device)
	if now.SignedIn && now.Other == "" {
		ours = append(ours, now.Device)
	}
	for _, old := range s.Stays {
		if old.Email == "" || old.Email == email {
			ours = append(ours, old.Device)
		}
	}
	slices.Sort(ours)
	var left error
	for _, device := range slices.Compact(ours) {
		if device == "" {
			continue
		}
		if s.Refresh != "" {
			err := a.end(ctx, s, device)
			if err == nil {
				s.forgets(device)
				continue
			}
			if s.Refresh != "" {
				return refused(err, false)
			}
		}
		s.remembers(device, email)
		left = Stays
	}
	return left
}

// endOld ends what stayed in this account when the sign-in before was over. What is in another one waits for its person.
func (a *Account) endOld(ctx context.Context, s *session) error {
	if len(s.Stays) == 0 || s.Refresh == "" {
		return nil
	}
	s.forgets(s.Device) // it is in use again
	for _, old := range slices.Clone(s.Stays) {
		if old.Email != "" && old.Email != s.Email {
			continue
		}
		if err := a.end(ctx, s, old.Device); err != nil {
			return err // it waits for the next time
		}
		s.forgets(old.Device)
	}
	return a.keep(*s)
}

// end ends the key of a device.
func (a *Account) end(ctx context.Context, s *session, device string) error {
	err := a.inside(ctx, s, http.MethodDelete, "/api/v1/vpn/devices/"+device, nil, nil)
	if statusOf(err) == http.StatusNotFound {
		return nil
	}
	return err
}

// leave ends the sign-in here, and says why where the person has not asked for it.
func (a *Account) leave(ctx context.Context, s *session, why string) error {
	refresh := s.Refresh
	err := a.forget(s, why)
	if refresh != "" {
		_ = a.ask(ctx, http.MethodPost, "/v1/auth/sign-out", "", map[string]string{"refresh_token": refresh}, nil)
	}
	if why != "" && err == nil {
		err = Sentence(why)
	}
	return err
}

func (a *Account) forget(s *session, why string) error {
	*s = session{Stays: s.Stays}
	a.mu.Lock()
	a.state, a.secret, a.heard, a.word = State{Step: Email, Wrong: why}, "", "", word{}
	a.mu.Unlock()
	return a.keep(*s)
}

// MARK: words

// refused says what the answer of our server to an address or to a code means. They are the words of the Mac.
func refused(err error, isCode bool) error {
	var n no
	if !errors.As(err, &n) {
		return err
	}
	switch {
	case n.isOffline:
		return Sentence("You are offline.")
	case !isCode && n.status == http.StatusBadRequest:
		return NoAddress
	case !isCode && n.status == http.StatusTooManyRequests:
		return Sentence("Too many tries. Wait an hour.")
	case isCode && n.status == http.StatusUnauthorized:
		return Sentence("This address is not invited yet.")
	case isCode && (n.status == http.StatusBadRequest || n.status == http.StatusForbidden):
		return WrongCode
	case isCode && n.status == http.StatusGone:
		return OldCode
	case isCode && n.status == http.StatusTooManyRequests:
		return Sentence("Too many wrong tries. Send a new code.")
	}
	return Sentence("ioGrid does not answer. Try again in a minute.")
}

// sentence is what stands at the field. "": nothing is wrong.
func sentence(err error) string {
	var said Sentence
	switch {
	case err == nil:
		return ""
	case errors.As(err, &said):
		return said.Error()
	case errors.Is(err, computer.ErrNoService), errors.Is(err, computer.ErrNoAnswer):
		return "The VPN of this computer does not answer. Try again in a minute."
	}
	return "That did not work. Try again in a minute."
}

// problem says why there is no key, for State. What only the service says, its own status says too.
func problem(err error) string {
	var n no
	var said Sentence
	var r computer.Refusal
	switch {
	case errors.As(err, &n) && n.isOffline:
		return string(computer.Offline)
	case errors.As(err, &n) && n.status == http.StatusConflict && n.message != "":
		return n.message
	case errors.As(err, &n) && n.status == http.StatusTooManyRequests:
		return "Too many tries. Wait an hour."
	case errors.As(err, &n):
		return string(computer.ServiceDown)
	case errors.As(err, &said), errors.Is(err, computer.ErrNoService), errors.Is(err, computer.ErrNoAnswer), err == nil:
		return ""
	case errors.As(err, &r):
		return string(r.Why)
	}
	return string(computer.Broken)
}
