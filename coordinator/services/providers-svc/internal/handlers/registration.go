package handlers

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1/providersv1connect"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/ca"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/geoip"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/server"
)

// RegistrationHandler implements the ProviderRegistrationService gRPC.
type RegistrationHandler struct {
	providersv1connect.UnimplementedProviderRegistrationServiceHandler
	Store store.Store
	CA    *ca.CA
	// GeoIP resolves the observed source IP into country/region for the
	// providers row. NEVER nil at runtime — main wires either the .mmdb-
	// backed reader or a NoopLookuper (see #359). The handler treats a
	// noop / miss as "leave geo columns alone" and proceeds; pairing
	// must succeed even when the database is missing.
	GeoIP geoip.Lookuper
	Log   *slog.Logger
}

// NewRegistrationHandler wires the dependencies. CA must be non-nil; the
// store may be the in-memory or pg-backed implementation. GeoIP may be
// nil — in that case we substitute geoip.NoopLookuper so the handler
// never has to nil-check on the hot path.
func NewRegistrationHandler(s store.Store, c *ca.CA, g geoip.Lookuper, log *slog.Logger) *RegistrationHandler {
	if log == nil {
		log = slog.Default()
	}
	if g == nil {
		g = geoip.NoopLookuper{}
	}
	return &RegistrationHandler{Store: s, CA: c, GeoIP: g, Log: log}
}

// defaultPairingTTL is the issuance TTL applied when the caller passes
// ttl_seconds=0. Matches the value documented on the proto field.
const defaultPairingTTL = 10 * time.Minute

// MaxPairingTTL caps how long any single token may live, regardless of
// what the caller requested. One hour is enough for slow human-driven
// install flows but short enough that a leaked token is bounded.
const MaxPairingTTL = time.Hour

// MaxOwnerLabel is in bytes. The label is a part of the token, and that of a command line.
const MaxOwnerLabel = 100

// IssuePairingToken mints a fresh, single-use pairing secret bound to a
// specific owner. The caller is expected to be gateway-bff, which has
// already verified that the authenticated principal equals owner_user_id
// before forwarding the request — providers-svc trusts that gate.
func (h *RegistrationHandler) IssuePairingToken(
	ctx context.Context,
	req *connect.Request[providersv1.IssuePairingTokenRequest],
) (*connect.Response[providersv1.IssuePairingTokenResponse], error) {
	owner := uuidString(req.Msg.GetOwnerUserId())
	if owner == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("owner_user_id required"))
	}
	ttl := time.Duration(req.Msg.GetTtlSeconds()) * time.Second
	if ttl <= 0 {
		ttl = defaultPairingTTL
	}
	if ttl > MaxPairingTTL {
		ttl = MaxPairingTTL
	}
	label := req.Msg.GetOwnerLabel()
	if len(label) > MaxOwnerLabel {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("owner_label is too long"))
	}
	tok, err := h.Store.IssuePairingToken(ctx, owner, label, ttl)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	h.Log.Info("pairing token issued",
		slog.String("owner_user_id", owner),
		slog.Duration("ttl", ttl),
	)
	expiresAt := time.Now().UTC().Add(ttl)
	return connect.NewResponse(&providersv1.IssuePairingTokenResponse{
		PairingToken: tok,
		PairingId:    store.PairingID(tok),
		ExpiresAt:    timestamppb.New(expiresAt),
	}), nil
}

// GetPairing says which machine used a pairing token and if its program has
// reported in since. The caller is gateway-bff, as for IssuePairingToken.
func (h *RegistrationHandler) GetPairing(
	ctx context.Context,
	req *connect.Request[providersv1.GetPairingRequest],
) (*connect.Response[providersv1.GetPairingResponse], error) {
	owner := uuidString(req.Msg.GetOwnerUserId())
	if owner == "" || req.Msg.GetPairingId() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("owner_user_id and pairing_id required"))
	}
	pt, err := h.Store.GetPairing(ctx, owner, req.Msg.GetPairingId())
	if err != nil {
		return nil, mapStoreErr(err)
	}
	out := &providersv1.GetPairingResponse{ExpiresAt: timestamppb.New(pt.ExpiresAt)}
	if pt.ConsumedBy != "" {
		p, err := h.Store.GetProvider(ctx, pt.ConsumedBy)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		out.Provider = providerToProto(p)
		// Pairing itself sets LastSeenAt to ConsumedAt.
		out.Online = p.LastSeenAt.After(*pt.ConsumedAt)
	}
	return connect.NewResponse(out), nil
}

// PairDaemon uses up a one-time pairing token, stores the machine for the
// token's owner, signs a daemon client certificate, and returns both the
// certificate and the CA bundle the daemon should pin. store.Pair says how a
// machine is recognised.
func (h *RegistrationHandler) PairDaemon(
	ctx context.Context,
	req *connect.Request[providersv1.PairDaemonRequest],
) (*connect.Response[providersv1.PairDaemonResponse], error) {
	return h.pairDaemon(ctx, req.Msg, server.ClientIP(req.Header(), req.Peer().Addr), "")
}

func (h *RegistrationHandler) pairDaemon(
	ctx context.Context,
	in *providersv1.PairDaemonRequest,
	clientIP string,
	hardware store.HardwareMark,
) (*connect.Response[providersv1.PairDaemonResponse], error) {
	if in.GetPairingToken() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("pairing_token required"))
	}
	if len(in.GetDaemonPublicKey()) == 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("daemon_public_key required"))
	}

	// A key that cannot be certified must not use up the token.
	if _, err := x509.ParsePKIXPublicKey(in.GetDaemonPublicKey()); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("daemon_public_key: %w", err))
	}

	netInfo := networkFromProto(in.GetNetworkInfo())
	// #359: country/region are SERVER-DERIVED from the observed source
	// IP — daemons may not supply their own. The lookup is best-effort:
	// any error or miss leaves the geo fields blank rather than blocking
	// pairing.
	if clientIP != "" {
		// Trust the OBSERVED IP over whatever the daemon put in the
		// proto — the daemon's self-reported public_ip is advisory and
		// can be wrong (the daemon may sit behind a different egress
		// than it thinks).
		netInfo.PublicIP = clientIP
		if res, err := h.GeoIP.Lookup(clientIP); err == nil {
			setAddress(&netInfo, clientIP, &res)
			h.Log.Debug("geoip lookup ok",
				slog.String("public_ip", clientIP),
				slog.String("country_code", res.CountryCode),
				slog.String("region_slug", res.RegionSlug),
			)
		} else if !errors.Is(err, geoip.ErrNotFound) && !errors.Is(err, geoip.ErrUnavailable) {
			// Real error (malformed input, db read failure) — log but
			// don't fail the pair: a missing geo cell is recoverable on
			// the next heartbeat.
			h.Log.Warn("geoip lookup failed",
				slog.String("public_ip", clientIP),
				slog.String("error", err.Error()),
			)
		}
	}
	p := &store.Provider{
		DisplayName: in.GetDisplayName(),
		HostInfo:    hostInfoFromProto(in.GetHostInfo()),
		NetworkInfo: netInfo,
		PublicKey:   append([]byte(nil), in.GetDaemonPublicKey()...),
		Hardware:    hardware,
	}
	if err := h.Store.Pair(ctx, in.GetPairingToken(), p); err != nil {
		if errors.Is(err, store.ErrBlocked) {
			h.Log.Warn("pairing refused: the machine is suspended or deactivated",
				slog.String("owner_user_id", p.OwnerUserID))
			return nil, errMachineBlocked
		}
		return nil, mapPairingErr(err)
	}

	leafPEM, err := h.CA.IssueDaemonCert(ca.IssueRequest{
		ProviderID:      p.ID,
		DaemonPublicKey: in.GetDaemonPublicKey(),
	})
	if err != nil {
		// The next token finds the same machine again by its key.
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	entry := map[string]string{"transition": "paired"}
	if p.OnlyKinds != nil {
		entry["only_kinds"] = strings.Join(p.OnlyKinds, ",")
	}
	_ = h.Store.AppendAuditEvent(ctx, store.AuditEvent{
		ProviderID: p.ID,
		Kind:       "EVENT_KIND_SCHEDULER_TRANSITION",
		Metadata:   entry,
	})
	h.Log.Info("daemon paired",
		slog.String("provider_id", p.ID),
		slog.String("owner_user_id", p.OwnerUserID),
	)

	return connect.NewResponse(&providersv1.PairDaemonResponse{
		Provider:          providerToProto(p),
		DaemonCertificate: leafPEM,
		ServerCaBundle:    h.CA.Bundle(),
	}), nil
}

var errMachineBlocked = connect.NewError(connect.CodeFailedPrecondition,
	errors.New("this machine was suspended or deactivated by iogrid and cannot be paired again"))

// checkAccount says what speaks against a pairing: the token, a machine that
// is blocked, or one that is in another account while nobody asked for that
// change. providerID is what the machine calls itself; it counts only with the
// machine's own key. The answer names no account: a code does not entitle
// anybody to learn who has the machine.
func (h *RegistrationHandler) checkAccount(ctx context.Context, token string, publicKey []byte, providerID string, mark store.HardwareMark, change bool) error {
	owner, err := h.Store.PairingOwner(ctx, token, publicKey)
	if err != nil {
		return mapPairingErr(err)
	}
	switch stopped, err := h.Store.StoppedComputer(ctx, owner, publicKey, mark); {
	case err != nil:
		return mapStoreErr(err)
	case stopped:
		return errMachineBlocked
	}
	if providerID == "" {
		return nil
	}
	p, err := h.Store.GetProvider(ctx, providerID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return mapStoreErr(err)
	}
	if !bytes.Equal(p.PublicKey, publicKey) {
		return nil
	}
	if p.Stopped() {
		return errMachineBlocked
	}
	if p.OwnerUserID != owner && !change && !p.Removed() {
		return connect.NewError(connect.CodeAlreadyExists,
			errors.New("this machine is in another iogrid account than this code"))
	}
	return nil
}

// mapPairingErr is mapStoreErr with words for the person at the machine.
func mapPairingErr(err error) error {
	if errors.Is(err, store.ErrTokenInvalid) {
		return connect.NewError(connect.CodePermissionDenied,
			errors.New("this code is wrong, was used by another machine or has expired"))
	}
	return mapStoreErr(err)
}

func (h *RegistrationHandler) UpdateHostInfo(
	ctx context.Context,
	req *connect.Request[providersv1.UpdateHostInfoRequest],
) (*connect.Response[providersv1.UpdateHostInfoResponse], error) {
	id := uuidString(req.Msg.GetProviderId())
	if id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("provider_id required"))
	}
	// #359: same server-side override on UpdateHostInfo so a daemon's
	// egress relocation (laptop moved to a new network) refreshes the
	// geo columns. Same fail-soft policy as PairDaemon.
	clientIP := server.ClientIP(req.Header(), req.Peer().Addr)
	var geo *geoip.Result
	if clientIP != "" {
		if res, err := h.GeoIP.Lookup(clientIP); err == nil {
			geo = &res
		} else if !errors.Is(err, geoip.ErrNotFound) && !errors.Is(err, geoip.ErrUnavailable) {
			h.Log.Warn("geoip lookup failed on UpdateHostInfo",
				slog.String("provider_id", id),
				slog.String("public_ip", clientIP),
				slog.String("error", err.Error()),
			)
		}
	}
	p, err := h.change(ctx, id, func(p *store.Provider) {
		if hi := req.Msg.GetHostInfo(); hi != nil {
			p.HostInfo = hostInfoFromProto(hi)
		}
		if n := req.Msg.GetNetworkInfo(); n != nil {
			was := p.NetworkInfo
			p.NetworkInfo = networkFromProto(n)
			p.NetworkInfo.PublicIP, p.NetworkInfo.ASN = was.PublicIP, was.ASN // seen by us, and not what it says
		}
		if clientIP != "" {
			setAddress(&p.NetworkInfo, clientIP, geo)
		}
		p.LastSeenAt = time.Now().UTC()
	})
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&providersv1.UpdateHostInfoResponse{Provider: providerToProto(p)}), nil
}

func (h *RegistrationHandler) UpdateCapabilityInventory(
	ctx context.Context,
	req *connect.Request[providersv1.UpdateCapabilityInventoryRequest],
) (*connect.Response[providersv1.UpdateCapabilityInventoryResponse], error) {
	id := uuidString(req.Msg.GetProviderId())
	if id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("provider_id required"))
	}
	p, err := h.report(ctx, id, capabilityFromProto(req.Msg.GetCapabilities()), func(*store.HostInfo) {})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&providersv1.UpdateCapabilityInventoryResponse{Provider: providerToProto(p)}), nil
}

// change is UpdateProvider for the program that has the machine now.
func (h *RegistrationHandler) change(ctx context.Context, id string, change func(*store.Provider)) (*store.Provider, error) {
	p, err := h.Store.GetProvider(ctx, id)
	if err != nil {
		return nil, err
	}
	return h.Store.UpdateProvider(ctx, id, p.PublicKey, change)
}

// report stores what a machine can do and changes with host what is known of the
// machine itself.
func (h *RegistrationHandler) report(ctx context.Context, id string, can store.Capability, host func(*store.HostInfo)) (*store.Provider, error) {
	p, err := h.change(ctx, id, func(p *store.Provider) {
		p.Capabilities = can
		host(&p.HostInfo)
		p.LastSeenAt = time.Now().UTC()
	})
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return p, nil
}

func (h *RegistrationHandler) GetProvider(
	ctx context.Context,
	req *connect.Request[providersv1.GetProviderRequest],
) (*connect.Response[providersv1.GetProviderResponse], error) {
	id := uuidString(req.Msg.GetProviderId())
	if id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("provider_id required"))
	}
	p, err := h.Store.GetProvider(ctx, id)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&providersv1.GetProviderResponse{Provider: providerToProto(p)}), nil
}

func (h *RegistrationHandler) ListProviders(
	ctx context.Context,
	req *connect.Request[providersv1.ListProvidersRequest],
) (*connect.Response[providersv1.ListProvidersResponse], error) {
	page := req.Msg.GetPage()
	opts := store.ListOptions{
		OwnerUserID: uuidString(req.Msg.GetOwnerUserId()),
		Status:      statusToStore(req.Msg.GetStatusFilter()),
	}
	opts.Removed = opts.OwnerUserID == "" // for the administrator
	if page != nil {
		opts.PageSize = int(page.GetPageSize())
		opts.PageToken = page.GetPageToken()
	}
	ps, next, err := h.Store.ListProviders(ctx, opts)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	out := &providersv1.ListProvidersResponse{
		Providers: make([]*providersv1.Provider, 0, len(ps)),
		Page:      &commonv1.PageResponse{NextPageToken: next},
	}
	for _, p := range ps {
		out.Providers = append(out.Providers, providerToProto(p))
	}
	return connect.NewResponse(out), nil
}

// SetPrimaryProvider promotes one owned provider to the per-owner
// primary slot. Closes the multi-daemon ownership ambiguity introduced
// by #305 — when a provider paired a second daemon,
// gateway-bff's "first ACTIVE" pick was undefined. See #325.
//
// Authorization model: providers-svc trusts gateway-bff to set
// owner_user_id to the authenticated principal. We re-validate inside
// the SQL UPDATE (WHERE id = $1 AND owner_user_id = $2) so a malicious
// or buggy intermediate cannot promote a row owned by someone else.
// Mismatch returns PERMISSION_DENIED (not NOT_FOUND) so the BFF can
// surface a clean 403 without leaking row existence.
func (h *RegistrationHandler) SetPrimaryProvider(
	ctx context.Context,
	req *connect.Request[providersv1.SetPrimaryProviderRequest],
) (*connect.Response[providersv1.SetPrimaryProviderResponse], error) {
	owner := uuidString(req.Msg.GetOwnerUserId())
	if owner == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("owner_user_id required"))
	}
	pid := uuidString(req.Msg.GetProviderId())
	if pid == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("provider_id required"))
	}
	prov, err := h.Store.SetPrimaryProvider(ctx, owner, pid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			// Caller doesn't own the requested id (or it doesn't exist).
			// Surface as PERMISSION_DENIED so non-owners can't probe.
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("caller does not own provider"))
		}
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	h.Log.Info("primary provider set",
		slog.String("owner_user_id", owner),
		slog.String("provider_id", pid),
	)
	return connect.NewResponse(&providersv1.SetPrimaryProviderResponse{
		Provider: providerToProto(prov),
	}), nil
}

func (h *RegistrationHandler) DeactivateProvider(
	ctx context.Context,
	req *connect.Request[providersv1.DeactivateProviderRequest],
) (*connect.Response[providersv1.DeactivateProviderResponse], error) {
	id := uuidString(req.Msg.GetProviderId())
	if id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("provider_id required"))
	}
	if err := h.Store.DeactivateProvider(ctx, id, req.Msg.GetReason()); err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&providersv1.DeactivateProviderResponse{}), nil
}

func mapStoreErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, err)
	case errors.Is(err, store.ErrTokenInvalid):
		return connect.NewError(connect.CodePermissionDenied, err)
	case errors.Is(err, store.ErrAlreadyExists):
		return connect.NewError(connect.CodeAlreadyExists, err)
	default:
		return connect.NewError(connect.CodeInternal, err)
	}
}
