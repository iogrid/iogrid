package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/ai"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/direct"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// Two, on different addresses: with one nobody sees what kind of router it is.
const usualSTUN = "stun.cloudflare.com:3478,stun.l.google.com:19302"

// buildDirect returns the routes with which a customer's program goes straight to a computer (docs/contracts/direct-v1.md).
// When it is on:
//
//	PROGRAM_GATEWAY_DIRECT_KEYS     the folder with current.pem, which signs the passes, and next.pem and previous.pem
//	PROGRAM_GATEWAY_DIRECT_WAY      where a door is introduced to its computer: wss://<the address of the API>/v1/vpn/way
//	PROGRAM_GATEWAY_DIRECT_STUN     two host:port with a comma, default the two of the VPN
//	PROGRAM_GATEWAY_DIRECT_THROUGH  on (default) or off: whoever has no direct way may still go over this server
//	VPN_SVC_URL                     who knows which computers can be reached
//
// The receipts are taken and the passes settled also while it is off: whoever switches it off leaves no customer with
// credit that is held, and no computer without its pay.
func buildDirect(ctx context.Context, p parts, door *ai.Door) (func(chi.Router), error) {
	on, err := isOn("PROGRAM_GATEWAY_DIRECT")
	if err != nil {
		return nil, err
	}
	billing, routes := os.Getenv("BILLING_SVC_URL"), []string{"/v1/direct/start", "/v1/direct/keys", "/v1/direct/passes"}
	if billing == "" && !on {
		return off(append(routes, "/v1/direct/receipts")...), nil // no pass was ever given out
	}
	ledger, err := ai.NewBilling(billing, toBilling(billing))
	if err != nil {
		return nil, err
	}
	accounts := direct.NewAccounts(p.passes, ledger, p.computers.Key, p.logger)
	mount := off(routes...)
	if on {
		passes, err := buildPasses(ctx, p, door, ledger)
		if err != nil {
			return nil, err
		}
		mount = passes.Mount
	}
	go accounts.Run(ctx)
	return func(r chi.Router) {
		mount(r)
		accounts.Mount(r)
	}, nil
}

func buildPasses(ctx context.Context, p parts, door *ai.Door, ledger ai.Ledger) (*direct.Passes, error) {
	if door == nil {
		return nil, errors.New("PROGRAM_GATEWAY_DIRECT needs PROGRAM_GATEWAY_AI: it knows which computer may answer whom")
	}
	way := os.Getenv("PROGRAM_GATEWAY_DIRECT_WAY")
	if !strings.HasPrefix(way, "wss://") {
		return nil, fmt.Errorf("PROGRAM_GATEWAY_DIRECT_WAY=%q does not begin with wss://", way)
	}
	stun := strings.Split(cmp.Or(os.Getenv("PROGRAM_GATEWAY_DIRECT_STUN"), usualSTUN), ",")
	for i := range stun {
		stun[i] = strings.TrimSpace(stun[i])
		if host, port, err := net.SplitHostPort(stun[i]); err != nil || host == "" || port == "" || len(stun) != 2 {
			return nil, errors.New("PROGRAM_GATEWAY_DIRECT_STUN has to be two host:port with a comma between them")
		}
	}
	through := true
	if os.Getenv("PROGRAM_GATEWAY_DIRECT_THROUGH") != "" {
		var err error
		if through, err = isOn("PROGRAM_GATEWAY_DIRECT_THROUGH"); err != nil {
			return nil, err
		}
	}
	ways, err := direct.NewVPN(os.Getenv("VPN_SVC_URL"), svcauth.Transport(os.Getenv(svcauth.EnvVar), nil))
	if err != nil {
		return nil, fmt.Errorf("VPN_SVC_URL: %w", err)
	}
	signer, err := direct.NewSigner(os.Getenv("PROGRAM_GATEWAY_DIRECT_KEYS"), p.logger)
	if err != nil {
		return nil, fmt.Errorf("PROGRAM_GATEWAY_DIRECT_KEYS: %w", err)
	}
	go signer.Run(ctx)
	return &direct.Passes{
		Table: p.passes, Door: door, Ledger: ledger, Ways: ways, Signer: signer, Way: way, STUN: stun, Through: through, Log: p.logger,
	}, nil
}
