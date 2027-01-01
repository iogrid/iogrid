package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/way"
	"github.com/iogrid/iogrid/coordinator/shared/ownhome"
)

// untraced are the beginnings of the paths of the direct way. A trace of them would tell from which internet address
// somebody uses their VPN, when and for how long, and whose devices are looked at. Those of a paid month would stand
// beside the trace of its payment, from the same address. And nothing says from where somebody had his number deleted.
var untraced = []string{"/v1/vpn/months", "/v1/vpn/customers/", "/v1/vpn/forget", "/v1/vpn/way", "/v1/vpn/devices", "/internal/v1/vpn/accounts/"}

// buildDirect returns the routes for the direct way between a person's own devices and their own computer
// (docs/contracts/vpn-way-v1.md). While it is off, only the one is there that forgets a person who leaves.
// At most one pod may have it on: the two ends of an introduction have to meet in one.
//
//	VPN_DIRECT           on or off (default)
//	VPN_DIRECT_STUN      host:port with commas: the servers that tell an end its address outside. Two of them, on
//	                     different addresses, else nobody sees what kind of router it is
//	VPN_NOT_OFFERED_IN   countries, with commas, in place of the list in shared/ownhome
func buildDirect(pool *pgxpool.Pool, serviceToken string, logger *slog.Logger) (func(chi.Router), error) {
	countries, err := ownhome.Countries(os.Getenv("VPN_NOT_OFFERED_IN"))
	if err != nil {
		return nil, err
	}
	providers := os.Getenv("PROVIDERS_SVC_URL")
	cfg := way.Config{
		Store: way.Postgres{Pool: pool}, ServiceToken: serviceToken, NotOfferedIn: countries,
		Home: way.Homes(providers, serviceToken), Computer: ownhome.Computers(providers, serviceToken),
		Log: logger.With(slog.String("subsystem", "vpn-way")),
	}
	switch v := os.Getenv("VPN_DIRECT"); {
	case v != "" && v != "off" && v != "on":
		return nil, fmt.Errorf("VPN_DIRECT=%q is neither on nor off", v)
	case v == "on" && (pool == nil || providers == "" || serviceToken == ""):
		return nil, errors.New("VPN_DIRECT is on: DATABASE_URL, PROVIDERS_SVC_URL and IOGRID_SERVICE_TOKEN must be set")
	case v == "on":
		for server := range strings.SplitSeq(os.Getenv("VPN_DIRECT_STUN"), ",") {
			if server = strings.TrimSpace(server); server != "" {
				cfg.STUN = append(cfg.STUN, server)
			}
		}
		cfg.Metrics = prometheus.DefaultRegisterer
		return way.New(cfg).Mount, nil
	case pool == nil:
		cfg.Store = way.Nothing{} // nothing was ever kept, and whoever leaves us hears just that
	}
	return way.New(cfg).MountOff, nil
}
