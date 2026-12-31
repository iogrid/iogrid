package vpn

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/tuntest"
)

func TestGenerateKeyPair_KeysBelongTogether(t *testing.T) {
	// Two parties agree on a secret only if each one's public key is that of
	// its private key.
	agree := func(privB64, pubB64 string) []byte {
		t.Helper()
		rawPriv, _ := base64.StdEncoding.DecodeString(privB64)
		rawPub, _ := base64.StdEncoding.DecodeString(pubB64)
		priv, err := ecdh.X25519().NewPrivateKey(rawPriv)
		if err != nil {
			t.Fatal(err)
		}
		pub, err := ecdh.X25519().NewPublicKey(rawPub)
		if err != nil {
			t.Fatal(err)
		}
		secret, err := priv.ECDH(pub)
		if err != nil {
			t.Fatal(err)
		}
		return secret
	}
	privA, pubA, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	privB, pubB, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(agree(privA, pubB), agree(privB, pubA)) {
		t.Error("the public keys do not belong to the private keys")
	}
}

// unprivilegedTunnels is the real tunnel manager without the two steps that
// need root: a TUN device of the kernel, and its address and routes.
type unprivilegedTunnels struct{ *RealTunnelManager }

func (m unprivilegedTunnels) CreateInterface(_ context.Context, name string) (string, error) {
	return m.addDevice(name, tuntest.NewChannelTUN().TUN())
}

func (m unprivilegedTunnels) BringUp(_ context.Context, ifName string) error {
	return m.devices[ifName].dev.Up()
}

// wgProvider is a provider daemon with a real WireGuard stack, and the part of
// vpn-svc a client talks to. Like the real daemon it only knows the customer
// key that was posted for the session.
type wgProvider struct {
	t         *testing.T
	priv, pub string

	mu      sync.Mutex
	dev     *device.Device
	port    uint32
	custKey string
}

// start brings the daemon up on a new port. After a restart it still has its
// own key and the customer's, but no WireGuard session.
func (p *wgProvider) start() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dev != nil {
		p.dev.Close()
	}
	p.dev = device.NewDevice(tuntest.NewChannelTUN().TUN(), conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	p.t.Cleanup(p.dev.Close)
	if err := p.dev.IpcSet("private_key=" + base64ToHex(p.priv) + "\n"); err != nil {
		p.t.Fatal(err)
	}
	if p.custKey != "" {
		p.bind()
	}
	if err := p.dev.Up(); err != nil {
		p.t.Fatal(err)
	}
	dump, err := p.dev.IpcGet()
	if err != nil {
		p.t.Fatal(err)
	}
	for _, line := range strings.Split(dump, "\n") {
		_, _ = fmt.Sscanf(line, "listen_port=%d", &p.port)
	}
}

func (p *wgProvider) bind() {
	if err := p.dev.IpcSet(buildPeerUAPI(WireGuardPeer{PublicKey: p.custKey, AllowedIPs: []string{"10.66.0.2/32"}})); err != nil {
		p.t.Errorf("provider refused the customer key: %v", err)
	}
}

func (p *wgProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	candidates := []ICECandidate{{ConnectionAddress: "127.0.0.1", ConnectionPort: p.port, CandidateType: "host"}}
	switch {
	case r.URL.Path == "/v1/vpn/sessions":
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"session_id":"s1"}`))
	case strings.HasSuffix(r.URL.Path, "/bind-customer-wg-key"):
		var req map[string]string
		_ = json.NewDecoder(r.Body).Decode(&req)
		p.custKey = req["customer_wg_public_key"]
		p.bind()
	case strings.HasSuffix(r.URL.Path, "/failover"):
		_ = json.NewEncoder(w).Encode(FailoverResponse{NewProviderID: "prov", ICECandidates: candidates})
	case r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(SessionSnapshot{ProviderID: "prov", ProviderWgPublicKey: p.pub, ICECandidates: candidates})
	}
}

// newWgProvider is a provider that is up, and a client that has not connected yet.
func newWgProvider(t *testing.T) (*BastionClient, *wgProvider) {
	t.Helper()
	was := platform
	t.Cleanup(func() { platform = was })
	platform = "linux" // these tunnels need no routes
	priv, pub, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	provider := &wgProvider{t: t, priv: priv, pub: pub}
	provider.start()
	server := httptest.NewServer(provider)
	t.Cleanup(server.Close)
	client := NewBastionClientWith(server.URL, "cust", "key", unprivilegedTunnels{NewRealTunnelManager()})
	t.Cleanup(func() { _ = client.Disconnect(context.Background()) })
	return client, provider
}

func connectToWgProvider(t *testing.T) (*BastionClient, *wgProvider) {
	t.Helper()
	client, provider := newWgProvider(t)
	if err := client.Connect(context.Background(), "us-east-1"); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	return client, provider
}

// TestConnect_HandshakesWithAProvider: Connect returns only after a handshake.
func TestConnect_HandshakesWithAProvider(t *testing.T) {
	client, provider := connectToWgProvider(t)
	// The failover detector needs to know whose key this is.
	if client.providerID != "prov" || client.providerWgPubKey != provider.pub {
		t.Errorf("connected to key %q of provider %q", client.providerWgPubKey, client.providerID)
	}
}

// TestConnect_NoProviderAnswers: the server names a provider that hears the client and never answers.
// Connect must say so, not that the tunnel is there.
func TestConnect_NoProviderAnswers(t *testing.T) {
	client, provider := newWgProvider(t)
	silent, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	provider.port = uint32(silent.LocalAddr().(*net.UDPAddr).Port)
	client.handshakeWait = time.Second
	err = client.Connect(context.Background(), "us-east-1")
	if err == nil || !strings.Contains(err.Error(), "tunnel NOT established") {
		t.Fatalf("Connect: %v; want that the tunnel is NOT established", err)
	}
}

// TestFailover_BackToARestartedProvider: the provider lost the WireGuard
// session. Without a new handshake an idle client hears nothing from it until
// the old session expires minutes later, and would fail over again.
func TestFailover_BackToARestartedProvider(t *testing.T) {
	client, provider := connectToWgProvider(t)
	provider.start()
	fd := NewFailoverDetector(client)
	if err := fd.triggerFailover(context.Background(), "test"); err != nil {
		t.Fatal(err)
	}
	// Seen from the provider: its counters started at zero with the restart.
	daemon := &RealTunnelManager{devices: map[string]*realDevice{"wg0": {dev: provider.dev}}}
	for deadline := time.Now().Add(fd.HealthTimeout); ; time.Sleep(20 * time.Millisecond) {
		stats, err := daemon.PeerStats(context.Background(), "wg0", provider.custKey)
		if err != nil {
			t.Fatal(err)
		}
		if stats.LastHandshakeUnix > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no handshake within %v of the failover", fd.HealthTimeout)
		}
	}
}
