package direct

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"math/big"
	"time"
)

// Key is who an end is, for as long as it runs. Its certificate is signed by nobody: our service passes it to
// the other end over a connection on which both have said who they are, and the other end takes exactly this
// certificate and no other.
type Key struct{ cert tls.Certificate }

// NewKey makes one.
func NewKey() (*Key, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("direct: a key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, fmt.Errorf("direct: a key: %w", err)
	}
	// The name and the times say nothing: nobody reads them.
	form := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "iogrid"},
		NotBefore:    time.Unix(0, 0),
		NotAfter:     time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	der, err := x509.CreateCertificate(rand.Reader, form, form, key.Public(), key)
	if err != nil {
		return nil, fmt.Errorf("direct: a certificate: %w", err)
	}
	return &Key{cert: tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}}, nil
}

// Cert is the certificate, DER.
func (k *Key) Cert() []byte { return k.cert.Certificate[0] }

var errStranger = errors.New("direct: this is not the computer that our service has named")

// tls lets this end speak with exactly one other: the one that has the key of this certificate.
func (k *Key) tls(other []byte) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{Protocol},
		ServerName:   "home",
		Certificates: []tls.Certificate{k.cert},
		// No authority signs these certificates. VerifyConnection takes the one that was named, and TLS 1.3
		// has the other end prove that it has the key to it.
		InsecureSkipVerify: true, //nolint:gosec // see above
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) != 1 || !bytes.Equal(cs.PeerCertificates[0].Raw, other) {
				return errStranger
			}
			return nil
		},
	}
}
