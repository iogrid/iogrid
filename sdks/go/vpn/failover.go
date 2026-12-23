package vpn

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// FailoverResponse is what vpn-svc returns from TriggerFailover.
type FailoverResponse struct {
	Status        string             `json:"status"`
	SessionID     string             `json:"session_id"`
	OldProviderID string             `json:"old_provider_id"`
	NewProviderID string             `json:"new_provider_id"`
	ICECandidates []ICECandidate     `json:"ice_candidates"`
}

// FailoverDetector watches the active tunnel for liveness and, if the
// provider becomes unreachable, asks the Coordinator for an alternate
// provider in the same region and re-establishes the tunnel.
//
// "Unreachable" = N consecutive WireGuard keepalive failures (or no
// inbound bytes for HealthTimeout). Default: 3 strikes over 6s.
type FailoverDetector struct {
	HealthInterval time.Duration
	HealthTimeout  time.Duration
	StrikesNeeded  int

	client          *BastionClient
	strikes         int
	lastByteCount   uint64
	switchedAt      time.Time     // last failover; zero before the first one
	bindTimeout     time.Duration // how long the new provider may take to bind
	bindPoll        time.Duration
	stopCh          chan struct{}
	stoppedCh       chan struct{}
}

// NewFailoverDetector wires a failover detector against an active
// BastionClient. The client must already have a tunnel established
// (Connect() succeeded) before calling Start().
func NewFailoverDetector(client *BastionClient) *FailoverDetector {
	return &FailoverDetector{
		HealthInterval: 2 * time.Second,
		HealthTimeout:  6 * time.Second,
		StrikesNeeded:  3,
		client:         client,
		bindTimeout:    15 * time.Second, // three polls of the provider daemon
		bindPoll:       500 * time.Millisecond,
		stopCh:         make(chan struct{}),
		stoppedCh:      make(chan struct{}),
	}
}

// Start begins the failover detection loop. Non-blocking.
func (f *FailoverDetector) Start(ctx context.Context) {
	go f.loop(ctx)
}

// Stop terminates the detection loop and waits for it to finish.
func (f *FailoverDetector) Stop() {
	close(f.stopCh)
	<-f.stoppedCh
}

func (f *FailoverDetector) loop(ctx context.Context) {
	defer close(f.stoppedCh)
	ticker := time.NewTicker(f.HealthInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-f.stopCh:
			return
		case <-ticker.C:
			if f.detectUnreachable() {
				f.strikes++
				fmt.Printf("[FAILOVER] provider unreachable, strike %d/%d\n", f.strikes, f.StrikesNeeded)
				if f.strikes >= f.StrikesNeeded {
					if err := f.triggerFailover(ctx, "endpoint_unreachable"); err != nil {
						fmt.Printf("[FAILOVER] trigger failed: %v — will retry next tick\n", err)
					} else {
						f.strikes = 0
					}
				}
			} else {
				f.strikes = 0
			}
		}
	}
}

// detectUnreachable returns true if the WireGuard tunnel appears dead.
// Reads the peer's RxBytes via TunnelManager.PeerStats — if RxBytes
// hasn't increased since the last check (i.e., no inbound traffic
// from the provider), the tunnel is suspect. After StrikesNeeded
// consecutive unhealthy checks the loop triggers failover.
//
// Returns false (healthy) when PeerStats returns ErrNotImplemented —
// the platform doesn't support live counters so we trust the SDK's
// time-based fallback and roaming detection instead.
func (f *FailoverDetector) detectUnreachable() bool {
	if f.client == nil || f.client.tunnelMgr == nil || f.client.ifName == "" || f.client.providerWgPubKey == "" {
		return false
	}
	stats, err := f.client.tunnelMgr.PeerStats(context.Background(), f.client.ifName, f.client.providerWgPubKey)
	if err != nil {
		return false
	}
	if stats.RxBytes > f.lastByteCount {
		f.lastByteCount = stats.RxBytes
		return false
	}
	// Brand-new tunnel that hasn't received its first packet yet — defer
	// judgment until we have a baseline rather than fire spurious failover.
	// After a failover only for HealthTimeout: nothing has shown yet that the
	// new provider is reachable, and if it is not we must move on from it.
	if f.lastByteCount == 0 && stats.RxBytes == 0 {
		return !f.switchedAt.IsZero() && time.Since(f.switchedAt) > f.HealthTimeout
	}
	return true
}

// triggerFailover calls vpn-svc to switch the session to an alternate
// provider and points the existing interface at it. It takes as long as that
// provider's daemon needs to bind the session, which it polls for every 5s.
func (f *FailoverDetector) triggerFailover(ctx context.Context, reason string) error {
	start := time.Now()
	fmt.Printf("[FAILOVER] triggering failover for session %s (reason: %s)\n", f.client.sessionID, reason)

	resp, err := f.client.callFailoverEndpoint(ctx, reason)
	if err != nil {
		return fmt.Errorf("call coordinator: %w", err)
	}

	fmt.Printf("[FAILOVER] coordinator picked alternate provider: %s\n", resp.NewProviderID)

	// Pick best candidate from alt provider's list
	mockCandidates := make([]*MockIceCandidate, 0, len(resp.ICECandidates))
	for _, c := range resp.ICECandidates {
		mockCandidates = append(mockCandidates, &MockIceCandidate{
			ConnectionAddress: stripCIDR(c.ConnectionAddress),
			ConnectionPort:    c.ConnectionPort,
			CandidateType:     c.CandidateType,
			LatencyMs:         c.LatencyMs,
		})
	}
	if len(mockCandidates) == 0 {
		return fmt.Errorf("alternate provider returned 0 candidates")
	}

	// Pick best candidate by RFC 8445 type preference (host > srflx >
	// prflx > relay) — same approach as Connect(). The STUN-probe check
	// removed per #554: WG endpoints don't speak STUN so the probe
	// always failed; if the picked candidate doesn't work, no bytes arrive
	// and detectUnreachable trips a re-failover after HealthTimeout.
	workingCandidate := mockCandidates[0]
	for _, cand := range mockCandidates {
		if candidatePriority(cand.CandidateType) > candidatePriority(workingCandidate.CandidateType) {
			workingCandidate = cand
		}
	}

	newKey, err := f.waitForProviderKey(ctx, resp.NewProviderID)
	if err != nil {
		return fmt.Errorf("get new provider key: %w", err)
	}

	// The new provider has a key of its own, so to WireGuard it is another
	// peer, not a new endpoint of the old one. Its AllowedIPs take the
	// traffic over from the old peer: a range belongs to one peer only.
	newEndpoint := fmt.Sprintf("%s:%d", workingCandidate.ConnectionAddress, workingCandidate.ConnectionPort)
	if err := f.client.tunnelMgr.AddPeer(ctx, f.client.ifName, WireGuardPeer{
		PublicKey:  newKey,
		AllowedIPs: []string{"0.0.0.0/0"},
		Endpoint:   newEndpoint,
	}); err != nil {
		return fmt.Errorf("add new provider as peer: %w", err)
	}
	f.client.providerEndpoint = newEndpoint
	f.client.providerWgPubKey = newKey
	f.client.providerID = resp.NewProviderID
	f.lastByteCount = 0 // byte counters are per peer
	f.switchedAt = time.Now()

	elapsed := time.Since(start)
	fmt.Printf("[FAILOVER] ✓ failover complete in %v\n", elapsed)
	return nil
}

// waitForProviderKey polls the session until providerID has bound it, and
// returns that provider's WireGuard public key. The failover response does not
// carry the key: vpn-svc clears the old one, and the new provider's daemon
// posts its own once it has added us as a peer. A vpn-svc that predates the
// clearing keeps returning the old key, which is therefore not accepted from
// another provider. It is accepted from its owner: a failover that found no
// alternative can lead back to the provider we already have as a peer.
func (f *FailoverDetector) waitForProviderKey(ctx context.Context, providerID string) (string, error) {
	deadline := time.Now().Add(f.bindTimeout)
	for {
		current, key, _, err := f.client.getProviderInfo(ctx, f.client.sessionID)
		if err == nil && current == providerID && key != "" &&
			(key != f.client.providerWgPubKey || providerID == f.client.providerID) {
			return key, nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("provider %s did not bind the session within %s (last request error: %v)", providerID, f.bindTimeout, err)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-f.stopCh:
			return "", fmt.Errorf("failover detector stopped")
		case <-time.After(f.bindPoll):
		}
	}
}

// callFailoverEndpoint posts to POST /v1/vpn/sessions/{id}/failover on vpn-svc.
func (c *BastionClient) callFailoverEndpoint(ctx context.Context, reason string) (*FailoverResponse, error) {
	body, _ := json.Marshal(map[string]string{"failure_reason": reason})
	req, err := http.NewRequestWithContext(ctx, "POST",
		c.coordinatorAddr+"/v1/vpn/sessions/"+c.sessionID+"/failover",
		bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, string(respBody))
	}

	var fr FailoverResponse
	if err := json.NewDecoder(resp.Body).Decode(&fr); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	return &fr, nil
}
