package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/db"
)

const usage = `usage: identity-svc invited add <address>...     may sign in while the installation is closed
       identity-svc invited remove <address>...  no longer; open sessions end within minutes
       identity-svc invited list
       identity-svc mails list                   what became of the mails of the last weeks
       identity-svc mails opened <what>          who waits to hear that vpn, small, box, gpu or home is open
       identity-svc mails opened <what> --send   tells them now, each once and for ever
           --page /vpn    the page of the website that the button opens, instead of the first one
           --everybody    also addresses without an account and without an invitation. Anybody can
                          have typed them, and mails to strangers harm the sender of the sign-in codes
`

// command runs what an operator asks for in the pod of the service, with its
// settings and its database, and returns the exit code:
//
//	kubectl -n iogrid exec deploy/identity-svc -- /usr/local/bin/identity-svc invited add person@example.org
func command(args []string, out, errs io.Writer) int {
	if args[0] == "mails" {
		return mailsCommand(args[1:], out, errs)
	}
	if len(args) < 2 || args[0] != "invited" || (args[1] == "list") != (len(args) == 2) {
		_, _ = fmt.Fprint(errs, usage)
		return 2
	}
	cfg, err := config.Load()
	if err != nil {
		_, _ = fmt.Fprintln(errs, err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := db.Connect(ctx, db.Config{URL: cfg.DatabaseURL, MaxConns: 1})
	if err != nil {
		_, _ = fmt.Fprintln(errs, err)
		return 1
	}
	defer pool.Close()
	people := auth.New(auth.Options{Store: store.New(pool)})

	var each func(context.Context, string) (address string, changed bool, err error)
	var done, before string
	switch args[1] {
	case "add":
		each, done, before = people.Invite, "is invited", "was invited before"
	case "remove":
		each, done, before = people.Uninvite, "is not invited any more", "was not invited"
	case "list":
		addresses, err := people.Store.ListInvited(ctx)
		if err != nil {
			_, _ = fmt.Fprintln(errs, err)
			return 1
		}
		for _, address := range addresses {
			_, _ = fmt.Fprintln(out, address)
		}
		return 0
	default:
		_, _ = fmt.Fprint(errs, usage)
		return 2
	}
	code := 0
	for _, typed := range args[2:] {
		address, changed, err := each(ctx, typed)
		switch {
		case err != nil:
			_, _ = fmt.Fprintf(errs, "%q: %v\n", typed, err)
			code = 1
		case changed:
			_, _ = fmt.Fprintln(out, address, done)
		default:
			_, _ = fmt.Fprintln(out, address, before)
		}
	}
	if !cfg.InvitedOnly {
		_, _ = fmt.Fprintln(errs, "note: this service is open (IOGRID_PRIVATE_BETA is not true), so it lets in everybody")
	}
	return code
}
