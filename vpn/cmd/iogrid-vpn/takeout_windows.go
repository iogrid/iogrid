package main

import (
	"context"
	"io"
	"time"

	"github.com/iogrid/iogrid/vpn/account"
	"github.com/iogrid/iogrid/vpn/computer"
)

// takeOut takes this computer out of the account of the person who takes the VPN away. Mostly it is theirs. What is in the
// account of somebody else only that person can end, so it says that it stays. Where the .msi brought the VPN, the window does
// this for everybody (vpn/app/sessions_windows.go).
func takeOut(out io.Writer) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	soon, done := context.WithTimeout(ctx, 10*time.Second)
	_ = off(soon, client(), io.Discard) // then the way to our server is the one of this computer
	s, _ := client().Status(soon)
	done()
	a, err := account.Mine(client())
	if err == nil {
		err = a.TakeOut(ctx, "")
	}
	if err != nil || s.Other == computer.Uses || s.Other == computer.Sits && s.SignedIn {
		_ = say(out, account.StillIn.Error())
	}
}
