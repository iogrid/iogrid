package vpn

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestE2E_RoamingDoesNotTriggerFailover ensures the two detectors
// don't interfere: a roaming event should re-pin the endpoint via
// SetEndpoint, NOT call the failover endpoint on vpn-svc.
func TestE2E_RoamingDoesNotTriggerFailover(t *testing.T) {
	var failoverCalled int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/failover") {
			atomic.AddInt32(&failoverCalled, 1)
			http.Error(w, "should not be called", 400)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()

	mock := NewMockTunnelManager()
	_, _ = mock.CreateInterface(context.Background(), "wg-test0")
	client := &BastionClient{
		coordinatorAddr:  server.URL,
		sessionID:        "test-session",
		ifName:           "wg-test0",
		providerEndpoint: "1.1.1.1:51820",
		providerWgPubKey: "test-pubkey",
		tunnelMgr:        mock,
		iceChecker:       NewICEChecker(500 * time.Millisecond),
		httpClient:       &http.Client{Timeout: 2 * time.Second},
	}

	var roamCallbacks int32
	rd := NewRoamingDetector("1.1.1.1:51820", 100*time.Millisecond, func(oldIP, newIP net.IP) error {
		atomic.AddInt32(&roamCallbacks, 1)
		return client.tunnelMgr.SetEndpoint(context.Background(), client.ifName, client.providerWgPubKey, client.providerEndpoint)
	})
	if err := rd.Start(context.Background()); err != nil {
		t.Fatalf("Start roaming: %v", err)
	}
	defer rd.Stop()

	// Force a roaming event by overwriting baseline
	rd.mu.Lock()
	rd.lastIP = net.ParseIP("192.0.2.99")
	rd.mu.Unlock()

	// Wait for poll tick
	time.Sleep(200 * time.Millisecond)

	if got := atomic.LoadInt32(&roamCallbacks); got != 1 {
		t.Errorf("expected 1 roam callback, got %d", got)
	}
	if got := atomic.LoadInt32(&failoverCalled); got != 0 {
		t.Errorf("roaming must not call /failover endpoint, but got %d calls", got)
	}
}

// TestE2E_FailoverDoesNotTriggerRoaming verifies the inverse: a
// triggered failover updates providerEndpoint, but the roaming
// detector treats it as the new baseline and doesn't double-fire.
func TestE2E_FailoverDoesNotTriggerRoaming(t *testing.T) {
	var sessionReads int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/sessions/test-session") {
			// The new provider's daemon binds on its next poll. Until then
			// vpn-svc has no key, or (an older one) still the old provider's.
			snapshots := []SessionSnapshot{
				{ProviderID: "new-prov", ProviderWgPublicKey: ""},
				{ProviderID: "new-prov", ProviderWgPublicKey: "test-pubkey"},
				{ProviderID: "new-prov", ProviderWgPublicKey: "new-prov-pubkey"},
			}
			n := min(int(atomic.AddInt32(&sessionReads, 1)), len(snapshots))
			_ = json.NewEncoder(w).Encode(snapshots[n-1])
			return
		}
		if strings.HasSuffix(r.URL.Path, "/failover") {
			resp := FailoverResponse{
				Status:        "failover_complete",
				SessionID:     "test-session",
				OldProviderID: "old-prov",
				NewProviderID: "new-prov",
				ICECandidates: []ICECandidate{
					// Postgres renders an inet column with its mask.
					{ConnectionAddress: "127.0.0.1/32", ConnectionPort: 50000, CandidateType: "host", LatencyMs: 5},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()

	mock := NewMockTunnelManager()
	_, _ = mock.CreateInterface(context.Background(), "wg-test0")
	// Pre-register the peer (Connect would do this in production)
	_ = mock.AddPeer(context.Background(), "wg-test0", WireGuardPeer{
		PublicKey:  "test-pubkey",
		AllowedIPs: []string{"0.0.0.0/0"},
		Endpoint:   "192.0.2.50:51820",
	})
	client := &BastionClient{
		coordinatorAddr:  server.URL,
		sessionID:        "test-session",
		ifName:           "wg-test0",
		providerEndpoint: "192.0.2.50:51820",
		providerWgPubKey: "test-pubkey",
		tunnelMgr:        mock,
		iceChecker:       NewICEChecker(300 * time.Millisecond),
		httpClient:       &http.Client{Timeout: 2 * time.Second},
	}

	// Start a UDP listener so the ICE check on the alt provider succeeds
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	conn, _ := net.ListenUDP("udp", &net.UDPAddr{Port: 50000})
	defer conn.Close()
	go func() {
		buf := make([]byte, 1500)
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}
			_ = conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			n, peer, err := conn.ReadFromUDP(buf)
			if err == nil {
				_, _ = conn.WriteToUDP(buf[:n], peer)
			}
		}
	}()

	fd := NewFailoverDetector(client)
	fd.bindPoll = 10 * time.Millisecond
	fd.lastByteCount = 10000 // what the old provider had sent
	if err := fd.triggerFailover(context.Background(), "test"); err != nil {
		t.Fatalf("triggerFailover: %v", err)
	}

	// After failover, providerEndpoint must reflect the new alt provider's address
	if client.providerEndpoint != "127.0.0.1:50000" {
		t.Errorf("after failover providerEndpoint = %q, expected 127.0.0.1:50000", client.providerEndpoint)
	}

	// The new provider answers only to its own key: it must be the peer that
	// carries the traffic, and the one later roaming and health checks use.
	if client.providerWgPubKey != "new-prov-pubkey" || client.providerID != "new-prov" {
		t.Errorf("after failover key = %q of provider %q, want the new provider's", client.providerWgPubKey, client.providerID)
	}
	peer := mock.peers["wg-test0"]["new-prov-pubkey"]
	if peer.Endpoint != client.providerEndpoint || len(peer.AllowedIPs) != 1 || peer.AllowedIPs[0] != "0.0.0.0/0" {
		t.Errorf("wg peer for the new provider = %+v", peer)
	}
	if got := mock.peers["wg-test0"]["test-pubkey"].Endpoint; got != "192.0.2.50:51820" {
		t.Errorf("the old provider's key was pointed at %s", got)
	}
	// Its counters start at zero; that is not a stalled tunnel.
	if fd.detectUnreachable() {
		t.Error("the new provider is reported unreachable right after the failover")
	}
}

// TestE2E_FailoverWithoutBindKeepsPeer: when the new provider never binds the
// session there is no key to use. The failover must fail, so that the detector
// tries again, and must not touch the tunnel.
func TestE2E_FailoverWithoutBindKeepsPeer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/failover") {
			_ = json.NewEncoder(w).Encode(FailoverResponse{
				NewProviderID: "new-prov",
				ICECandidates: []ICECandidate{{ConnectionAddress: "192.0.2.60", ConnectionPort: 51820, CandidateType: "host"}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(SessionSnapshot{ProviderID: "new-prov"})
	}))
	defer server.Close()

	mock := NewMockTunnelManager()
	_, _ = mock.CreateInterface(context.Background(), "wg-test0")
	client := &BastionClient{
		coordinatorAddr:  server.URL,
		sessionID:        "test-session",
		ifName:           "wg-test0",
		providerEndpoint: "192.0.2.50:51820",
		providerWgPubKey: "test-pubkey",
		tunnelMgr:        mock,
		httpClient:       &http.Client{Timeout: 2 * time.Second},
	}
	fd := NewFailoverDetector(client)
	fd.bindPoll, fd.bindTimeout = 5*time.Millisecond, 50*time.Millisecond
	if err := fd.triggerFailover(context.Background(), "test"); err == nil {
		t.Fatal("failover reported success without the new provider's key")
	}
	if client.providerWgPubKey != "test-pubkey" || client.providerEndpoint != "192.0.2.50:51820" || len(mock.peers["wg-test0"]) != 0 {
		t.Errorf("tunnel changed: key=%s endpoint=%s peers=%v", client.providerWgPubKey, client.providerEndpoint, mock.peers["wg-test0"])
	}
}

// failoverCoordinator is a vpn-svc whose n-th /failover moves the session to
// moves[min(n, len)-1]. GET /sessions/{id} then shows that provider with its
// key, which is empty when its daemon never binds.
type failoverCoordinator struct {
	mu    sync.Mutex
	moves []SessionSnapshot
	at    []time.Time // of each /failover
}

func (f *failoverCoordinator) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.HasSuffix(r.URL.Path, "/failover") {
		f.at = append(f.at, time.Now())
	}
	current := f.moves[min(max(len(f.at), 1), len(f.moves))-1]
	if r.Method == http.MethodGet {
		_ = json.NewEncoder(w).Encode(current)
		return
	}
	_ = json.NewEncoder(w).Encode(FailoverResponse{NewProviderID: current.ProviderID, ICECandidates: current.ICECandidates})
}

func (f *failoverCoordinator) failovers() []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Time(nil), f.at...)
}

// clientOn returns a client whose tunnel runs through provider "a".
func clientOn(t *testing.T, coordinator http.Handler) (*BastionClient, *MockTunnelManager) {
	t.Helper()
	server := httptest.NewServer(coordinator)
	t.Cleanup(server.Close)
	mock := NewMockTunnelManager()
	_, _ = mock.CreateInterface(context.Background(), "wg-test0")
	_ = mock.AddPeer(context.Background(), "wg-test0", WireGuardPeer{
		PublicKey: "key-a", AllowedIPs: []string{"0.0.0.0/0"}, Endpoint: "192.0.2.50:51820",
	})
	return &BastionClient{
		coordinatorAddr:  server.URL,
		sessionID:        "test-session",
		ifName:           "wg-test0",
		providerEndpoint: "192.0.2.50:51820",
		providerWgPubKey: "key-a",
		providerID:       "a",
		tunnelMgr:        mock,
		httpClient:       &http.Client{Timeout: 2 * time.Second},
	}, mock
}

func hostCandidate(addr string) []ICECandidate {
	return []ICECandidate{{ConnectionAddress: addr, ConnectionPort: 51820, CandidateType: "host"}}
}

// TestE2E_FailoverMovesOnFromSilentProvider: provider b binds the session but
// no packet of it ever arrives. The detector must give it HealthTimeout to
// answer, and then fail over again.
func TestE2E_FailoverMovesOnFromSilentProvider(t *testing.T) {
	coordinator := &failoverCoordinator{moves: []SessionSnapshot{
		{ProviderID: "b", ProviderWgPublicKey: "key-b", ICECandidates: hostCandidate("192.0.2.60")},
		{ProviderID: "c", ProviderWgPublicKey: "key-c", ICECandidates: hostCandidate("192.0.2.70")},
	}}
	client, mock := clientOn(t, coordinator)
	mock.PeerStatsSeed = MockPeerStats{"wg-test0/key-a": {RxBytes: 10000}} // stalled; b stays at 0

	fd := NewFailoverDetector(client)
	fd.HealthInterval, fd.HealthTimeout, fd.StrikesNeeded = 10*time.Millisecond, 200*time.Millisecond, 2
	fd.bindPoll = 5 * time.Millisecond
	fd.Start(context.Background())
	for deadline := time.Now().Add(5 * time.Second); len(coordinator.failovers()) < 2 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	fd.Stop()

	at := coordinator.failovers()
	if len(at) < 2 {
		t.Fatalf("%d failovers: the client stayed on a provider that never answered", len(at))
	}
	if waited := at[1].Sub(at[0]); waited < fd.HealthTimeout {
		t.Errorf("gave the new provider only %v to answer, want %v", waited, fd.HealthTimeout)
	}
}

// TestE2E_FailoverBackToTheSameProvider: b crashed and never binds, and by the
// next attempt a is back under another address. Its key is the one the client
// already has, which is right this time.
func TestE2E_FailoverBackToTheSameProvider(t *testing.T) {
	client, mock := clientOn(t, &failoverCoordinator{moves: []SessionSnapshot{
		{ProviderID: "b", ICECandidates: hostCandidate("192.0.2.60")},
		{ProviderID: "a", ProviderWgPublicKey: "key-a", ICECandidates: hostCandidate("192.0.2.51")},
	}})
	fd := NewFailoverDetector(client)
	fd.bindPoll, fd.bindTimeout = 5*time.Millisecond, 50*time.Millisecond
	if err := fd.triggerFailover(context.Background(), "test"); err == nil {
		t.Fatal("failover to b reported success although b never bound the session")
	}
	if err := fd.triggerFailover(context.Background(), "test"); err != nil {
		t.Fatalf("failover back to a: %v", err)
	}
	if got := mock.peers["wg-test0"]["key-a"].Endpoint; got != "192.0.2.51:51820" || client.providerEndpoint != got {
		t.Errorf("peer a at %s, client endpoint %s, want a's new address", got, client.providerEndpoint)
	}
}

// TestE2E_BothDetectors_StopCleanly verifies that having both detectors
// active and stopping them sequentially doesn't deadlock.
func TestE2E_BothDetectors_StopCleanly(t *testing.T) {
	mock := NewMockTunnelManager()
	client := &BastionClient{
		tunnelMgr:  mock,
		iceChecker: NewICEChecker(100 * time.Millisecond),
		httpClient: &http.Client{Timeout: 2 * time.Second},
	}

	rd := NewRoamingDetector("1.1.1.1:443", 50*time.Millisecond, nil)
	_ = rd.Start(context.Background())
	fd := NewFailoverDetector(client)
	fd.HealthInterval = 50 * time.Millisecond
	fd.Start(context.Background())

	time.Sleep(150 * time.Millisecond)

	done := make(chan struct{})
	go func() {
		rd.Stop()
		fd.Stop()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop sequence deadlocked")
	}
}
