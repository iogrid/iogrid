// Package outside asks the two services that know what the ledger does not: identity-svc for the
// workspace that an owner's earnings go into, and providers-svc for whether a Mac's earnings are
// good. It implements ledger.Outside.
//
// Whoever does not answer, or answers without the word that is asked for, is an error and never
// a no or a yes: the earnings then stay payable, and the next round asks again.
package outside

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// patience is how long one question waits for its answer.
const patience = 3 * time.Second

// errUnknown is the answer 404.
var errUnknown = errors.New("unknown")

// Services are the two services that are asked.
type Services struct {
	identity, providers       string
	askIdentity, askProviders *http.Client
}

// New returns the two services at their addresses. An address that is empty is an error at each
// question, so that the alarm about earnings that wait names what is missing.
func New(identityURL, providersURL, serviceToken string) *Services {
	return &Services{
		identity:  strings.TrimRight(identityURL, "/"),
		providers: strings.TrimRight(providersURL, "/"),
		// identity-svc wants to know which workload asks (ADR 0004, section 8), providers-svc
		// takes the service token alone.
		askIdentity: &http.Client{Timeout: patience, Transport: svcauth.Transport(serviceToken,
			workload.Transport(nil, map[string]string{workload.IdentitySvc: identityURL}))},
		askProviders: &http.Client{Timeout: patience, Transport: svcauth.Transport(serviceToken, nil)},
	}
}

// FirstWorkspace returns the oldest workspace that a person owns, or uuid.Nil when he owns none.
func (s *Services) FirstWorkspace(ctx context.Context, owner uuid.UUID) (uuid.UUID, error) {
	if s.identity == "" {
		return uuid.Nil, errors.New("IDENTITY_SVC_URL is not set")
	}
	// Kept as it came, because "null", which is the answer "none", is not the same as a word that
	// is missing.
	var answer struct {
		WorkspaceID json.RawMessage `json:"workspace_id"`
	}
	if err := get(ctx, s.askIdentity, s.identity+"/internal/v1/users/"+owner.String()+"/workspace", &answer); err != nil {
		return uuid.Nil, fmt.Errorf("ask identity-svc for the workspace of an owner: %w", err)
	}
	if answer.WorkspaceID == nil {
		return uuid.Nil, errors.New("identity-svc did not say which workspace an owner has")
	}
	var workspace uuid.NullUUID
	if err := json.Unmarshal(answer.WorkspaceID, &workspace); err != nil {
		return uuid.Nil, fmt.Errorf("identity-svc named a workspace that is none: %w", err)
	}
	return workspace.UUID, nil
}

// Mailbox returns the fingerprint of the mailbox that a person signs in with, or "" for somebody who has none.
func (s *Services) Mailbox(ctx context.Context, person uuid.UUID) (string, error) {
	if s.identity == "" {
		return "", errors.New("IDENTITY_SVC_URL is not set")
	}
	var answer struct {
		Mailbox *string `json:"mailbox"`
	}
	if err := get(ctx, s.askIdentity, s.identity+"/internal/v1/users/"+person.String()+"/mailbox", &answer); err != nil {
		return "", fmt.Errorf("ask identity-svc for a mailbox: %w", err)
	}
	if answer.Mailbox == nil {
		return "", errors.New("identity-svc did not say which mailbox a person has")
	}
	return *answer.Mailbox, nil
}

// GoodMac says whether what a Mac earned goes into its owner's balance: all of it, or what it had begun to earn by a
// time, or with the zero time nothing.
func (s *Services) GoodMac(ctx context.Context, mac uuid.UUID) (all bool, until time.Time, err error) {
	if s.providers == "" {
		return false, until, errors.New("PROVIDERS_SVC_URL is not set")
	}
	var answer struct {
		Earns *bool `json:"earns"`
		// EarnedUntil: the program that was on it until then was in order, and the one since then nobody has looked at.
		EarnedUntil time.Time `json:"earned_until"`
	}
	err = get(ctx, s.askProviders, s.providers+"/internal/v1/providers/"+mac.String()+"/build-trust", &answer)
	switch {
	case errors.Is(err, errUnknown):
		return false, until, nil
	case err != nil:
		return false, until, fmt.Errorf("ask providers-svc for a Mac: %w", err)
	case answer.Earns == nil:
		return false, until, errors.New("providers-svc did not say whether a Mac earns: it is older than billing-svc")
	case *answer.Earns:
		return true, until, nil
	}
	return false, answer.EarnedUntil, nil
}

func get(ctx context.Context, client *http.Client, address string, answer any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
		return json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(answer)
	case http.StatusNotFound:
		return errUnknown
	}
	return fmt.Errorf("the answer was %s", resp.Status)
}
