package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// The names under which the key is found. These are the names of the secrets that the
// repository's workflows have.
const (
	issuerName = "APP_STORE_CONNECT_ISSUER_ID"
	keyIDName  = "APP_STORE_CONNECT_KEY_ID"
	keyName    = "APP_STORE_CONNECT_PRIVATE_KEY"
)

const (
	tokenLife  = 10 * time.Minute // Apple takes up to 20
	tokenSpare = time.Minute      // it is not used in its last minute
	clockSlack = 30 * time.Second // our clock may be a little fast
)

// apiKey signs the tokens for Apple. Nothing of it is ever part of a text.
type apiKey struct {
	issuer, id string
	key        *ecdsa.PrivateKey

	signed string // the present token
	scope  string // of it
	until  time.Time
}

// setting returns the variable called name, or the content of the file that name_FILE names.
// Its errors tell the name and never what is in it, not even a path: somebody may have put the
// key where the path belongs.
func setting(getenv func(string) string, name string) (string, error) {
	value, file := strings.TrimSpace(getenv(name)), getenv(name+"_FILE")
	switch {
	case value != "" && file != "":
		return "", fmt.Errorf("%s and %s_FILE are both set; which one counts?", name, name)
	case value != "":
		return value, nil
	case file == "":
		return "", fmt.Errorf("neither %s nor %s_FILE is set", name, name)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("the file that %s_FILE names cannot be read", name)
	}
	if value = strings.TrimSpace(string(raw)); value == "" {
		return "", fmt.Errorf("the file that %s_FILE names is empty", name)
	}
	return value, nil
}

func readKey(getenv func(string) string) (*apiKey, error) {
	issuer, err1 := setting(getenv, issuerName)
	id, err2 := setting(getenv, keyIDName)
	text, err3 := setting(getenv, keyName)
	if err := errors.Join(err1, err2, err3); err != nil {
		return nil, err
	}
	key := parseKey(text)
	if key == nil {
		return nil, fmt.Errorf("%s is no key of Apple: it is the .p8 file, or the same as base64", keyName)
	}
	return &apiKey{issuer: issuer, id: id, key: key}, nil
}

// parseKey returns nil if text is no key: the errors of the parsers can quote it.
func parseKey(text string) *ecdsa.PrivateKey {
	if raw, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(text), "")); err == nil {
		text = string(raw)
	}
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return nil
	}
	found, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if key, is := found.(*ecdsa.PrivateKey); err == nil && is && key.Curve == elliptic.P256() {
		return key
	}
	return nil
}

// token returns the present token, or a new one when that has nearly ended or is for something
// else. Without a scope it is good for everything that the key may do.
func (k *apiKey) token(now time.Time, scope ...string) (string, error) {
	if now.Before(k.until) && strings.Join(scope, " ") == k.scope {
		return k.signed, nil
	}
	issued := now.Add(-clockSlack)
	ends := issued.Add(tokenLife)
	part := func(v map[string]any) string {
		raw, _ := json.Marshal(v) // texts and numbers
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	claims := map[string]any{"iss": k.issuer, "iat": issued.Unix(), "exp": ends.Unix(), "aud": "appstoreconnect-v1"}
	if len(scope) > 0 {
		claims["scope"] = scope
	}
	text := part(map[string]any{"alg": "ES256", "kid": k.id, "typ": "JWT"}) + "." + part(claims)
	sum := sha256.Sum256([]byte(text))
	r, s, err := ecdsa.Sign(rand.Reader, k.key, sum[:])
	if err != nil {
		return "", errors.New("the key signs nothing")
	}
	var signature [64]byte // r and s, 32 bytes each: RFC 7518, 3.4
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	k.signed, k.scope, k.until = text+"."+base64.RawURLEncoding.EncodeToString(signature[:]), strings.Join(scope, " "), ends.Add(-tokenSpare)
	return k.signed, nil
}
