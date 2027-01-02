package account

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/iogrid/iogrid/vpn/secret"
)

// session is the sign-in of the person. Without Refresh there is none.
type session struct {
	Email   string    `json:"email"`
	Access  string    `json:"access_token"`
	Expires time.Time `json:"access_token_expires_at"`
	Refresh string    `json:"refresh_token"`
	// Device is the key of this computer, by its number in the account.
	Device string `json:"device"`
	// Stays are those of before that are still good, because the sign-in was over when they should have ended.
	Stays []stay `json:"stays,omitempty"`
}

type stay struct {
	Device string `json:"device"`
	Email  string `json:"email"` // of the account it is in. "": that is not known any more
}

func (s *session) remembers(device, email string) {
	if device != "" && !slices.ContainsFunc(s.Stays, func(old stay) bool { return old.Device == device }) {
		s.Stays = append(slices.Clone(s.Stays), stay{device, email})
	}
}

func (s *session) forgets(device string) {
	s.Stays = slices.DeleteFunc(slices.Clone(s.Stays), func(old stay) bool { return old.Device == device })
}

// bundle is how our server gives one.
type bundle struct {
	Access  string    `json:"access_token"`
	Expires time.Time `json:"access_token_expires_at"`
	Refresh string    `json:"refresh_token"`
}

// with is for one at a time on this computer: each renewal uses up the one before, so the window and the command must not
// renew it at once. What has begun is finished, also when nobody waits for it any more: a code and a renewal are good once.
func (a *Account) with(ctx context.Context, do func(context.Context, *session) error) error {
	return a.within(ctx, 40*time.Second, do)
}

func (a *Account) within(ctx context.Context, most time.Duration, do func(context.Context, *session) error) error {
	free, err := lock(ctx, a.File+".lock")
	if err != nil {
		return err
	}
	defer free()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), most)
	defer cancel()
	s := a.read()
	return do(ctx, &s)
}

// read gives an empty session where none is, and where nobody can read it any more: then the person signs in again.
func (a *Account) read() (s session) {
	sealed, err := os.ReadFile(a.File)
	if err != nil {
		return session{}
	}
	open, err := secret.Open(sealed)
	if err != nil || json.Unmarshal(open, &s) != nil {
		return session{}
	}
	return s
}

// keep writes it for this person alone, on Windows sealed too. In one step: a computer may go off at any moment.
func (a *Account) keep(s session) error {
	if s.Refresh == "" && len(s.Stays) == 0 {
		if err := patiently(isBusy, func() error { return os.Remove(a.File) }); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	open, err := json.Marshal(s)
	if err != nil {
		return err
	}
	sealed, err := secret.Seal(open)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(a.File), ".new-*") // for its owner only
	if err != nil {
		return err
	}
	_, err = f.Write(sealed)
	if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
		err = patiently(isBusy, func() error { return os.Rename(f.Name(), a.File) })
	}
	if err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return nil
}

// patiently tries again for two seconds while somebody else has the file: a renewal that is not written down is lost, and the
// person would have to sign in again.
func patiently(isBusy func(error) bool, do func() error) error {
	for until := time.Now().Add(2 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if err := do(); err == nil || !isBusy(err) || time.Now().After(until) {
			return err
		}
	}
}

func (a *Account) take(s *session, b bundle) error {
	s.Access, s.Expires, s.Refresh = b.Access, b.Expires, b.Refresh
	return a.keep(*s)
}

// lock waits until nobody else on this computer has the session.
func lock(ctx context.Context, file string) (free func(), err error) {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		isMine, err := tryLock(f)
		if isMine {
			return func() { unlock(f) }, nil
		}
		if err == nil {
			select {
			case <-ctx.Done():
				err = ctx.Err()
			case <-time.After(50 * time.Millisecond):
				continue
			}
		}
		return nil, errors.Join(err, f.Close())
	}
}

func name() string {
	name, _ := os.Hostname()
	all := []rune(strings.TrimSpace(name))
	if len(all) == 0 {
		return system
	}
	return string(all[:min(len(all), 60)]) // our server takes no more
}

// MARK: our server

// no is its refusal. Without an answer status is 0.
type no struct {
	status    int
	message   string
	isOffline bool
}

func (n no) Error() string { return fmt.Sprintf("our server has said %d", n.status) }

func statusOf(err error) int {
	var n no
	if errors.As(err, &n) {
		return n.status
	}
	return 0
}

// Nobody is sent on to another server with what stands in a question.
var line = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (a *Account) ask(ctx context.Context, method, path, token string, body, answer any) error {
	var question io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		question = bytes.NewReader(b)
	}
	r, err := http.NewRequestWithContext(ctx, method, a.Server+path, question)
	if err != nil {
		return err
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	said, err := line.Do(r)
	if err != nil {
		var name *net.DNSError
		var way *net.OpError
		return no{isOffline: errors.As(err, &name) || errors.As(err, &way) && way.Op == "dial" && !way.Timeout() && !isRefusal(way)}
	}
	defer func() { _ = said.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(said.Body, 1<<20))
	if err != nil {
		return no{}
	}
	if said.StatusCode < 200 || said.StatusCode > 299 {
		var why struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(b, &why)
		return no{status: said.StatusCode, message: why.Message}
	}
	if answer != nil && json.Unmarshal(b, answer) != nil {
		return no{} // something between us and our server has answered
	}
	return nil
}

// inside asks with the sign-in of the person, and renews it where it has to.
func (a *Account) inside(ctx context.Context, s *session, method, path string, body, answer any) error {
	isNew := time.Until(s.Expires) < 30*time.Second
	if isNew {
		if err := a.renew(ctx, s); err != nil {
			return err
		}
	}
	err := a.ask(ctx, method, path, s.Access, body, answer)
	if statusOf(err) != http.StatusUnauthorized || isNew {
		return err
	}
	if err := a.renew(ctx, s); err != nil {
		return err
	}
	return a.ask(ctx, method, path, s.Access, body, answer)
}

func (a *Account) renew(ctx context.Context, s *session) error {
	if s.Refresh == "" {
		return no{status: http.StatusUnauthorized}
	}
	var b bundle
	err := a.ask(ctx, http.MethodPost, "/v1/auth/refresh", "", map[string]string{"refresh_token": s.Refresh}, &b)
	if statusOf(err) == http.StatusUnauthorized {
		// The VPN has a key of its own and goes on.
		const again = Sentence("Sign in again.")
		s.remembers(s.Device, s.Email)
		return errors.Join(again, a.forget(s, string(again)))
	}
	if err != nil {
		return err
	}
	return a.take(s, b)
}
