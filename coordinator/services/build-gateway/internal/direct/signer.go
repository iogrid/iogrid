package direct

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	shared "github.com/iogrid/iogrid/coordinator/shared/direct"
)

// readAgain is how often the folder with the keys is read.
const readAgain = time.Minute

// Signer signs passes with the key in a mounted folder: current.pem signs, and next.pem and previous.pem, when they are
// there, are published beside it, so that a computer has a new key before it is used and takes an old pass to its end.
// A change of the key needs no restart. It is that of providers-svc (internal/proof), for other passes.
//
// It holds the key only inside a function. So nothing that prints a Signer, or something that holds one, can
// print the key: also %+v does not ask a field that is not exported how it wants to be printed.
type Signer struct {
	dir string
	log *slog.Logger

	mu     sync.RWMutex
	sign   func(shared.Pass) (string, error)
	public shared.Keys
}

// NewSigner reads the folder. It fails without a key that signs.
func NewSigner(dir string, log *slog.Logger) (*Signer, error) {
	s := &Signer{dir: dir, log: log}
	return s, s.read()
}

// Run reads the folder again every minute, until ctx is done. Keys that cannot be read change nothing.
func (s *Signer) Run(ctx context.Context) {
	tick := time.NewTicker(readAgain)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := s.read(); err != nil {
				s.log.Error("the keys that sign passes cannot be read; the ones from before go on", "error", err)
			}
		}
	}
}

// Sign signs with the present key.
func (s *Signer) Sign(p shared.Pass) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sign(p)
}

// Public are the keys that everybody shall take.
func (s *Signer) Public() shared.Keys {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.public
}

func (s *Signer) read() error {
	// The one that signs comes first. The folder can change while we read: then the old one signs and is published
	// again as the previous one, and never signs without being published.
	signs, public, err := s.key("current.pem")
	if err != nil {
		return err
	}
	if signs == nil {
		return errors.New("direct: current.pem holds no private key")
	}
	all := []ed25519.PublicKey{public}
	for _, name := range []string{"next.pem", "previous.pem"} {
		_, public, err := s.key(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		all = append(all, public)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := shared.KeyID(public)
	s.sign = func(p shared.Pass) (string, error) { return shared.Sign(p, id, signs) }
	s.public = shared.Keys{}
	for _, key := range all {
		s.public[shared.KeyID(key)] = key
	}
	return nil
}

// key reads one file; private is nil for one with the public half alone. No error says anything of what is in
// the file.
func (s *Signer) key(name string) (private ed25519.PrivateKey, public ed25519.PublicKey, err error) {
	raw, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		return nil, nil, fmt.Errorf("direct: %w", err)
	}
	defer clear(raw)
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, nil, fmt.Errorf("direct: %s is not in the form PEM", name)
	}
	defer clear(block.Bytes)
	var key any
	switch block.Type {
	case "PRIVATE KEY":
		key, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	case "PUBLIC KEY":
		key, err = x509.ParsePKIXPublicKey(block.Bytes)
	}
	switch key := key.(type) {
	case ed25519.PrivateKey:
		return key, key.Public().(ed25519.PublicKey), nil
	case ed25519.PublicKey:
		return nil, bytes.Clone(key), nil // it is a part of block.Bytes
	}
	if err != nil {
		return nil, nil, fmt.Errorf("direct: %s cannot be read as a key", name)
	}
	return nil, nil, fmt.Errorf("direct: %s holds no key of Ed25519", name)
}
