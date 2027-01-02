package filters

import (
	"slices"
	"testing"
)

func TestAListClosesItsHosts(t *testing.T) {
	list := []string{
		"https://login.bank.example/a", "http://login.bank.example/b", "https://evil.pages.dev/", "https://BÜCHER.example/x",
		"http://203.0.113.7:8080/x", "https://dots.example.:443/", "evil.example", "www.evil.example", "github.io", "https://bit.ly/x",
	}
	want := Hosts{"203.0.113.7", "dots.example", "evil.example", "evil.pages.dev", "login.bank.example", "www.evil.example", "xn--bcher-kva.example"}
	got, err := HostsOf(list, 7)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %v, %v", got, err)
	}
	// The same host often, and one that is shared, make no list longer.
	if few, err := HostsOf(list, 8); err == nil || few != nil {
		t.Errorf("with one too few it is %v, %v", few, err)
	}
	for _, none := range [][]string{nil, {"https://bit.ly/x", "com", ""}} {
		if got, err := HostsOf(none, 0); err == nil {
			t.Errorf("%v is a list: %v", none, got)
		}
	}
	for address, closed := range map[string]bool{
		"https://evil.example:443/": true, "EVIL.example.": true, "evil.example:443": true, "https://evil.example/another/page": true,
		"https://bücher.example/": true, "https://203.0.113.7:443/": true,
		"https://good.example/": false, "https://not-evil.example/": false, "https://good.example/?to=evil.example": false,
		"https://bit.ly:443/": false, "https://x.github.io:443/": false, "": false, "https://%zz/": false,
	} {
		if got.Has(address) != closed {
			t.Errorf("%q: closed is %v, want %v", address, !closed, closed)
		}
	}
}

// One bad page there would close it to everybody.
func TestAHostOfManyPeopleStaysOpen(t *testing.T) {
	for _, address := range []string{
		"https://docs.google.com/forms/d/x", "https://bit.ly/x", "https://github.com/x/y", "https://s3.amazonaws.com/x/y.html",
		"https://github.io/x", "https://t.me/x", "https://www.paypal.com/x", "https://paypal.com/x", "www.jotform.com", "gravatar.com", "com",
	} {
		if got := hostOf(address); got != "" {
			t.Errorf("%s closes %s", address, got)
		}
	}
	for address, want := range map[string]string{
		"https://x.github.io/": "x.github.io", "https://x.s3.amazonaws.com/y": "x.s3.amazonaws.com",
		"https://paypal.com.evil.example/": "paypal.com.evil.example", "x.pages.dev": "x.pages.dev", "www.evil.example": "www.evil.example",
	} {
		if got := hostOf(address); got != want {
			t.Errorf("%s closes %q, want %q", address, got, want)
		}
	}
}
