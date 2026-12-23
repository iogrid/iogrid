package builds

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// minSecretLen is the shortest value that can be replaced in a log without
// making the log unreadable.
const minSecretLen = 4

// Sealer encrypts the secrets of a build for the database: AES-256-GCM, bound to
// the id of the build, so that a row copied to another build cannot be opened.
type Sealer struct{ aead cipher.AEAD }

// NewSealer takes the key from a setting: random text of at least 32 characters.
func NewSealer(key string) (*Sealer, error) {
	if len(key) < 32 {
		return nil, errors.New("the key for customers' secrets needs at least 32 characters")
	}
	sum := sha256.Sum256([]byte(key))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Sealer{aead: aead}, nil
}

func (s *Sealer) seal(buildID string, secrets map[string]string) ([]byte, error) {
	plain, err := json.Marshal(secrets)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return s.aead.Seal(nonce, nonce, plain, []byte(buildID)), nil
}

func (s *Sealer) open(buildID string, sealed []byte) (map[string]string, error) {
	n := s.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("too short")
	}
	plain, err := s.aead.Open(nil, sealed[:n], sealed[n:], []byte(buildID))
	if err != nil {
		return nil, err
	}
	var out map[string]string
	return out, json.Unmarshal(plain, &out)
}

// errSecretsUnreadable: the key in the settings is not the one the secrets were
// encrypted with, or they are gone.
var errSecretsUnreadable = errors.New("the secrets of this build can no longer be read")

// secrets returns the secrets of b in the clear, nil if it has none.
func (s *Service) secrets(ctx context.Context, b *Build) (map[string]string, error) {
	if !b.HasSecrets {
		return nil, nil
	}
	sealed, err := s.store.Secrets(ctx, b.ID)
	if err != nil {
		return nil, err
	}
	if s.sealer == nil || sealed == nil {
		return nil, errSecretsUnreadable
	}
	out, err := s.sealer.open(b.ID, sealed)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errSecretsUnreadable, err)
	}
	return out, nil
}

// maskNote replaces the secrets of b in a text from the Mac.
func (s *Service) maskNote(ctx context.Context, b *Build, note string) string {
	if note == "" || !b.HasSecrets {
		return note
	}
	values, err := s.secrets(ctx, b)
	if err != nil {
		return "(the Mac's remark is left out: it cannot be checked for secrets)"
	}
	return newMasker(values).mask(note)
}

// masker holds the texts that must not be seen: every secret, and every line of
// one that has several.
type masker []string

func newMasker(secrets map[string]string) masker {
	var m masker
	for _, v := range secrets {
		for _, text := range append(strings.Split(v, "\n"), v) {
			if text = strings.TrimSpace(text); len(text) >= minSecretLen {
				m = append(m, text)
			}
		}
	}
	return m
}

// mask replaces each stretch of text that is covered by secrets by ***. Secrets
// may overlap, so all of them are looked for before anything is replaced.
func (m masker) mask(text string) string {
	type stretch struct{ from, to int }
	var found []stretch
	for _, secret := range m {
		for at := 0; ; {
			i := strings.Index(text[at:], secret)
			if i < 0 {
				break
			}
			found = append(found, stretch{at + i, at + i + len(secret)})
			at += i + 1
		}
	}
	if len(found) == 0 {
		return text
	}
	slices.SortFunc(found, func(a, b stretch) int { return a.from - b.from })
	var out strings.Builder
	end := 0
	for i, f := range found {
		if i == 0 || f.from > end {
			out.WriteString(text[end:f.from])
			out.WriteString("***")
		}
		end = max(end, f.to)
	}
	out.WriteString(text[end:])
	return out.String()
}
