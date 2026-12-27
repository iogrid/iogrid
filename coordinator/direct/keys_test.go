package direct

import (
	"crypto/tls"
	"errors"
	"testing"
)

// This end speaks with the one computer that was named: neither with another one, nor with one that shows the right
// certificate and does not have its key. So whoever carries the bytes cannot step in between.
func TestThisEndSpeaksWithOneOther(t *testing.T) {
	var keys [3]*Key
	for i := range keys {
		var err error
		if keys[i], err = NewKey(); err != nil {
			t.Fatal(err)
		}
	}
	tool, home, other := keys[0], keys[1], keys[2]
	withoutKey := tls.Certificate{Certificate: home.cert.Certificate, PrivateKey: other.cert.PrivateKey}
	for name, one := range map[string]struct {
		shows    tls.Certificate
		speaks   bool
		stranger bool
	}{
		"the one that was named":  {shows: home.cert, speaks: true},
		"another one":             {shows: other.cert, stranger: true},
		"the certificate, no key": {shows: withoutKey},
	} {
		listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
			MinVersion: tls.VersionTLS13, NextProtos: []string{Protocol}, Certificates: []tls.Certificate{one.shows},
			ClientAuth: tls.RequireAnyClientCert,
		})
		if err != nil {
			t.Fatal(err)
		}
		served := make(chan struct{})
		go func() {
			defer close(served)
			if conn, err := listener.Accept(); err == nil {
				_, _ = conn.Read(make([]byte, 1)) // the handshake, and then the end of the other one
				_ = conn.Close()
			}
		}()
		conn, err := (&tls.Dialer{Config: tool.tls(home.Cert())}).DialContext(t.Context(), "tcp", listener.Addr().String())
		if err == nil {
			_ = conn.Close()
		}
		_ = listener.Close()
		<-served
		if (err == nil) != one.speaks || errors.Is(err, errStranger) != one.stranger {
			t.Errorf("%s: %v", name, err)
		}
	}
}
