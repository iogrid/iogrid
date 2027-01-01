package handlers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1/providersv1connect"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/geoip"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	"github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// errSetUpAgain ends the stream of the program from before.
var errSetUpAgain = connect.NewError(connect.CodeUnauthenticated, errors.New("this machine was set up again, and has another key since"))

// SchedulingHandler implements the SchedulingService gRPC.
type SchedulingHandler struct {
	providersv1connect.UnimplementedSchedulingServiceHandler
	Store store.Store
	// GeoIP resolves the observed source IP of a heartbeat stream into
	// country/region for the providers row. NEVER nil at runtime — main
	// wires either the .mmdb-backed reader or geoip.NoopLookuper. Same
	// fail-soft policy as RegistrationHandler.
	GeoIP geoip.Lookuper
	Log   *slog.Logger

	// liveStates is the most-recent SchedulerState reported by each daemon
	// via StreamHeartbeats. GetCurrentState reads from this map.
	stateMu    sync.RWMutex
	liveStates map[string]liveState
}

// saysPaused reports whether a program says that its owner has paused the computer. A pause at the
// computer itself has no value of its own (see every_pause_has_its_own_value in daemon/crates/transport).
// The one of the website hides that one while both hold, so it counts too until the next heartbeat.
func saysPaused(s providersv1.SchedulerState) bool {
	return s == providersv1.SchedulerState_SCHEDULER_STATE_UNSPECIFIED || s == providersv1.SchedulerState_SCHEDULER_STATE_PAUSED_OPERATIONS
}

type liveState struct {
	State providersv1.SchedulerState
	Usage *providersv1.CurrentUsageSnapshot
	Seq   uint64
	At    time.Time
	// LastGeoLookupAt throttles the per-stream geoip refresh. #359 wants
	// the country/region columns to repopulate when a provider's egress
	// shifts (ISP renumber, laptop on a new wifi), but doing a maxmind
	// lookup + UPDATE on every 5-second heartbeat is wasteful. Refresh
	// once per heartbeatGeoRefreshInterval per provider, and when the
	// provider comes from another address than before.
	LastGeoLookupAt time.Time
	Address         string
}

// heartbeatGeoRefreshInterval is how often we re-run the geoip lookup
// on the heartbeat path. 24h matches the cadence the issue describes
// ("CGN may shift"); shorter cadences add write pressure without
// improving the operator-visible signal.
const heartbeatGeoRefreshInterval = 24 * time.Hour

// NewSchedulingHandler wires the store dependency. GeoIP may be nil —
// we substitute geoip.NoopLookuper so the hot path never has to
// nil-check.
func NewSchedulingHandler(s store.Store, g geoip.Lookuper, log *slog.Logger) *SchedulingHandler {
	if log == nil {
		log = slog.Default()
	}
	if g == nil {
		g = geoip.NoopLookuper{}
	}
	return &SchedulingHandler{Store: s, GeoIP: g, Log: log, liveStates: make(map[string]liveState)}
}

func (h *SchedulingHandler) GetSchedulingConfig(
	ctx context.Context,
	req *connect.Request[providersv1.GetSchedulingConfigRequest],
) (*connect.Response[providersv1.GetSchedulingConfigResponse], error) {
	id := uuidString(req.Msg.GetProviderId())
	if id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("provider_id required"))
	}
	cfg, err := h.Store.GetSchedulingConfig(ctx, id)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&providersv1.GetSchedulingConfigResponse{Config: schedulingConfigToProto(cfg)}), nil
}

// UpdateSchedulingConfig replaces the desired-state for one provider. The
// proto contract says "full replacement", so we validate the whole config
// before writing.
func (h *SchedulingHandler) UpdateSchedulingConfig(
	ctx context.Context,
	req *connect.Request[providersv1.UpdateSchedulingConfigRequest],
) (*connect.Response[providersv1.UpdateSchedulingConfigResponse], error) {
	in := req.Msg.GetConfig()
	if in == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("config required"))
	}
	id := uuidString(in.GetProviderId())
	if id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("config.provider_id required"))
	}
	cfg, err := schedulingConfigFromProto(in)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	if err := validateConfig(cfg); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	saved, err := h.Store.UpdateSchedulingConfig(ctx, cfg)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return connect.NewResponse(&providersv1.UpdateSchedulingConfigResponse{Config: schedulingConfigToProto(saved)}), nil
}

// GetCurrentState reads the most recent state observed via StreamHeartbeats.
// If no daemon has ever connected, we report ACTIVE — the provider just
// hasn't checked in yet.
func (h *SchedulingHandler) GetCurrentState(
	ctx context.Context,
	req *connect.Request[providersv1.GetCurrentStateRequest],
) (*connect.Response[providersv1.GetCurrentStateResponse], error) {
	id := uuidString(req.Msg.GetProviderId())
	if id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("provider_id required"))
	}
	h.stateMu.RLock()
	ls, ok := h.liveStates[id]
	h.stateMu.RUnlock()
	if !ok {
		return connect.NewResponse(&providersv1.GetCurrentStateResponse{
			State: providersv1.SchedulerState_SCHEDULER_STATE_ACTIVE,
		}), nil
	}
	return connect.NewResponse(&providersv1.GetCurrentStateResponse{
		State: ls.State,
		Usage: ls.Usage,
	}), nil
}

// StreamHeartbeats is the bidi stream a daemon holds open. Each Heartbeat
// from the daemon updates our liveStates map; the ack flows the other
// direction with the latest config-change flag.
func (h *SchedulingHandler) StreamHeartbeats(
	ctx context.Context,
	stream *connect.BidiStream[providersv1.Heartbeat, providersv1.HeartbeatAck],
) error {
	// Extract the observed source IP from the stream's request header
	// once at stream-open and reuse it for every frame — the IP is
	// pinned for the lifetime of the TCP connection (Traefik does not
	// rebalance mid-stream). Used by the #359 geoip refresh path
	// below.
	//
	// #381: without X-Forwarded-For it is the peer, the in-cluster Traefik
	// pod (RFC1918, so the GeoIP lookup will skip it).
	hdr := stream.RequestHeader()
	peerAddr := stream.Peer().Addr
	clientIP := server.ClientIP(hdr, peerAddr)
	// One-shot log per stream (not per heartbeat — bidi streams live
	// for minutes-to-hours, so this is a single line per provider
	// reconnect). Captures X-Forwarded-For as it came and the peer
	// addr so a future "geo cell still NULL after roll" symptom
	// is one `kubectl logs | grep heartbeat: stream opened` away from
	// diagnosis instead of a multi-hop wire trace. The peer.Addr
	// being RFC1918 (in-cluster) when XFF is missing is the canonical
	// signal that the Traefik entrypoint's forwardedHeaders config
	// is incomplete (#381 root cause).
	h.Log.Info("heartbeat: stream opened",
		slog.String("client_ip", clientIP),
		slog.String("peer_addr", peerAddr),
		slog.String("xff", hdr.Get("X-Forwarded-For")),
	)
	var hears store.Hears
	// The key of the program at the other end. The credential was checked when the stream was opened, and a stream
	// lives for hours: when the machine is set up again, the one of the program from before ends here.
	var key []byte
	for {
		hb, err := stream.Receive()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		id := uuidString(hb.GetProviderId())
		if id == "" {
			return connect.NewError(connect.CodeInvalidArgument, errors.New("provider_id required"))
		}
		// A daemon speaks only for the provider it authenticated as
		// (server.MountGuarded puts that id on the context).
		if own, ok := providerauth.Provider(ctx); ok && own != id {
			return connect.NewError(connect.CodePermissionDenied, errors.New("not your provider"))
		}
		now := time.Now().UTC()
		h.stateMu.Lock()
		prev := h.liveStates[id]
		next := liveState{
			State:           hb.GetState(),
			Usage:           hb.GetUsage(),
			Seq:             hb.GetSequence(),
			At:              now,
			LastGeoLookupAt: prev.LastGeoLookupAt,
			Address:         clientIP,
		}
		// #359: rate-limit the geoip refresh to once per
		// heartbeatGeoRefreshInterval per provider. The very first
		// frame (Address empty) always triggers a refresh so a
		// provider that paired before the .mmdb was loaded gets its
		// country/region populated as soon as it first connects.
		shouldRefreshGeo := clientIP != "" &&
			(prev.Address != clientIP || now.Sub(prev.LastGeoLookupAt) >= heartbeatGeoRefreshInterval)
		if shouldRefreshGeo {
			next.LastGeoLookupAt = now
		}
		h.liveStates[id] = next
		h.stateMu.Unlock()

		// #311: bump providers.last_seen_at so /admin/providers + every
		// downstream "is this daemon alive?" check reflects reality. Was
		// missing — the row stayed frozen at registered_at, so paired
		// daemons looked offline forever even when the daemon was alive
		// and pushing heartbeats over the wire. Failure here is
		// non-fatal: the stream stays open and the next heartbeat (~5s)
		// retries.
		if key == nil {
			p, err := h.Store.GetProvider(ctx, id)
			if err == nil {
				key = p.PublicKey
				// Between the opening of the stream and its first beat the machine may have been set up again.
				_, guarded := providerauth.Provider(ctx)
				if guarded && providerauth.SignedBy(svcauth.Bearer(hdr), func(string) [][]byte { return [][]byte{key} }) != id {
					return errSetUpAgain
				}
			}
		}
		if is, err := h.Store.UpdateLastSeen(ctx, id, key, now, saysPaused(hb.GetState())); errors.Is(err, store.ErrNotFound) && key != nil {
			return errSetUpAgain
		} else if err != nil {
			h.Log.Warn("heartbeat: update last_seen_at failed",
				slog.String("provider_id", id),
				slog.String("error", err.Error()),
			)
		} else {
			hears = is // else the last answer stands: a fault here ends no pause
		}

		// #359: refresh the geo columns when the stream's observed IP
		// resolves cleanly and our throttle window has elapsed. Failure
		// is non-fatal: a stale geo cell is recoverable on the next 24h
		// tick.
		if shouldRefreshGeo {
			found, err := h.GeoIP.Lookup(clientIP)
			res := &found
			switch {
			case err == nil:
			case errors.Is(err, geoip.ErrNotFound), errors.Is(err, geoip.ErrUnavailable):
				res = nil // soft miss: the address alone, which the alerter compares
			default:
				res = nil
				h.Log.Warn("heartbeat: geoip lookup failed",
					slog.String("provider_id", id),
					slog.String("public_ip", clientIP),
					slog.String("error", err.Error()),
				)
			}
			if err := h.applyHeartbeatGeo(ctx, id, clientIP, res); err != nil {
				h.Log.Warn("heartbeat: apply geo failed",
					slog.String("provider_id", id),
					slog.String("error", err.Error()),
				)
			}
		}

		// Emit an audit event on state transitions so the transparency
		// feed reflects "scheduler paused because bandwidth cap reached".
		if prev.State != hb.GetState() {
			_ = h.Store.AppendAuditEvent(ctx, store.AuditEvent{
				ProviderID: id,
				Kind:       "EVENT_KIND_SCHEDULER_TRANSITION",
				Metadata: map[string]string{
					"from": prev.State.String(),
					"to":   hb.GetState().String(),
				},
			})
		}

		if err := stream.Send(&providersv1.HeartbeatAck{OperationsPause: hears.Paused, PausedByOwner: hears.ByOwner}); err != nil {
			return err
		}
	}
}

// applyHeartbeatGeo refreshes the provider row's address, and its geo
// columns from a fresh geoip.Lookup result (nil = there is none). Skips
// the UPDATE entirely when nothing changed so we don't churn writes on a
// stable IP. Returns the underlying store error verbatim so the caller
// can decide whether to log; never wraps in a Connect code (this is a
// side-channel refresh, not on the request path).
func (h *SchedulingHandler) applyHeartbeatGeo(ctx context.Context, providerID, ip string, res *geoip.Result) error {
	set := func(p *store.Provider) { setAddress(&p.NetworkInfo, ip, res) }
	p, err := h.Store.GetProvider(ctx, providerID)
	if err != nil {
		return err
	}
	was := p.NetworkInfo
	if set(p); p.NetworkInfo == was {
		return nil
	}
	if p, err = h.Store.UpdateProvider(ctx, providerID, p.PublicKey, set); err != nil {
		return err
	}
	h.Log.Info("heartbeat: geo refreshed",
		slog.String("provider_id", providerID),
		slog.String("public_ip", ip),
		slog.String("country_code", p.NetworkInfo.CountryCode),
		slog.String("region_slug", p.NetworkInfo.RegionSlug),
	)
	return nil
}

// setAddress writes down where a computer is. Without a result its place stays as recorded. The network does not stay
// when the address is another one: a laptop that leaves a data center is not in it any more.
func setAddress(n *store.NetworkInfo, ip string, res *geoip.Result) {
	if n.PublicIP != ip {
		n.PublicIP, n.ASN = ip, 0
	}
	if res == nil {
		return
	}
	n.CountryCode, n.RegionName, n.RegionSlug = res.CountryCode, res.RegionName, res.RegionSlug
	if res.ASN != 0 {
		n.ASN = res.ASN
	}
}

// --- conversion + validation -----------------------------------------------

func schedulingConfigFromProto(in *providersv1.SchedulingConfig) (*store.SchedulingConfig, error) {
	out := &store.SchedulingConfig{
		ProviderID:      uuidString(in.GetProviderId()),
		UpdatedByUserID: uuidString(in.GetUpdatedByUserId()),
	}
	if caps := in.GetCaps(); caps != nil {
		out.BandwidthCapGB = caps.GetBandwidthCapGbPerMonth()
		out.CPUCapPct = caps.GetCpuCapPercent()
		out.MemoryCapPct = caps.GetMemoryCapPercent()
		out.GPUCapWhenIdlePct = caps.GetGpuCapPercentWhenIdle()
		out.GPUCapWhenActivePct = caps.GetGpuCapPercentWhenActive()
	}
	if cal := in.GetCalendar(); cal != nil {
		for _, w := range cal.GetWindows() {
			out.CalendarWindows = append(out.CalendarWindows, store.CalendarWindow{
				DaysOfWeek: append([]uint32(nil), w.GetDaysOfWeek()...),
				StartLocal: w.GetStartLocalTime(),
				EndLocal:   w.GetEndLocalTime(),
				Timezone:   w.GetTimezone(),
			})
		}
	}
	if idle := in.GetIdle(); idle != nil {
		out.IdleEnabled = idle.GetEnabled()
		out.IdleThresholdSecs = idle.GetIdleThresholdSeconds()
	}
	if cat := in.GetCategoryOptIn(); cat != nil {
		out.AllowedCategories = append([]string(nil), cat.GetAllowedCategories()...)
		out.DisallowedCategories = append([]string(nil), cat.GetDisallowedCategories()...)
	}
	if dp := in.GetDestinationPolicy(); dp != nil {
		out.DestinationBlocklist = append([]string(nil), dp.GetDestinationBlocklist()...)
		out.PerCustomerMinutesCap = dp.GetPerCustomerMinutesCap()
	}
	return out, nil
}

func schedulingConfigToProto(c *store.SchedulingConfig) *providersv1.SchedulingConfig {
	out := &providersv1.SchedulingConfig{
		ProviderId: &commonv1.UUID{Value: c.ProviderID},
		Caps: &providersv1.ResourceCaps{
			BandwidthCapGbPerMonth:    c.BandwidthCapGB,
			CpuCapPercent:             c.CPUCapPct,
			MemoryCapPercent:          c.MemoryCapPct,
			GpuCapPercentWhenIdle:     c.GPUCapWhenIdlePct,
			GpuCapPercentWhenActive:   c.GPUCapWhenActivePct,
		},
		Idle: &providersv1.IdleDetection{
			Enabled:              c.IdleEnabled,
			IdleThresholdSeconds: c.IdleThresholdSecs,
		},
		CategoryOptIn: &providersv1.CategoryOptIn{
			AllowedCategories:    append([]string(nil), c.AllowedCategories...),
			DisallowedCategories: append([]string(nil), c.DisallowedCategories...),
		},
		DestinationPolicy: &providersv1.DestinationPolicy{
			DestinationBlocklist:  append([]string(nil), c.DestinationBlocklist...),
			PerCustomerMinutesCap: c.PerCustomerMinutesCap,
		},
		UpdatedAt: timestamppb.New(c.UpdatedAt),
	}
	if c.UpdatedByUserID != "" {
		out.UpdatedByUserId = &commonv1.UUID{Value: c.UpdatedByUserID}
	}
	cal := &providersv1.CalendarSchedule{}
	for _, w := range c.CalendarWindows {
		cal.Windows = append(cal.Windows, &providersv1.CalendarWindow{
			DaysOfWeek:     append([]uint32(nil), w.DaysOfWeek...),
			StartLocalTime: w.StartLocal,
			EndLocalTime:   w.EndLocal,
			Timezone:       w.Timezone,
		})
	}
	out.Calendar = cal
	return out
}

// validateConfig enforces the documented bounds from docs/TECH.md. Calls
// out the field name in the error so the UI can highlight it.
func validateConfig(c *store.SchedulingConfig) error {
	if c.BandwidthCapGB > 100000 {
		return errors.New("bandwidth_cap_gb_per_month exceeds 100 TB sanity ceiling")
	}
	if c.CPUCapPct > 100 {
		return fmt.Errorf("cpu_cap_percent %d > 100", c.CPUCapPct)
	}
	if c.MemoryCapPct > 100 {
		return fmt.Errorf("memory_cap_percent %d > 100", c.MemoryCapPct)
	}
	if c.GPUCapWhenIdlePct > 100 {
		return fmt.Errorf("gpu_cap_percent_when_idle %d > 100", c.GPUCapWhenIdlePct)
	}
	if c.GPUCapWhenActivePct > 100 {
		return fmt.Errorf("gpu_cap_percent_when_active %d > 100", c.GPUCapWhenActivePct)
	}
	if c.IdleThresholdSecs > 24*60*60 {
		return errors.New("idle_threshold_seconds must be ≤ 86400 (1 day)")
	}
	for i, w := range c.CalendarWindows {
		if err := validateTimeHHMM(w.StartLocal); err != nil {
			return fmt.Errorf("windows[%d].start_local_time: %w", i, err)
		}
		if err := validateTimeHHMM(w.EndLocal); err != nil {
			return fmt.Errorf("windows[%d].end_local_time: %w", i, err)
		}
		for _, d := range w.DaysOfWeek {
			if d < 1 || d > 7 {
				return fmt.Errorf("windows[%d].days_of_week=%d must be 1..7 (Mon..Sun)", i, d)
			}
		}
		if w.Timezone == "" {
			return fmt.Errorf("windows[%d].timezone required", i)
		}
		if _, err := time.LoadLocation(w.Timezone); err != nil {
			// Without err: for "America" it is about a folder of this machine, and that would be a fault of ours.
			return fmt.Errorf("windows[%d].timezone: %q is not a time zone", i, w.Timezone)
		}
	}
	return nil
}

func validateTimeHHMM(s string) error {
	parts := strings.Split(s, ":")
	if len(parts) != 2 {
		return fmt.Errorf("time %q not HH:MM", s)
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil || h < 0 || h > 23 {
		return fmt.Errorf("hour out of range in %q", s)
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil || m < 0 || m > 59 {
		return fmt.Errorf("minute out of range in %q", s)
	}
	return nil
}
