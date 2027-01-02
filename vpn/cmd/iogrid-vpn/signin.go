package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strconv"
	"strings"

	"github.com/iogrid/iogrid/vpn/account"
	"github.com/iogrid/iogrid/vpn/computer"
)

// The sign-in of a person who has no window here. What they enter is never behind the command: every account of this computer
// could read it there.

func signIn(ctx context.Context, a *account.Account, in io.Reader, out io.Writer) error {
	s, err := a.Service.Status(ctx)
	if err != nil {
		return err
	}
	if day := paidUntil(s); day != "" && !s.SignedIn {
		return errors.New("a month is paid on this computer until " + day + ". Sign in after that")
	}
	switch s.Other {
	case computer.Sits: // before they type anything: the key would be refused
		return computer.NotAllowed
	case computer.Uses:
		if err := say(out, account.InUse.Error()); err != nil {
			return err
		}
	}
	if a.State().Step == account.In {
		_ = a.Take(ctx) // what is wrong stands in the state
		_ = a.Look(ctx)
	}
	if a.State().Step != account.In {
		if err := enter(ctx, a, bufio.NewReader(io.LimitReader(in, 4<<10)), out); err != nil {
			return err
		}
		if s.Other == computer.Uses { // whoever says sign-in here wants to use it
			_ = a.Take(ctx)
		}
	}
	now := a.State()
	if err := say(out, "Signed in as "+now.Email+"."); err != nil {
		return err
	}
	if now.Problem != "" {
		return errors.New(problemOf(now))
	}
	if left := balanceOf(now.Available); left != "" {
		return say(out, left)
	}
	return nil
}

// enter asks for the address and the digits until they are right, and ends where waiting is all that helps.
func enter(ctx context.Context, a *account.Account, in *bufio.Reader, out io.Writer) error {
	for {
		email, err := answer(ctx, in, out, "Email: ")
		if err != nil {
			return err
		}
		if err = a.SendCode(ctx, email); err == nil {
			break
		}
		if !errors.Is(err, account.NoAddress) {
			return err
		}
		if err := say(out, err.Error()); err != nil {
			return err
		}
	}
	for {
		digits, err := answer(ctx, in, out, "The six digits from the mail, or only Enter for a new mail: ")
		if err != nil {
			return err
		}
		if digits == "" {
			err = a.SendCode(ctx, a.State().Email)
		} else if err = a.UseCode(ctx, digits); err == nil {
			return nil
		}
		if err == nil {
			continue
		}
		if !errors.Is(err, account.WrongCode) && !errors.Is(err, account.OldCode) {
			return err
		}
		if err := say(out, err.Error()); err != nil {
			return err
		}
	}
}

func answer(ctx context.Context, in *bufio.Reader, out io.Writer, question string) (string, error) {
	if _, err := fmt.Fprint(out, question); err != nil {
		return "", err
	}
	type read struct {
		line string
		err  error
	}
	got := make(chan read, 1)
	go func() {
		line, err := in.ReadString('\n')
		got <- read{strings.TrimSpace(line), err}
	}()
	select {
	case <-ctx.Done():
	case r := <-got:
		if r.err == nil || r.line != "" {
			return r.line, nil
		}
	}
	return "", errors.New("nobody has signed in")
}

func signOut(ctx context.Context, a *account.Account, out io.Writer) error {
	s, err := a.Service.Status(ctx)
	if err != nil {
		return err
	}
	if isMine := a.State().Step == account.In; !isMine && s.Other == computer.Sits && s.SignedIn {
		return computer.NotAllowed // it is theirs
	} else if !isMine && !s.SignedIn {
		return say(out, "Nobody is signed in.")
	}
	if err := a.SignOut(ctx); errors.Is(err, account.Stays) {
		return say(out, err.Error())
	} else if err != nil {
		return errors.New(a.State().Wrong)
	}
	if s.Other != "" { // the VPN is somebody else's, and nothing has changed for them
		return say(out, "Signed out.")
	}
	return say(out, "Signed out. The VPN is off.")
}

// settle gives this computer its key before the VPN goes on, where the one who switches it on has signed in already.
func settle(ctx context.Context, c computer.Client) error {
	a, err := account.Mine(c)
	if err != nil {
		return nil //nolint:nilerr // somebody without a home has not signed in there: the service says so
	}
	// The VPN of somebody else would say that it is on.
	if s, err := c.Status(ctx); err == nil && s.Other == computer.Uses {
		return errors.New(account.InUse.Error() + " To use it yourself: iogrid-vpn sign-in")
	}
	if err := a.Settle(ctx); err != nil && a.State().Problem != "" {
		return errors.New(problemOf(a.State()))
	}
	return nil
}

// problemOf says in words what is wrong: our server has sentences of its own.
func problemOf(s account.State) string {
	if strings.Contains(s.Problem, " ") {
		return s.Problem
	}
	return computer.Problem(s.Problem).Error()
}

// toDo names the command where a person has to sign in.
func toDo(why computer.Problem) error {
	switch {
	case runtime.GOOS == "darwin":
	case why == computer.SignedOut:
		return errors.New("Sign in first: iogrid-vpn sign-in") //nolint:staticcheck // a sentence for the person
	case why == computer.MonthEnded:
		return errors.New("Your paid month is over. Sign in to go on: iogrid-vpn sign-in") //nolint:staticcheck // as above
	}
	return why
}

func balanceOf(available string) string {
	left, err := strconv.ParseInt(available, 10, 64)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("Your balance: %.2f GRID.", float64(max(left, 0)/1e7)/100) // never more than there is
}
