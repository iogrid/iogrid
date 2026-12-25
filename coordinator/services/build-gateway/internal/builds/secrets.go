package builds

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	// minSecretLen is the shortest value that can be replaced in a log without
	// making the log unreadable.
	minSecretLen = 4
	// Every line of the log is searched for each secret and each line of one.
	maxSecrets     = 100
	maxSecretLines = 1000
)

// Sealer encrypts the secrets of a build for the database: AES-256-GCM, bound to
// the id of the build, so that a row copied to another build cannot be opened.
type Sealer struct {
	aead cipher.AEAD
	// orders is another key, for Service.fingerprint.
	orders []byte
}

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
	orders := sha256.Sum256([]byte("orders " + key))
	return &Sealer{aead, orders[:]}, nil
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
		return "(the " + b.Host() + "'s remark is left out: it cannot be checked for secrets)"
	}
	return newMasker(values).mask(storable(note))
}

// signingKey reports whether a secret is a key that signs an Android app, or the password of
// one. We never take such a key (docs/contracts/builds-v1, section keys). This stops a
// mistake and is no wall: a command can load what it likes.
func signingKey(name, value string) bool {
	name = strings.ToLower(strings.ReplaceAll(name, "_", ""))
	for _, word := range []string{"keystore", "jks", "storepassword", "keypassword"} {
		if strings.Contains(name, word) {
			return true
		}
	}
	return isKeyStore(value)
}

// isKeyStore reports whether a value is a key store in base64: one as keytool writes them today
// (PKCS #12), or an old one of Java.
func isKeyStore(value string) bool {
	value = strings.Join(strings.Fields(value[:min(len(value), 200)]), "")
	if strings.HasPrefix(value, "/u3+7Q") {
		return true
	}
	// What stands before something that is no base64 counts: the file is cut here.
	b, _ := base64.StdEncoding.DecodeString(value[:min(len(value), 64)])
	begins := func(with ...byte) bool {
		if !bytes.HasPrefix(b, with) {
			return false
		}
		b = b[len(with):]
		return true
	}
	sequence := func() bool {
		if !begins(0x30) || len(b) == 0 {
			return false
		}
		n := 1 // the length is one byte, or this says how many come
		if b[0] > 0x80 {
			n += int(b[0] & 0x7f)
		}
		b = b[min(n, len(b)):]
		return true
	}
	// PFX (RFC 7292): the version 3, and then a content of PKCS #7. Nothing else begins so.
	return sequence() && begins(2, 1, 3) && sequence() && begins(6, 9, 0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 1, 7)
}

// masker holds the texts that must not be seen: every secret, and every line of
// one that has several. The program on the Mac does the same before it sends a line
// (daemon/crates/workload-ios/src/logs.rs), so both have to find the same places.
type masker []needle

// needle is one text to hide. With the table of Knuth, Morris and Pratt one pass finds
// all its places, also those that overlap.
type needle struct {
	text string
	// back[n] is with how much of the beginning of text its first n+1 bytes end.
	back []int
}

func newMasker(secrets map[string]string) masker {
	texts := map[string]bool{}
	for _, v := range secrets {
		for _, text := range append(strings.Split(v, "\n"), v) {
			if text = strings.TrimSpace(text); len(text) >= minSecretLen {
				texts[text] = true
			}
		}
	}
	m := make(masker, 0, len(texts))
	for text := range texts {
		n := needle{text: text, back: make([]int, 1, len(text))}
		for i := 1; i < len(text); i++ {
			n.back = append(n.back, n.step(n.back[i-1], text[i]))
		}
		m = append(m, n)
	}
	return m
}

// step returns how much of the text is there after one more byte.
func (n needle) step(have int, b byte) int {
	for have == len(n.text) || have > 0 && n.text[have] != b {
		have = n.back[have-1]
	}
	if n.text[have] == b {
		have++
	}
	return have
}

// mask replaces each stretch of text that is covered by secrets by ***. Secrets may
// overlap, so all of them are looked for before anything is replaced. What that takes
// grows with the text and not with what is found in it.
func (m masker) mask(text string) string {
	// For each place where secrets end, where the longest of them begins.
	var begins []int32
	for _, n := range m {
		at := strings.Index(text, n.text)
		if at < 0 {
			continue
		}
		if begins == nil {
			begins = make([]int32, len(text)+1)
			for i := range begins {
				begins[i] = int32(i)
			}
		}
		for have := 0; at < len(text); at++ {
			if have = n.step(have, text[at]); have == len(n.text) {
				begins[at+1] = min(begins[at+1], int32(at+1-have))
			}
		}
	}
	if begins == nil {
		return text
	}
	type stretch struct{ from, to int }
	var found []stretch // from right to left
	for at := len(text); at > 0; {
		s := stretch{int(begins[at]), at}
		if s.from == s.to {
			at--
			continue
		}
		for at > s.from {
			at--
			s.from = min(s.from, int(begins[at]))
		}
		found = append(found, s)
	}
	var out strings.Builder
	end := 0
	for i := len(found) - 1; i >= 0; i-- {
		out.WriteString(text[end:found[i].from])
		out.WriteString("***")
		end = found[i].to
	}
	out.WriteString(text[end:])
	return out.String()
}
