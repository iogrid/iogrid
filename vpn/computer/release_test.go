package computer

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"
)

// newKey is a key for this test alone.
func newKey(t *testing.T) (public string, private ed25519.PrivateKey) {
	t.Helper()
	p, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(p), private
}

func signed(by ed25519.PrivateKey, list string) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(by, []byte(list)))
}

const abcList = `{"version":"0.1.23","files":[{"system":"vpn-other","name":"o","size":1,"sha256":"00"},` +
	`{"system":"vpn-darwin","name":"iogrid-vpn.pkg","size":3,"sha256":"ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"}]}`

func TestOnlyAListOfOurs(t *testing.T) {
	first, ours := newKey(t)
	second, next := newKey(t)
	_, other := newKey(t)
	want, _ := releaseOf("0.1.23")
	in := func(list, signature string, keys ...string) error {
		e, err := entryIn([]byte(list), []byte(signature), keys, want, listed)
		if err == nil && (e.Size != 3 || !strings.HasPrefix(e.SHA256, "ba7816bf")) {
			t.Errorf("another file: %+v", e)
		}
		return err
	}
	for name, one := range map[string]struct {
		list, signature string
		keys            []string
		no              string
	}{
		"ours":                   {abcList, signed(ours, abcList), []string{first}, ""},
		"with an end of line":    {abcList, signed(ours, abcList) + "\n", []string{first}, ""},
		"the next key signs":     {abcList, signed(next, abcList), []string{first, second}, ""},
		"somebody else":          {abcList, signed(other, abcList), []string{first, second}, "its list is not signed by us"},
		"no signature":           {abcList, "", []string{first}, "its list is not signed by us"},
		"nonsense":               {abcList, "no base64!", []string{first}, "its list is not signed by us"},
		"half a signature":       {abcList, signed(ours, abcList)[:44], []string{first}, "its list is not signed by us"},
		"one byte more":          {abcList + " ", signed(ours, abcList), []string{first}, "its list is not signed by us"},
		"no key":                 {abcList, signed(ours, abcList), []string{"", "AAAA"}, "its list is not signed by us"},
		"a newer one has more":   {`{"new":1,` + abcList[1:], signed(ours, `{"new":1,`+abcList[1:]), []string{first}, ""},
		"an older one":           {strings.Replace(abcList, "0.1.23", "0.1.6", 1), signed(ours, strings.Replace(abcList, "0.1.23", "0.1.6", 1)), []string{first}, "its list is that of 0.1.6"},
		"nothing for a Mac":      {strings.Replace(abcList, "vpn-darwin", "vpn-amiga", 1), signed(ours, strings.Replace(abcList, "vpn-darwin", "vpn-amiga", 1)), []string{first}, "there is no program for vpn-darwin in its list"},
		"something else, signed": {"abc", signed(ours, "abc"), []string{first}, "this program does not understand its list: invalid character 'a' looking for beginning of value"},
	} {
		err := in(one.list, one.signature, one.keys...)
		if got := ""; err != nil {
			if got = err.Error(); got != one.no {
				t.Errorf("%s: %q", name, got)
			}
			if _, isForGood := err.(notOurs); !isForGood {
				t.Errorf("%s: it would ask again soon", name)
			}
		} else if one.no != "" {
			t.Errorf("%s: it takes that", name)
		}
	}
}

func TestAVersionHasOneName(t *testing.T) {
	for _, text := range []string{"", "1.2", "1.2.3.4", "v1.2.3", "01.2.3", "1.2.3-rc1", " 1.2.3", "1.2.3\n", "1.2.999999", "-1.2.3", "dev"} {
		if r, isOne := releaseOf(text); isOne {
			t.Errorf("%q is %s", text, r)
		}
	}
	older, newer := "0.1.9", "0.1.10"
	a, _ := releaseOf(older)
	b, _ := releaseOf(newer)
	if !b.isNewer(a) || a.isNewer(b) || a.isNewer(a) || b.String() != newer {
		t.Error("it does not know which one is newer")
	}
}

// What macOS says of our package, of one that Apple has not seen, of one without a signature, and of no package at all.
const (
	saidOurs = `Package "iogrid-vpn.pkg":
   Status: signed by a developer certificate issued by Apple for distribution
   Notarization: trusted by the Apple notary service
   Signed with a trusted timestamp on: 2026-12-01 10:00:00 +0000
   Certificate Chain:
    1. Developer ID Installer: Some Company (ABCDE12345)
       Expires: 2031-01-01 00:00:00 +0000
    2. Developer ID Certification Authority
    3. Apple Root CA
`
	saidUnseen = `Package "iogrid-vpn.pkg":
   Status: signed by a developer certificate issued by Apple for distribution
   Certificate Chain:
    1. Developer ID Installer: Some Company (ABCDE12345)
`
	saidNone = `Package "iogrid-vpn.pkg":
   Status: no signature
`
	saidBroken = "2026-12-01 10:00:00.000 pkgutil[1]\nCould not open package: iogrid-vpn.pkg\n"
)

func TestItReadsWhatMacOSSays(t *testing.T) {
	if !isFrom("ABCDE12345", saidOurs) {
		t.Error("ours is not ours")
	}
	for _, one := range [][2]string{{"ZZZZZ99999", saidOurs}, {"", saidOurs}, {"ABCDE12345", saidUnseen}, {"ABCDE12345", saidNone}, {"ABCDE12345", saidBroken},
		// The company can choose its name, but not where it stands.
		{"ABCDE12345", strings.Replace(saidOurs, "Some Company (ABCDE12345)", "1. Developer ID Installer: (ABCDE12345) (ZZZZZ99999)", 1)}} {
		if isFrom(one[0], one[1]) {
			t.Errorf("%s has not signed: %s", one[0], one[1])
		}
	}
	for said, why := range map[string]string{
		saidOurs:   "Status: signed by a developer certificate issued by Apple for distribution; Notarization: trusted by the Apple notary service",
		saidNone:   "Status: no signature",
		saidBroken: "Could not open package: iogrid-vpn.pkg",
		"":         "nothing",
	} {
		if got := whyNot(said); got != why {
			t.Errorf("%q", got)
		}
	}
}
