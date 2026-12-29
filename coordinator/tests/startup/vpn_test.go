//go:build integration

package startup

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/url"
	"syscall"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/freeport"
)

// The table starts program-gateway with everything off. Here the VPN through one's own home is on, with the settings
// that docs/contracts/vpn-v1.md names, and its door stands open for the devices.
func TestStartWithTheVPN(t *testing.T) {
	t.Parallel()
	const token, name = "IOGRID_SERVICE_TOKEN", "home.example.org"
	s := entry(t, "program-gateway")
	r := newRun(t, newWorld(t), s)
	dir, address := t.TempDir(), freeport.Addr(t)
	ca, cert, key := serverCertificate(t, name)
	for setting, value := range map[string]string{
		"PROGRAM_GATEWAY_LINE": "on", "PROGRAM_GATEWAY_VPN": "on",
		"BILLING_SVC_URL": "http://" + freeport.Addr(t), // it knows the keys of customers, and nobody asks for one here
		"VPN_ADDRESS": name, "VPN_LISTEN_ADDR": address, "VPN_OUR_DOMAINS": "iogrid.example",
		"VPN_CERT_PATH": writeFile(t, dir, "tls.crt", cert), "VPN_KEY_PATH": writeFile(t, dir, "tls.key", key),
	} {
		r.env[setting] = value
	}
	r.start(t, s.name)
	r.ready(t)
	r.hasTable(t, "vpn_devices")
	r.guarded(t, "GET", "/internal/v1/owners/0f9a1c2e-7d1b-4b7e-8f55-1f0f6f3b2a10/vpn", "Authorization", "Bearer "+r.value[token], "")

	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(ca))
	device := &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: name}, ForceAttemptHTTP2: true,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, network, address)
		},
	}
	defer device.CloseIdleConnections()
	for method, want := range map[string]int{http.MethodConnect: http.StatusForbidden, http.MethodGet: http.StatusNotFound} {
		req := (&http.Request{Method: method, URL: &url.URL{Scheme: "https", Host: name, Path: "/"}, Host: "shop.example:443", Header: http.Header{}}).WithContext(t.Context())
		if method == http.MethodConnect {
			req.URL.Path = ""
		}
		resp, err := device.RoundTrip(req)
		if err != nil {
			t.Fatalf("%s: %v\n%s", method, err, &r.out)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want || resp.ProtoMajor != 2 {
			t.Errorf("%s without a pass: %s %s, want %d", method, resp.Proto, resp.Status, want)
		}
	}

	// It stays for the computers, which have to go to the next pod, and then ends within the time that its pod gives.
	const grace = 45 * time.Second
	_ = r.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-r.exited:
		if err != nil {
			t.Errorf("it ended with %v:\n%s", err, &r.out)
		}
	case <-time.After(grace):
		t.Errorf("it goes on %s after the signal", grace)
	}
	r.silent(t)
}
