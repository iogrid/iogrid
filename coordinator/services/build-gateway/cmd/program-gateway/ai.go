package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/ai"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// buildAI returns the routes for AI in the form of OpenAI (docs/contracts/programs-v1.md). When it is on:
//
//	BILLING_SVC_URL                 the ledger, which every call is charged in
//	PROGRAM_GATEWAY_AI_WORKSPACE    ioGrid's own workspace, which the programs with the models belong to
//	PROGRAM_GATEWAY_AI_MODELS       which model is which program: gpt-oss-20b=<id> piper=<id>
//	PROGRAM_GATEWAY_AI_ONLY_ON      <workspace>=<computer>,<computer>: the only workspaces that get answers, each from its computers
//
// The door itself is for the passes to a computer (direct.go); nil while it is off.
func buildAI(ctx context.Context, p parts, lines line.Lines) (func(chi.Router), *ai.Door, error) {
	switch on, err := isOn("PROGRAM_GATEWAY_AI"); {
	case err != nil:
		return nil, nil, err
	case !on:
		return off("/v1/ai/models", "/v1/ai/chat/completions", "/v1/ai/audio/transcriptions", "/v1/ai/audio/speech"), nil, nil
	case lines == nil:
		return nil, nil, errors.New("PROGRAM_GATEWAY_AI needs PROGRAM_GATEWAY_LINE: the models are on people's computers")
	}
	token, billing := os.Getenv(svcauth.EnvVar), os.Getenv("BILLING_SVC_URL")
	customers, err := p.customers("ai")
	if err != nil {
		return nil, nil, err
	}
	ledger, err := ai.NewBilling(billing, toBilling(billing))
	if err != nil {
		return nil, nil, err
	}
	workspace := os.Getenv("PROGRAM_GATEWAY_AI_WORKSPACE")
	if err := credit.Workspace(workspace); err != nil {
		return nil, nil, fmt.Errorf("PROGRAM_GATEWAY_AI_WORKSPACE: %w", err)
	}
	models, err := ai.Programs(os.Getenv("PROGRAM_GATEWAY_AI_MODELS"))
	if err != nil {
		return nil, nil, fmt.Errorf("PROGRAM_GATEWAY_AI_MODELS: %w", err)
	}
	only, err := ai.OnlyOn(os.Getenv("PROGRAM_GATEWAY_AI_ONLY_ON"))
	if err != nil {
		return nil, nil, fmt.Errorf("PROGRAM_GATEWAY_AI_ONLY_ON: %w", err)
	}
	if len(only) == 0 {
		p.logger.ErrorContext(ctx, "nobody gets answers for AI: PROGRAM_GATEWAY_AI_ONLY_ON names no workspace")
	}
	for workspace, computers := range only {
		p.logger.InfoContext(ctx, "the calls of a workspace go to named computers only", "workspace_id", workspace, "computers", len(computers))
	}
	door := ai.New(ai.Options{
		Logger: p.logger, Customers: customers, Directory: p.tables, Lines: lines, Ledger: ledger,
		Computer: askForComputers(os.Getenv("PROVIDERS_SVC_URL"), token), Workspace: workspace, Programs: models, OnlyOn: only, Tally: p.tally,
	})
	return door.Mount, door, nil
}

// askForComputers asks providers-svc whose computer it is, and whether a customer's words may go there: ioGrid has
// checked it, and its owner has said yes to the terms that name AI.
func askForComputers(providersURL, serviceToken string) func(context.Context, string) (ai.Computer, error) {
	client := &http.Client{Timeout: 2 * time.Second, Transport: svcauth.Transport(serviceToken, nil)}
	return func(ctx context.Context, providerID string) (ai.Computer, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			strings.TrimRight(providersURL, "/")+"/internal/v1/providers/"+url.PathEscape(providerID)+"/build-trust", nil)
		if err != nil {
			return ai.Computer{}, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return ai.Computer{}, err
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return ai.Computer{}, fmt.Errorf("providers-svc answers %d", resp.StatusCode)
		}
		var said struct {
			Trusted bool   `json:"trusted"`
			Owner   string `json:"owner_user_id"`
			Agreed  bool   `json:"programs"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&said)
		return ai.Computer{Owner: said.Owner, Checked: said.Trusted && said.Agreed}, err
	}
}
