package app

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/iogrid/iogrid/vpn/account"
	"github.com/iogrid/iogrid/vpn/computer"
)

// mostSignIn is longer than any address with its order.
const mostSignIn = 1024 // bytes

// signIn answers the page about the person who is signed in. Whatever was asked, the answer is how it is now.
func (c Computer) signIn(w http.ResponseWriter, r *http.Request) {
	if c.Account == nil {
		say(w, struct{}{})
		return
	}
	if r.Method == http.MethodPost {
		var o struct{ Do, Email, Code string }
		line, err := io.ReadAll(io.LimitReader(r.Body, mostSignIn+1))
		if err != nil || len(line) > mostSignIn || json.Unmarshal(line, &o) != nil {
			say(w, trouble{computer.NotUnderstood})
			return
		}
		// What went wrong is in the state.
		switch ctx := r.Context(); o.Do {
		case "code":
			_ = c.Account.SendCode(ctx, o.Email)
		case "use":
			_ = c.Account.UseCode(ctx, o.Code)
		case "change":
			c.Account.ChangeEmail()
		case "look":
			_ = c.Account.Look(ctx)
		case "take":
			_ = c.Account.Take(ctx)
		case "sign-out":
			_ = c.Account.SignOut(ctx)
		default:
			say(w, trouble{computer.NotUnderstood})
			return
		}
	}
	say(w, c.Account.State())
}

// hasToSignIn: the service has no key here, and nobody is signed in who could get one.
func (c Computer) hasToSignIn(s *computer.Status) bool {
	return s != nil && !s.SignedIn && s.PaidUntil == "" && c.Account != nil && c.Account.State().Step != account.In
}
