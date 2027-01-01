package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/mails"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/notice"
	"github.com/iogrid/iogrid/coordinator/shared/db"
)

// mailsCommand runs `identity-svc mails ...` in the pod of the service. It sends nothing itself: it
// writes the mails down, and the service sends them.
func mailsCommand(args []string, out, errs io.Writer) int {
	wrong := func() int {
		_, _ = fmt.Fprint(errs, usage)
		return 2
	}
	var what string
	page, send, everybody := "/", false, false
	switch {
	case len(args) == 1 && args[0] == "list":
	case len(args) >= 2 && args[0] == "opened":
		what = args[1]
		for rest := args[2:]; len(rest) > 0; rest = rest[1:] {
			switch {
			case rest[0] == "--send":
				send = true
			case rest[0] == "--everybody":
				everybody = true
			case rest[0] == "--page" && len(rest) > 1:
				page, rest = rest[1], rest[1:]
			default:
				return wrong()
			}
		}
	default:
		return wrong()
	}

	fail := func(err error) int {
		_, _ = fmt.Fprintln(errs, err)
		return 1
	}
	cfg, err := config.Load()
	if err != nil {
		return fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := db.Connect(ctx, db.Config{URL: cfg.DatabaseURL, MaxConns: 1})
	if err != nil {
		return fail(err)
	}
	defer pool.Close()
	var post mails.Post
	if cfg.NoticeURL != "" {
		if post, err = notice.New(cfg.NoticeURL, cfg.NoticeTokenPath); err != nil {
			return fail(err)
		}
	}
	box, err := mails.New(pool, mails.Setting{Site: cfg.SiteURL, Writes: cfg.Mails, Post: post}, slog.New(slog.NewTextHandler(errs, nil)))
	if err != nil {
		return fail(err)
	}
	if !box.On() {
		defer func() {
			_, _ = fmt.Fprintln(errs, "note: this installation writes only the mails about a wallet and about alarms (IOGRID_MAILS is not true)")
		}()
	}

	if what == "" {
		counts, trouble, err := box.Look(ctx)
		if err != nil {
			return fail(err)
		}
		for _, c := range counts {
			_, _ = fmt.Fprintf(out, "%-10s %-8s %d\n", c.Kind, c.State, c.Mails)
		}
		for _, t := range trouble {
			whom := t.Address
			if whom == "" && t.User != nil {
				whom = "user " + t.User.String()
			}
			_, _ = fmt.Fprintf(out, "%s: %s for %s, made %s, tries %d, mail %s\n", t.State, t.Kind, whom, t.Made.UTC().Format(time.DateTime), t.Tries, t.ID)
		}
		return 0
	}

	waiting, err := box.Asked(ctx, what)
	if err != nil {
		return fail(err)
	}
	if !send {
		_, _ = fmt.Fprintf(out, "%d wait for %s, and %d more whom nobody has vouched for (--everybody). Nobody was told: --send does it.\n", waiting.Known, what, waiting.Unknown)
		return 0
	}
	n, err := box.Open(ctx, what, page, everybody)
	if err != nil {
		return fail(err)
	}
	_, _ = fmt.Fprintf(out, "%d get a mail about %s now, one every few seconds.\n", n, what)
	return 0
}
