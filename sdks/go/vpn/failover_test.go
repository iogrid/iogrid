package vpn

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFailoverDetector_StartStop(t *testing.T) {
	// Build a client with a mock tunnel manager so we can Stop cleanly
	mock := NewMockTunnelManager()
	client := &BastionClient{
		tunnelMgr:  mock,
		iceChecker: NewICEChecker(1 * time.Second),
		httpClient: &http.Client{Timeout: 5 * time.Second},
	}
	d := NewFailoverDetector(client)
	d.HealthInterval = 50 * time.Millisecond

	d.Start(context.Background())
	time.Sleep(150 * time.Millisecond)

	done := make(chan struct{})
	go func() {
		d.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("Stop() did not return within 1s")
	}
}

func TestFailoverDetector_HTTPRoundtrip(t *testing.T) {
	// Coordinator responds with a synthetic alternate provider
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || !strings.HasSuffix(r.URL.Path, "/failover") {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "bad path", 400)
			return
		}
		// Verify request body
		var reqBody map[string]string
		_ = json.NewDecoder(r.Body).Decode(&reqBody)
		if reqBody["failure_reason"] == "" {
			t.Error("expected failure_reason in body")
		}

		resp := FailoverResponse{
			Status:        "failover_complete",
			SessionID:     "test-session",
			OldProviderID: "old-prov",
			NewProviderID: "new-prov",
			ICECandidates: []ICECandidate{
				{ConnectionAddress: "192.0.2.50", ConnectionPort: 51820, CandidateType: "srflx", LatencyMs: 40},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	client := &BastionClient{
		coordinatorAddr: server.URL,
		sessionID:       "test-session",
		httpClient:      &http.Client{Timeout: 5 * time.Second},
	}

	resp, err := client.callFailoverEndpoint(context.Background(), "endpoint_unreachable")
	if err != nil {
		t.Fatalf("callFailoverEndpoint: %v", err)
	}
	if resp.NewProviderID != "new-prov" {
		t.Errorf("NewProviderID = %q, want new-prov", resp.NewProviderID)
	}
	if len(resp.ICECandidates) != 1 {
		t.Errorf("expected 1 candidate, got %d", len(resp.ICECandidates))
	}
	if resp.ICECandidates[0].ConnectionAddress != "192.0.2.50" {
		t.Errorf("ConnectionAddress = %q, want 192.0.2.50", resp.ICECandidates[0].ConnectionAddress)
	}
}

// A provider behind a NAT publishes its LAN address as a host candidate and
// its public one as srflx. Only the second can be reached from elsewhere.
func TestFailover_PicksTheReachableCandidate(t *testing.T) {
	client, mock := clientOn(t, &failoverCoordinator{moves: []SessionSnapshot{{
		ProviderID: "b", ProviderWgPublicKey: "key-b",
		ICECandidates: []ICECandidate{
			{ConnectionAddress: "192.168.1.7/32", ConnectionPort: 51820, CandidateType: "host"},
			{ConnectionAddress: "203.0.113.9/32", ConnectionPort: 40001, CandidateType: "srflx"},
			{ConnectionAddress: "198.51.100.1/32", ConnectionPort: 3478, CandidateType: "relay"},
		},
	}}})
	if err := NewFailoverDetector(client).triggerFailover(context.Background(), "test"); err != nil {
		t.Fatal(err)
	}
	if got := mock.peers["wg-test0"]["key-b"].Endpoint; got != "203.0.113.9:40001" {
		t.Errorf("picked %s, want the srflx address", got)
	}
}

func TestCandidateScore_Order(t *testing.T) {
	order := []MockIceCandidate{
		{CandidateType: "host", ConnectionAddress: "203.0.113.9"},
		{CandidateType: "srflx", ConnectionAddress: "203.0.113.9"},
		{CandidateType: "prflx", ConnectionAddress: "203.0.113.9"},
		{CandidateType: "host", ConnectionAddress: "192.168.1.7"},
		{CandidateType: "relay", ConnectionAddress: "203.0.113.9"},
	}
	for i := 1; i < len(order); i++ {
		if a, b := order[i-1], order[i]; candidateScore(&a) <= candidateScore(&b) {
			t.Errorf("%s %s does not come before %s %s", a.CandidateType, a.ConnectionAddress, b.CandidateType, b.ConnectionAddress)
		}
	}
}

func TestFailoverDetector_HTTPError(t *testing.T) {
	// Coordinator returns 503 (no alternate available)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no alternate provider", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	client := &BastionClient{
		coordinatorAddr: server.URL,
		sessionID:       "test-session",
		httpClient:      &http.Client{Timeout: 5 * time.Second},
	}

	_, err := client.callFailoverEndpoint(context.Background(), "test")
	if err == nil {
		t.Fatal("expected error on 503 response, got nil")
	}
	if !strings.Contains(err.Error(), "503") {
		t.Errorf("expected error to mention status 503, got %v", err)
	}
}

func TestFailoverDetector_DetectsRxBytesStall(t *testing.T) {
	mock := NewMockTunnelManager()
	_, _ = mock.CreateInterface(context.Background(), "wg-test")
	_ = mock.AddPeer(context.Background(), "wg-test", WireGuardPeer{PublicKey: "test-pubkey"})
	mock.PeerStatsSeed = MockPeerStats{
		"wg-test/test-pubkey": {RxBytes: 10000},
	}
	client := &BastionClient{
		tunnelMgr:        mock,
		ifName:           "wg-test",
		providerWgPubKey: "test-pubkey",
	}
	d := NewFailoverDetector(client)
	d.lastByteCount = 10000 // baseline matches current → flat-line

	if !d.detectUnreachable() {
		t.Error("expected detectUnreachable=true when RxBytes flat-lined at 10000")
	}
}

func TestFailoverDetector_HealthyWhenRxBytesGrowing(t *testing.T) {
	mock := NewMockTunnelManager()
	_, _ = mock.CreateInterface(context.Background(), "wg-test")
	_ = mock.AddPeer(context.Background(), "wg-test", WireGuardPeer{PublicKey: "test-pubkey"})
	mock.PeerStatsSeed = MockPeerStats{
		"wg-test/test-pubkey": {RxBytes: 20000},
	}
	client := &BastionClient{
		tunnelMgr:        mock,
		ifName:           "wg-test",
		providerWgPubKey: "test-pubkey",
	}
	d := NewFailoverDetector(client)
	d.lastByteCount = 10000

	if d.detectUnreachable() {
		t.Error("healthy when RxBytes grew 10000 → 20000")
	}
	if d.lastByteCount != 20000 {
		t.Errorf("lastByteCount = %d, want 20000", d.lastByteCount)
	}
}

func TestFailoverDetector_FreshTunnelNoBaseline(t *testing.T) {
	mock := NewMockTunnelManager()
	_, _ = mock.CreateInterface(context.Background(), "wg-test")
	_ = mock.AddPeer(context.Background(), "wg-test", WireGuardPeer{PublicKey: "test-pubkey"})
	client := &BastionClient{
		tunnelMgr:        mock,
		ifName:           "wg-test",
		providerWgPubKey: "test-pubkey",
	}
	d := NewFailoverDetector(client)
	if d.detectUnreachable() {
		t.Error("fresh tunnel (0/0) must not be flagged on first poll")
	}
}

func TestFailoverDetector_StrikesAccumulate(t *testing.T) {
	// No tunnel context → detectUnreachable returns false (insufficient info),
	// so strikes should never accumulate.
	client := &BastionClient{tunnelMgr: NewMockTunnelManager()}
	d := NewFailoverDetector(client)
	d.HealthInterval = 30 * time.Millisecond
	d.StrikesNeeded = 1

	d.Start(context.Background())
	time.Sleep(200 * time.Millisecond)
	d.Stop()

	if d.strikes != 0 {
		t.Errorf("strikes = %d, want 0 (detectUnreachable is stub)", d.strikes)
	}
}
