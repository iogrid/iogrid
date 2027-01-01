package inner

import (
	"bytes"
	"encoding/base64"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestNobodyIsNamedAtFirst(t *testing.T) {
	settings := "private_key=aa\nreplace_peers=true\npublic_key=bb\npreshared_key=cc\nendpoint=203.0.113.7:51820\nallowed_ip=::/0\ndisguise=bb\n" +
		"entry=10.66.0.9\nprivate_key=dd\nreplace_peers=true\npublic_key=ee\nendpoint=203.0.113.8:51820\ndisguise=\n"
	want := "private_key=aa\nreplace_peers=true\nentry=10.66.0.9\nprivate_key=dd\nreplace_peers=true\n"
	if got := Quiet(settings); got != want {
		t.Fatalf("got %q", got)
	}
}

func TestNoKeyInTheCounters(t *testing.T) {
	report := "private_key=aa\npublic_key=bb\npreshared_key=cc\nlast_handshake_time_sec=7\nlast_handshake_time_nsec=1\ntx_bytes=148\nrx_bytes=92\n"
	if got := Counters(report); got != "last_handshake_time_sec=7\ntx_bytes=148\nrx_bytes=92\n" {
		t.Fatalf("got %q", got)
	}
}

func TestKeys(t *testing.T) {
	// RFC 7748, section 6.1: the keys of Alice.
	private := base64.StdEncoding.EncodeToString([]byte("\x77\x07\x6d\x0a\x73\x18\xa5\x7d\x3c\x16\xc1\x72\x51\xb2\x66\x45\xdf\x4c\x2f\x87\xeb\xc0\x99\x2a\xb1\x77\xfb\xa5\x1d\xb9\x2c\x2a"))
	public, err := PublicKey(private)
	if err != nil || public != "hSDwCYkwp1R0i33ctD73Wg2/Og0mOBr066SpjqqbTmo=" {
		t.Fatal(public, err)
	}
	key, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	if b, err := base64.StdEncoding.DecodeString(key); err != nil || len(b) != 32 || b[0]&7 != 0 || b[31]&192 != 64 {
		t.Fatal("a new key has not the form of WireGuard")
	}
	if _, err := PublicKey("bm90aGluZw=="); err == nil {
		t.Fatal("half a key is none")
	}
}

// The numbers are those of the iPhone app and of the computer at the other end (second_key.rs): three libraries, one key.
func TestSecondKeyIsTheOneOfTheIPhone(t *testing.T) {
	swift, err := os.ReadFile("../../../iphone/tests/main.swift")
	if err != nil {
		t.Fatal(err)
	}
	sealed := regexp.MustCompile(`let sealed = "([^"]+)"`).FindSubmatch(swift)
	want := regexp.MustCompile(`what a computer has closed".*== "([^"]+)"`).FindSubmatch(swift)
	if sealed == nil || want == nil {
		t.Fatal("the iPhone's numbers are not where they were")
	}
	seed := make([]byte, 64)
	for i := range seed {
		seed[i] = byte(i)
	}
	text := base64.StdEncoding.EncodeToString
	theirs, mine := text(bytes.Repeat([]byte{1}, 32)), text(bytes.Repeat([]byte{2}, 32))
	got, err := SecondKey(text(seed), string(sealed[1]), theirs, mine)
	if err != nil || got != string(want[1]) {
		t.Fatal(got, err)
	}
	if other, err := SecondKey(text(seed), string(sealed[1]), mine, theirs); err != nil || other == got {
		t.Fatal("other ends have another key", err)
	}
	if _, err := SecondKey(text(seed), "bm90aGluZw==", theirs, mine); err == nil {
		t.Fatal("what is no answer opens nothing")
	}
}

func TestQuestionIsNewEachTime(t *testing.T) {
	seed, public, err := Question()
	if err != nil {
		t.Fatal(err)
	}
	if b, err := base64.StdEncoding.DecodeString(public); err != nil || len(b) != 1184 {
		t.Fatal("the public half has 1184 bytes")
	}
	again, _, err := Question()
	if err != nil || again == seed || strings.Contains(seed, " ") {
		t.Fatal("each connection has a key of its own", err)
	}
}
