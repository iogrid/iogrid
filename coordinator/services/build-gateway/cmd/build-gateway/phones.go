package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/phones"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// Phones in the browser that stay (ADR 0008). They are there where demos are, and one that is open is a demo.
// Their settings:
//
//	BUILD_GATEWAY_SECRETS_KEY        see main.go; the keys of their viewers are made from it. Without it there are none.
//	BUILD_GATEWAY_PHONES_IPHONE_WORKSPACES
//	                                 the workspaces that may have an iPhone, with commas; default the one of
//	                                 BUILD_GATEWAY_STATIC_WORKSPACE, which is our own (#865). Android is open to all.
//	BUILD_GATEWAY_PHONES_KEY         random text of at least 32 characters, for the data of the phones: with it the key of each
//	                                 phone is encrypted. It never changes: without it nobody can read that data again.
//	                                 Not set: a phone stays, but its data is not kept.
//	BUILD_GATEWAY_PHONES_RESIZE_KEPT true lets the size of a phone that stays change. Default off until the Mac trial
//	                                 iphone-sizes-1 proves a kept phone's apps, files, settings and icons survive the
//	                                 reshape (Refs #1062 rollout); until then Change refuses it. A new phone may be any size.
//	BUILD_GATEWAY_PHONES_DATA        the platforms whose data is kept, default android,ios; off for none.
//	BUILD_GATEWAY_PHONES_MAX_STORED_MB
//	                                 what is kept of all phones together, default 1000. It lies beside the files of builds
//	                                 (BUILD_GATEWAY_S3_*), under phones/.
//	BUILD_GATEWAY_PHONES_MAX_CUSTOMER_MB
//	                                 the share of one workspace, default 500, and never more than half of all. One save may have
//	                                 half of a share.
//	BUILD_GATEWAY_DEMO_DEVICE_URL    see demos.go: a browser sends an app to the same host, and a machine the data.
//	BUILD_GATEWAY_DEMO_PAGE_URL      see demos.go: its website is the only one whose pages may do that.
//	IDENTITY_SVC_URL                 is told when the GRID of a workspace with phones are nearly used up. It writes the mail, when
//	                                 IOGRID_MAILS is on there. Not set: nobody is told.
func buildPhones(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool, svc *builds.Service, demo *demos.Service, storage s3artifact.Storage, ledger *credit.Client, callers *workload.Receiver, keys auth.Validator) func(chi.Router) {
	h := phones.HTTP{Token: strings.TrimSpace(os.Getenv(svcauth.EnvVar)), Callers: callers, Keys: auth.WhileOpen(keys, svc.Closed)}
	// The host that the machines of demos connect to is this service for everybody outside: wss is https there.
	h.Base = "http" + strings.TrimRight(strings.TrimPrefix(os.Getenv("BUILD_GATEWAY_DEMO_DEVICE_URL"), "ws"), "/")
	if u, err := url.Parse(os.Getenv("BUILD_GATEWAY_DEMO_PAGE_URL")); err == nil && u.Host != "" {
		h.Origins = []string{u.Scheme + "://" + u.Host}
	}
	secret := os.Getenv("BUILD_GATEWAY_SECRETS_KEY")
	if pool == nil || demo == nil || secret == "" {
		return h.Mount // which says that there are none
	}
	iphones, err := workspaces(os.Getenv("BUILD_GATEWAY_PHONES_IPHONE_WORKSPACES"), os.Getenv("BUILD_GATEWAY_STATIC_WORKSPACE"))
	if err != nil {
		refuse(logger, "BUILD_GATEWAY_PHONES_IPHONE_WORKSPACES: "+err.Error())
	}
	o := phones.Options{Pool: pool, Demos: demo, Builds: svc, Secret: secret, IPhones: iphones, Logger: logger}
	if v := os.Getenv("BUILD_GATEWAY_PHONES_RESIZE_KEPT"); v != "" {
		on, err := strconv.ParseBool(v)
		if err != nil {
			refuse(logger, "BUILD_GATEWAY_PHONES_RESIZE_KEPT must be true or false")
		}
		o.ResizeKept = on
	}
	if ledger != nil {
		o.Ledger = ledger
	}
	if o.Data, err = phoneData(logger, storage, h.Base); err != nil {
		refuse(logger, err.Error())
	}
	s, err := phones.New(o)
	if err != nil {
		refuse(logger, err.Error())
	}
	if err := s.EnsureSchema(ctx); err != nil {
		refuse(logger, err.Error())
	}
	if err := fits(ctx, s); err != nil {
		// Builds and demos go on. The phones with data are refused, with words that say why.
		logger.ErrorContext(ctx, "the settings BUILD_GATEWAY_PHONES_* do not fit to the data of the phones, so none is kept, and no phone that has some is opened", "err", err)
		o.Data = nil
		if s, err = phones.New(o); err != nil {
			refuse(logger, err.Error())
		}
	}
	svc.EndsWith(s.EraseWorkspace)
	go s.Run(ctx)
	go s.TellNews(ctx, os.Getenv("IDENTITY_SVC_URL"), h.Token)
	logger.InfoContext(ctx, "phones in the browser that stay", "iphone_workspaces", len(iphones), "data", o.Data != nil)
	h.Service = s
	return h.Mount
}

func fits(ctx context.Context, s *phones.Service) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return s.Fits(ctx)
}

// phoneData reads the settings for the data of the phones, nil when it is not kept.
func phoneData(logger *slog.Logger, storage s3artifact.Storage, base string) (*phones.Data, error) {
	platforms, err := platformsOf(os.Getenv("BUILD_GATEWAY_PHONES_DATA"))
	if err != nil {
		return nil, fmt.Errorf("BUILD_GATEWAY_PHONES_DATA: %w", err)
	}
	key := strings.TrimSpace(os.Getenv("BUILD_GATEWAY_PHONES_KEY")) // the end of a line does not count, see newWrapping
	missing := ""
	switch {
	case len(platforms) == 0:
		return nil, nil
	case key == "":
		missing = "BUILD_GATEWAY_PHONES_KEY"
	case storage == nil:
		missing = "an object store"
	case base == "http" || base == "":
		missing = "BUILD_GATEWAY_DEMO_DEVICE_URL"
	}
	if missing != "" {
		logger.Warn("the data of phones is not kept", "missing", missing)
		return nil, nil
	}
	return &phones.Data{Storage: storage, Secret: key, URL: base, Platforms: platforms, Most: numberEnv(logger, "BUILD_GATEWAY_PHONES_MAX_STORED_MB") << 20,
		Share: numberEnv(logger, "BUILD_GATEWAY_PHONES_MAX_CUSTOMER_MB") << 20}, nil
}

// platformsOf reads a list of platforms: all of them without one, and none for off.
func platformsOf(list string) ([]string, error) {
	all := []string{builds.PlatformAndroid, builds.PlatformIOS}
	switch strings.TrimSpace(list) {
	case "":
		return all, nil
	case "off":
		return nil, nil
	}
	var some []string
	for p := range strings.SplitSeq(list, ",") {
		if p = strings.TrimSpace(p); !slices.Contains(all, p) {
			return nil, fmt.Errorf("%q is not one of android, ios", p)
		}
		some = append(some, p)
	}
	return some, nil
}

// workspaces reads a list of ids; without one it is our own. gateway-bff names a workspace in small letters.
func workspaces(list, ours string) ([]string, error) {
	if strings.TrimSpace(list) == "" {
		return []string{strings.ToLower(ours)}, nil
	}
	var all []string
	for w := range strings.SplitSeq(list, ",") {
		if w = strings.TrimSpace(w); w == "" {
			continue
		}
		id, err := uuid.Parse(w)
		if err != nil {
			return nil, fmt.Errorf("%q is not the id of a workspace", w)
		}
		all = append(all, id.String())
	}
	return all, nil
}
