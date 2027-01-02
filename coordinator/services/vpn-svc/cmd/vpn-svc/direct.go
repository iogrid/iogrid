package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/server"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/way"
	"github.com/iogrid/iogrid/coordinator/shared/ownhome"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

// untraced are the beginnings of the paths of the direct way. A trace of them would tell from which internet address
// somebody uses their VPN, when and for how long, and whose devices are looked at. Those of a paid month would stand
// beside the trace of its payment, from the same address. And nothing says from where somebody had his number deleted.
var untraced = []string{"/v1/vpn/months", "/v1/vpn/sessions/home", "/v1/vpn/customers/", "/v1/vpn/forget", "/v1/vpn/way", "/v1/vpn/devices", "/internal/v1/vpn/accounts/", "/internal/v1/vpn/way/"}

// buildDirect returns the routes for the direct way between a person's own devices and their own computer
// (docs/contracts/vpn-way-v1.md), and between a customer's door and the computer that works for it (direct-v1.md). While
// both are off, only the one is there that forgets a person who leaves.
// At most one pod may have it on: the two ends of an introduction have to meet in one.
//
// homes is not nil when somebody can also go out through the home of somebody else (ADR 0033).
//
//	VPN_DIRECT           on or off (default)
//	VPN_HOMES            on or off (default); only together with VPN_DIRECT
//	VPN_HOMES_OF         the accounts whose computers may be such a home, with commas; all: everybody's; empty: nobody's
//	VPN_WAY_PASS_KEYS    the address of the keys that sign the passes of customers' doors; empty (default): there are no
//	                     doors. It counts also while VPN_DIRECT is off, and then only computers and doors come in
//	VPN_DIRECT_STUN      host:port with commas: the servers that tell an end its address outside. Two of them, on
//	                     different addresses, else nobody sees what kind of router it is
//	VPN_NOT_OFFERED_IN   countries, with commas, in place of the list in shared/ownhome
func buildDirect(pool *pgxpool.Pool, serviceToken string, computers *providerauth.Remote, logger *slog.Logger) (mount func(chi.Router), homes *server.Homes, err error) {
	countries, err := ownhome.Countries(os.Getenv("VPN_NOT_OFFERED_IN"))
	if err != nil {
		return nil, nil, err
	}
	providers := os.Getenv("PROVIDERS_SVC_URL")
	cfg := way.Config{
		Store: way.Postgres{Pool: pool}, ServiceToken: serviceToken, NotOfferedIn: countries,
		Home: way.Homes(providers, serviceToken), Computer: ownhome.Computers(providers, serviceToken),
		Log: logger.With(slog.String("subsystem", "vpn-way")),
	}
	shared := os.Getenv("VPN_HOMES")
	if shared != "" && shared != "off" && shared != "on" {
		return nil, nil, fmt.Errorf("VPN_HOMES=%q is neither on nor off", shared)
	}
	hosts, err := accounts(os.Getenv("VPN_HOMES_OF"))
	if err != nil {
		return nil, nil, fmt.Errorf("VPN_HOMES_OF: %w", err)
	}
	passKeys := os.Getenv("VPN_WAY_PASS_KEYS")
	if passKeys != "" {
		if cfg.Doors, err = way.Passes(context.Background(), passKeys); err != nil {
			return nil, nil, fmt.Errorf("VPN_WAY_PASS_KEYS: %w", err)
		}
		cfg.Works = way.Works(providers, serviceToken)
	}
	switch v := os.Getenv("VPN_DIRECT"); {
	case v != "on" && shared == "on":
		return nil, nil, errors.New("VPN_HOMES is on: VPN_DIRECT must be on as well")
	case v != "" && v != "off" && v != "on":
		return nil, nil, fmt.Errorf("VPN_DIRECT=%q is neither on nor off", v)
	case (v == "on" || passKeys != "") && (pool == nil || providers == "" || serviceToken == ""):
		return nil, nil, errors.New("VPN_DIRECT is on or VPN_WAY_PASS_KEYS is set: DATABASE_URL, PROVIDERS_SVC_URL and IOGRID_SERVICE_TOKEN must be set")
	case v == "on" || passKeys != "":
		cfg.OnlyDoors = v != "on"
		for server := range strings.SplitSeq(os.Getenv("VPN_DIRECT_STUN"), ",") {
			if server = strings.TrimSpace(server); server != "" {
				cfg.STUN = append(cfg.STUN, server)
			}
		}
		cfg.Metrics = prometheus.DefaultRegisterer
		if shared == "on" {
			cfg.Guests, cfg.Hosts, cfg.Held, cfg.Uplink = way.Postgres{Pool: pool}, hosts, computers.HeldNow, computers.Uplink
			if len(hosts) == 0 {
				logger.Warn("VPN_HOMES is on and VPN_HOMES_OF is empty: no computer can be a home for others")
			}
			cfg.Visit = way.VisitWebsite
		}
		hub := way.New(cfg)
		if shared == "on" {
			homes = &server.Homes{Pick: hub.Pick, Countries: hub.Countries, Add: func(ctx context.Context, s *store.Session, homeKey string, publicKey, secretHash []byte) (int, error) {
				ended, err := store.AddGuest(ctx, pool, s, homeKey, publicKey, secretHash)
				hub.GuestsOver(ended)
				return len(ended), err
			}, Over: hub.GuestsOver}
		}
		return hub.Mount, homes, nil
	case pool == nil:
		cfg.Store = way.Nothing{} // nothing was ever kept, and whoever leaves us hears just that
	}
	return way.New(cfg).MountOff, nil, nil
}

// accounts reads ids with commas between them, or the one word for everybody.
func accounts(list string) (all []string, err error) {
	for one := range strings.SplitSeq(list, ",") {
		switch one = strings.TrimSpace(one); one {
		case "":
		case way.Everybody:
			all = append(all, one)
		default:
			id, err := uuid.Parse(one)
			if err != nil {
				return nil, fmt.Errorf("%q is no account, and not %q", one, way.Everybody)
			}
			all = append(all, id.String())
		}
	}
	return all, nil
}
