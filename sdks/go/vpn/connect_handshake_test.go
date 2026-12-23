package vpn

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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

// TestConnect_HandshakesWithAProvider runs Connect against a real WireGuard
// peer that, like the provider daemon, only knows the key the client posted.
func TestConnect_HandshakesWithAProvider(t *testing.T) {
	provPriv, provPub, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	provider := device.NewDevice(tuntest.NewChannelTUN().TUN(), conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	defer provider.Close()
	if err := provider.IpcSet("private_key=" + base64ToHex(provPriv) + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := provider.Up(); err != nil {
		t.Fatal(err)
	}
	var port uint32
	dump, err := provider.IpcGet()
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(dump, "\n") {
		_, _ = fmt.Sscanf(line, "listen_port=%d", &port)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/vpn/sessions":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"session_id":"s1"}`))
		case strings.HasSuffix(r.URL.Path, "/bind-customer-wg-key"):
			var req map[string]string
			_ = json.NewDecoder(r.Body).Decode(&req)
			peer := buildPeerUAPI(WireGuardPeer{PublicKey: req["customer_wg_public_key"], AllowedIPs: []string{"10.66.0.2/32"}})
			if err := provider.IpcSet(peer); err != nil {
				t.Errorf("provider refused the customer key: %v", err)
			}
		case r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(SessionSnapshot{
				ProviderID: "prov", ProviderWgPublicKey: provPub,
				ICECandidates: []ICECandidate{{ConnectionAddress: "127.0.0.1", ConnectionPort: port, CandidateType: "host"}},
			})
		}
	}))
	defer server.Close()

	client := NewBastionClientWith(server.URL, "cust", "key", unprivilegedTunnels{NewRealTunnelManager()})
	if err := client.Connect(context.Background(), "us-east-1"); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer func() { _ = client.Disconnect(context.Background()) }()
	// The failover detector needs to know whose key this is.
	if client.providerID != "prov" || client.providerWgPubKey != provPub {
		t.Errorf("connected to key %q of provider %q", client.providerWgPubKey, client.providerID)
	}
}
