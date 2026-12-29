// Package mint makes an API key for a person who has said yes to it on the website: billing-svc has the key,
// and identity-svc knows who made it, so that it ends when this person leaves the team.
package mint

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"

	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1/billingv1connect"
	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// ErrMayNot says that the person may make no key for this workspace any more.
var ErrMayNot = errors.New("mint: this person may make no key for this workspace")

// ErrMaybe says that there may be a key all the same. Nobody has its text; whoever asks again would leave one more.
var ErrMaybe = errors.New("mint: there may be a key of which nobody has the text")

// Making and ending a key have this long each. A caller who hangs up in the middle changes nothing: a key that
// is half made would be left in the list of the workspace.
const within = 8 * time.Second

// Maker makes keys.
type Maker struct {
	keys     billingv1connect.ApiKeyServiceClient
	identity string
	client   *http.Client
	logger   *slog.Logger
}

// New needs the addresses of billing-svc and identity-svc, and the token that the services share.
func New(billingURL, identityURL, serviceToken string, logger *slog.Logger) (*Maker, error) {
	if billingURL == "" || identityURL == "" || serviceToken == "" {
		return nil, errors.New("mint: BILLING_SVC_URL, IDENTITY_SVC_URL and " + svcauth.EnvVar + " are needed to make keys")
	}
	client := &http.Client{Transport: svcauth.Transport(serviceToken,
		workload.Transport(nil, map[string]string{workload.BillingSvc: billingURL, workload.IdentitySvc: identityURL}))}
	return &Maker{
		keys:     billingv1connect.NewApiKeyServiceClient(client, billingURL),
		identity: strings.TrimRight(identityURL, "/"), client: client, logger: logger,
	}, nil
}

// Mint makes a key that is good for scope alone, and returns its text. Nobody can read it again. A key that could
// not be made whole ends at once.
func (m *Maker) Mint(ctx context.Context, workspaceID, userID, name, scope string) (key string, err error) {
	if scope == "" || workspaceID == "" || userID == "" {
		return "", errors.New("mint: a key needs a scope, a workspace and its maker")
	}
	ctx = context.WithoutCancel(ctx)
	making, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	made, err := m.keys.CreateApiKey(making, connect.NewRequest(&billingv1.CreateApiKeyRequest{
		WorkspaceId: &commonv1.UUID{Value: workspaceID}, UserId: &commonv1.UUID{Value: userID}, Label: name, Scope: scope,
	}))
	if err != nil {
		err = fmt.Errorf("mint: billing-svc makes no key: %w", err)
		if !never(err) {
			err = errors.Join(ErrMaybe, err)
		}
		return "", err
	}
	id := made.Msg.GetApiKey().GetId()
	switch {
	case made.Msg.GetApiKey().GetScope() != scope: // a billing-svc from before scopes: good for everything
		err = errors.New("mint: billing-svc made a key for something else")
	case made.Msg.GetPlaintextKey() == "":
		err = errors.New("mint: billing-svc made a key without its text")
	default:
		err = m.note(making, id.GetValue(), workspaceID, userID)
	}
	if err != nil {
		if !m.end(ctx, id) {
			err = errors.Join(ErrMaybe, err)
		}
		return "", err
	}
	return made.Msg.GetPlaintextKey(), nil
}

// never says that billing-svc has made no key for sure: it has refused the question, or nobody has reached it. After
// any other error it may have made one: only its answer is lost, or it had a fault when the key was written down.
func never(err error) bool {
	if op, ok := errors.AsType[*net.OpError](err); ok && op.Op == "dial" {
		return true
	}
	switch connect.CodeOf(err) {
	case connect.CodeInvalidArgument, connect.CodeUnauthenticated, connect.CodePermissionDenied, connect.CodeFailedPrecondition:
		return connect.IsWireError(err)
	}
	return false
}

// note tells identity-svc who has made the key.
func (m *Maker) note(ctx context.Context, id, workspaceID, userID string) error {
	body, err := json.Marshal(map[string]string{"id": id, "workspace_id": workspaceID, "maker": userID})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.identity+"/internal/v1/keys", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.client.Do(req)
	if err != nil {
		return fmt.Errorf("mint: identity-svc does not take who made a key: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusNoContent:
		return nil
	case http.StatusForbidden:
		return ErrMayNot
	}
	return fmt.Errorf("mint: identity-svc does not take who made a key: status %d", resp.StatusCode)
}

// end says whether the key has ended.
func (m *Maker) end(ctx context.Context, id *commonv1.UUID) bool {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	if _, err := m.keys.RevokeApiKey(ctx, connect.NewRequest(&billingv1.RevokeApiKeyRequest{Id: id})); err != nil {
		m.logger.ErrorContext(ctx, "a key that nobody has seen did not end", slog.String("key_id", id.GetValue()), slog.Any("error", err))
		return false
	}
	return true
}
