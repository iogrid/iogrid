package testflight

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

const (
	aSetting   = "a setting for tests that is long enough"
	oneSpace   = "7a1d6c9e-0000-4000-8000-000000000001"
	otherSpace = "7a1d6c9e-0000-4000-8000-000000000002"
)

func TestAKeyIsTakenAsAppleGivesIt(t *testing.T) {
	text, _ := newP8(t)
	for name, given := range map[string]string{
		"the file":                   text,
		"with the lines of Windows":  strings.ReplaceAll(text, "\n", "\r\n"),
		"with space around":          "\n  " + text + "\n",
		"as base64":                  base64.StdEncoding.EncodeToString([]byte(text)),
		"as base64 in several lines": base64.StdEncoding.EncodeToString([]byte(text))[:60] + "\n" + base64.StdEncoding.EncodeToString([]byte(text))[60:],
	} {
		if k, err := NewKey(" "+anID+" ", anIssuer, given); err != nil || k.id != anID || k.issuer != anIssuer {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAWrongKeyIsNotQuoted(t *testing.T) {
	text, _ := newP8(t)
	inside := strings.Split(text, "\n")[1]
	// A key for something else, in the form of an Apple key.
	wrongKind := "-----BEGIN PRIVATE KEY-----\n" + "MC4CAQAwBQYDK2VwBCIEIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4f" + "\n-----END PRIVATE KEY-----\n"
	for field, c := range map[string][3]string{
		"key_id":        {text, anIssuer, text},
		"key_id ":       {"", anIssuer, text},
		"issuer_id":     {anID, text, text},
		"private_key":   {anID, anIssuer, inside},
		"private_key ":  {anID, anIssuer, ""},
		"private_key  ": {anID, "", wrongKind},
	} {
		k, err := NewKey(c[0], c[1], c[2])
		wrong, ok := errors.AsType[*WrongKey](err)
		if !ok || k != nil || wrong.Field != strings.TrimSpace(field) {
			t.Fatalf("%s: %v", field, err)
		}
		if strings.Contains(err.Error(), inside[:16]) || strings.Contains(err.Error(), "PRIVATE") {
			t.Errorf("%s: the error quotes it", field)
		}
	}
}

func TestAKeyIsNeverPrinted(t *testing.T) {
	text, _ := newP8(t)
	k, err := NewKey(anID, anIssuer, text)
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "key", k, "copy", *k)
	slog.New(slog.NewTextHandler(&log, nil)).Info("x", "key", k, "copy", *k)
	raw, err := json.Marshal(map[string]any{"a": k, "b": *k, "c": []Key{*k}})
	all := string(raw) + log.String() + fmt.Sprintf("%v %+v %#v %s %q %x %d", k, *k, k, *k, k, *k, k) + fmt.Sprint(k, []*Key{k}, struct{ K *Key }{k})
	if err != nil || strings.Contains(all, k.private.D.String()) || strings.Contains(all, anIssuer) || strings.Contains(all, anID) || !strings.Contains(all, "[an Apple key]") {
		t.Errorf("%v: %s", err, all)
	}
}

func TestASealedKeyOpensOnlyWhereItBelongs(t *testing.T) {
	text, _ := newP8(t)
	k, err := NewKey(anID, anIssuer, text)
	if err != nil {
		t.Fatal(err)
	}
	s, err := newSealer(aSetting)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := s.seal(oneSpace, k)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte(anIssuer)) || bytes.Contains(sealed, []byte("private")) {
		t.Error("something of it can be read")
	}
	got, err := s.open(oneSpace, anID, sealed)
	if err != nil || got.id != anID || got.issuer != anIssuer || !got.private.Equal(k.private) {
		t.Errorf("where it belongs: %v", err)
	}
	other, err := newSealer(aSetting + "!")
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Clone(sealed)
	changed[len(changed)-1]++
	for name, open := range map[string]func() (*Key, error){
		"in another workspace": func() (*Key, error) { return s.open(otherSpace, anID, sealed) },
		"under another name":   func() (*Key, error) { return s.open(oneSpace, "ABCDE12346", sealed) },
		"with another setting": func() (*Key, error) { return other.open(oneSpace, anID, sealed) },
		"changed":              func() (*Key, error) { return s.open(oneSpace, anID, changed) },
		"cut off":              func() (*Key, error) { return s.open(oneSpace, anID, sealed[:5]) },
		"empty":                func() (*Key, error) { return s.open(oneSpace, anID, nil) },
	} {
		if k, err := open(); err == nil || k != nil {
			t.Errorf("it opens %s", name)
		}
	}
	if _, err := newSealer("short"); err == nil {
		t.Error("a short setting is taken")
	}
}
