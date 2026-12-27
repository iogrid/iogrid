package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/vpn"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// gbADay is what one device may use in a day: all of it passes our server twice.
const gbADay = 10

// buildVPN returns the routes for our page about the VPN through one's own home (docs/contracts/vpn-v1.md),
// and lets the devices in while it is on. It takes the same lines as the programs, so they have to be on.
//
//	PROGRAM_GATEWAY_VPN  on or off (default)
//	VPN_ADDRESS          our name for the devices, which the edge passes on without opening TLS
//	VPN_LISTEN_ADDR      default :8443
//	VPN_CERT_FILE        the certificate for that name, and
//	VPN_KEY_FILE         its key; both are read again when they change
//	VPN_OUR_DOMAINS      our own domains, with commas: they go around the VPN
//	VPN_NOT_OFFERED_IN   countries, with commas, in place of the list in internal/vpn/country.go
func buildVPN(ctx context.Context, p parts, lines line.Lines) (func(chi.Router), error) {
	countries, err := vpn.Countries(os.Getenv("VPN_NOT_OFFERED_IN"))
	if err != nil {
		return nil, err
	}
	token := strings.TrimSpace(os.Getenv(svcauth.EnvVar))
	routes := &vpn.Routes{NotOfferedIn: countries, ServiceToken: token}
	switch on, err := isOn("PROGRAM_GATEWAY_VPN"); {
	case err != nil:
		return nil, err
	case !on:
		return routes.Mount, nil
	case lines == nil:
		return nil, errors.New("PROGRAM_GATEWAY_VPN is on, and the line is not")
	}
	routes.Address = os.Getenv("VPN_ADDRESS")
	cert, key := os.Getenv("VPN_CERT_FILE"), os.Getenv("VPN_KEY_FILE")
	ours := domains(os.Getenv("VPN_OUR_DOMAINS"))
	if routes.Address == "" || cert == "" || key == "" || len(ours) == 0 {
		return nil, errors.New("PROGRAM_GATEWAY_VPN is on: VPN_ADDRESS, VPN_CERT_FILE, VPN_KEY_FILE and VPN_OUR_DOMAINS must be set")
	}
	passes := vpn.NewTable(p.pool)
	if err := passes.EnsureSchema(ctx); err != nil {
		return nil, err
	}
	routes.Door = &vpn.Door{
		Lines: lines, Passes: passes, Ours: ours, GBADay: gbADay, Logger: p.logger,
		Owner: ownerOf(os.Getenv("PROVIDERS_SVC_URL"), token),
	}
	address := os.Getenv("VPN_LISTEN_ADDR")
	if address == "" {
		address = ":8443"
	}
	on, err := new(net.ListenConfig).Listen(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	// When this pod is told to stop, the devices go to the next one first, and the last count comes after them.
	keep, over := context.WithCancel(context.WithoutCancel(ctx))
	go routes.Door.Keep(keep)
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	go func() {
		if err := routes.Door.Listen(ctx, on, cert, key); err != nil {
			p.logger.Error("vpn: no device gets in", slog.String("error", err.Error()))
			os.Exit(1)
		}
		stop()
		over()
	}()
	return routes.Mount, nil
}

func domains(setting string) []string {
	var all []string
	for name := range strings.SplitSeq(setting, ",") {
		if name = strings.ToLower(strings.Trim(strings.TrimSpace(name), ".")); name != "" {
			all = append(all, name)
		}
	}
	return all
}

// ownerFor is how long the owner of a computer counts without being asked for again.
const ownerFor = time.Minute

// ownerOf asks providers-svc whose a computer is. One that was taken out of its account is nobody's.
func ownerOf(providersURL, serviceToken string) vpn.Owner {
	type entry struct {
		owner string
		until time.Time
	}
	var (
		mu     sync.Mutex
		known  = map[string]entry{}
		client = &http.Client{Timeout: 2 * time.Second, Transport: svcauth.Transport(serviceToken, nil)}
	)
	return func(ctx context.Context, providerID string) (string, error) {
		mu.Lock()
		e, ok := known[providerID]
		mu.Unlock()
		if ok && time.Now().Before(e.until) {
			return e.owner, nil
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			strings.TrimRight(providersURL, "/")+"/internal/v1/providers/"+url.PathEscape(providerID)+"/build-trust", nil)
		if err != nil {
			return "", err
		}
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer func() { _ = resp.Body.Close() }()
		var is struct {
			Owner   string `json:"owner_user_id"`
			Removed bool   `json:"removed"`
		}
		switch resp.StatusCode {
		case http.StatusOK:
			if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&is); err != nil {
				return "", err
			}
		case http.StatusNotFound, http.StatusConflict: // stopped, or paired away
		default:
			return "", fmt.Errorf("providers-svc answered %s", resp.Status)
		}
		if is.Removed {
			is.Owner = ""
		}
		mu.Lock()
		defer mu.Unlock()
		known[providerID] = entry{owner: is.Owner, until: time.Now().Add(ownerFor)}
		return is.Owner, nil
	}
}
