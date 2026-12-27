package main

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
)

// Demos in the browser (ADR 0006). Their settings:
//
//	BUILD_GATEWAY_DEMOS              on or off (default). Off also ends what runs.
//	DEMO_GATEWAY_TOKEN               what demo-gateway shows; the same value there.
//	BUILD_GATEWAY_DEMO_PAGE_URL      the page that a visitor opens (https://host/demo).
//	                                 Its website is the only one whose pages may start one.
//	BUILD_GATEWAY_DEMO_DEVICE_URL    where the machine connects to (wss://host).
//	BUILD_GATEWAY_DEMO_KIT           the file with the program for the machine, a tar.gz.
//	BUILD_GATEWAY_DEMO_KIT_ANDROID   the same for apps for Android. Without it, or without
//	                                 BUILD_GATEWAY_ANDROID=on, there are no demos of those.
//	BUILD_GATEWAY_DEMO_DIRECT        on (default) or off: visitor and machine may look for a
//	                                 direct way to each other, and learn their addresses then.
//	BUILD_GATEWAY_DEMO_STUN          the servers that help them, host:port, up to four with commas;
//	                                 default Cloudflare's and Google's.
//	BUILD_GATEWAY_DEMO_ORDERS        demos with a machine at a time, default 1.
//	BUILD_GATEWAY_DEMO_OPEN          open demos in all, with those that wait, default 20.
//	BUILD_GATEWAY_DEMO_PER_WORKSPACE open ones of a workspace, default 2. Also of each person
//	                                 who makes links, in all his workspaces.
//	BUILD_GATEWAY_DEMO_LINKS_PER_BUILD
//	                                 links that work at a time, default 5.
//	BUILD_GATEWAY_DEMO_START_MINUTES, _WAIT_MINUTES
//	                                 how long a start may take until its picture, and how long
//	                                 a visitor waits for a machine; default 15 and 30.
//	BUILD_GATEWAY_DEMO_FREE_START_MINUTES
//	                                 how much longer the starts of a workspace may take in 24
//	                                 hours than it had phones, default 60. A start is free.
//
//	BUILD_GATEWAY_PHONES_WHOLE       the platforms on which the phone of its owner has a home screen and as
//	                                 many apps as he puts on it, such as android,ios. Without a value, or with
//	                                 off, there is none: a new image alone changes no phone. On another
//	                                 platform it opens like that of a visitor, with his oldest app. This
//	                                 is the way back, not an older image.
//
// There is no setting for how long a phone runs: it runs until somebody ends it. What a link
// allows beyond that is up to its maker, see demos.OwnLimits.
//
// Demos need the database, the object store and the key for secrets.
func buildDemos(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool, svc *builds.Service, validator auth.Validator) (func(chi.Router), *demos.Service) {
	on := onOff(logger, "BUILD_GATEWAY_DEMOS")
	if pool == nil {
		if on {
			refuse(logger, "BUILD_GATEWAY_DEMOS needs DATABASE_URL")
		}
		return func(chi.Router) {}, nil
	}
	whole, err := platformsOf(cmp.Or(strings.TrimSpace(os.Getenv("BUILD_GATEWAY_PHONES_WHOLE")), "off"))
	if err != nil {
		refuse(logger, "BUILD_GATEWAY_PHONES_WHOLE: "+err.Error())
	}
	page := os.Getenv("BUILD_GATEWAY_DEMO_PAGE_URL")
	o := demos.Options{
		Pool: pool, Builds: svc, Logger: logger, On: on, Whole: whole,
		PageURL: page, DeviceURL: os.Getenv("BUILD_GATEWAY_DEMO_DEVICE_URL"),
		Limits: demos.Limits{
			Orders:        int(numberEnv(logger, "BUILD_GATEWAY_DEMO_ORDERS")),
			Open:          int(numberEnv(logger, "BUILD_GATEWAY_DEMO_OPEN")),
			OpenPerSpace:  int(numberEnv(logger, "BUILD_GATEWAY_DEMO_PER_WORKSPACE")),
			LinksPerBuild: int(numberEnv(logger, "BUILD_GATEWAY_DEMO_LINKS_PER_BUILD")),
			StartWithin:   time.Duration(numberEnv(logger, "BUILD_GATEWAY_DEMO_START_MINUTES")) * time.Minute,
			WaitFor:       time.Duration(numberEnv(logger, "BUILD_GATEWAY_DEMO_WAIT_MINUTES")) * time.Minute,
			FreeStarts:    time.Duration(numberEnv(logger, "BUILD_GATEWAY_DEMO_FREE_START_MINUTES")) * time.Minute,
		},
	}
	if o.Direct, o.Stun, err = direct(os.Getenv); err != nil {
		refuse(logger, err.Error())
	}
	token := os.Getenv("DEMO_GATEWAY_TOKEN")
	if on {
		if token == "" {
			refuse(logger, "BUILD_GATEWAY_DEMOS needs DEMO_GATEWAY_TOKEN")
		}
		if o.Kit, err = os.ReadFile(os.Getenv("BUILD_GATEWAY_DEMO_KIT")); err != nil {
			refuse(logger, "BUILD_GATEWAY_DEMOS needs the file of BUILD_GATEWAY_DEMO_KIT: "+err.Error())
		}
		if name := os.Getenv("BUILD_GATEWAY_DEMO_KIT_ANDROID"); name != "" && onOff(logger, "BUILD_GATEWAY_ANDROID") {
			if o.KitAndroid, err = os.ReadFile(name); err != nil {
				refuse(logger, "the file of BUILD_GATEWAY_DEMO_KIT_ANDROID: "+err.Error())
			}
		}
	}
	d, err := demos.New(o)
	if err != nil {
		refuse(logger, err.Error())
	}
	if err := d.EnsureSchema(ctx); err != nil {
		refuse(logger, err.Error())
	}
	svc.NotAnew(d.Used)
	svc.AskAboutPhones(d)
	go d.Run(ctx) // also when they are off: what runs has to end
	logger.Info("demos in the browser", slog.Bool("on", on), slog.Bool("android", o.KitAndroid != nil), slog.Bool("direct", on && o.Direct), slog.Any("whole_phones", whole))
	h := demos.HTTP{Service: d, Validator: validator, Token: token}
	if u, err := url.Parse(page); err == nil && u.Host != "" {
		h.Origins = []string{u.Scheme + "://" + u.Host}
	}
	svc.EndsWith(d.EndWorkspace)
	svc.EndsWithPerson(d.EndPerson)
	return h.Mount, d
}

// onOff reads a switch that is off without a word.
func onOff(logger *slog.Logger, name string) bool {
	switch strings.TrimSpace(os.Getenv(name)) {
	case "", "off":
		return false
	case "on":
		return true
	}
	refuse(logger, name+" must be on or off")
	return false
}

// usualStun are free, and promise nothing: without them all goes through demo-gateway.
const usualStun = "stun.cloudflare.com:3478,stun.l.google.com:19302"

// direct reads the two settings of the direct way. New looks at the names of the servers.
func direct(env func(string) string) (on bool, stun []string, err error) {
	switch strings.TrimSpace(env("BUILD_GATEWAY_DEMO_DIRECT")) {
	case "", "on":
	case "off":
		return false, nil, nil
	default:
		return false, nil, errors.New("BUILD_GATEWAY_DEMO_DIRECT must be on or off")
	}
	for s := range strings.SplitSeq(cmp.Or(strings.TrimSpace(env("BUILD_GATEWAY_DEMO_STUN")), usualStun), ",") {
		stun = append(stun, strings.TrimSpace(s))
	}
	return true, stun, nil
}

func refuse(logger *slog.Logger, why string) {
	logger.Error("refusing to start: " + why)
	os.Exit(1)
}
