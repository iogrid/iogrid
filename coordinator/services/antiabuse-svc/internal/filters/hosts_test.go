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
	got, err := HostsOf(list, 7, nil)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %v, %v", got, err)
	}
	// The same host often, and one that is shared, make no list longer.
	if few, err := HostsOf(list, 8, nil); err == nil || few != nil {
		t.Errorf("with one too few it is %v, %v", few, err)
	}
	for _, none := range [][]string{nil, {"https://bit.ly/x", "com", ""}} {
		if got, err := HostsOf(none, 0, nil); err == nil {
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
		"https://github.io/x", "https://t.me/x", "https://did.li/x", "https://storage.googleapis.com/x/y.html",
		// Each of these was closed on 2 January 2027, most of them by one page.
		"https://www.google.fr/amp/s/x", "https://www.google.nl/", "https://www.google.com.hk/url?q=x", "https://www.google.co.kr/",
		"https://translate.google.com.bn/", "https://www.messenger.com/t/1", "https://www.rentalcars.com/", "https://kakaku.com/",
		"https://www.netlify.app/", "https://www.duckdns.org/", "www.googleadservices.com",
		// Their own host, and a page on it.
		"https://app.hubspot.com/x/y", "https://account.booking.com/sign-in?x", "https://app.powerbi.com/?x", "https://app.powerbi.com/#x", "https://www.paypal.com/x", "https://paypal.com/x", "www.jotform.com", "gravatar.com", "com",
	} {
		if got := closes(address); got != "" {
			t.Errorf("%s closes %s", address, got)
		}
	}
	for address, want := range map[string]string{
		"https://x.github.io/": "x.github.io", "https://x.s3.amazonaws.com/y": "x.s3.amazonaws.com",
		"https://paypal.com.evil.example/": "paypal.com.evil.example", "x.pages.dev": "x.pages.dev", "www.evil.example": "www.evil.example",
		// Somebody else's host below a name that many use.
		"https://evil.weebly.com/": "evil.weebly.com", "evil.weebly.com": "evil.weebly.com",
		"https://www.google.fr.evil.example/x": "www.google.fr.evil.example", "https://google.evil.example/x": "google.evil.example",
		"https://google.example/x": "google.example", "https://xgoogle.fr/x": "xgoogle.fr",
	} {
		if got := closes(address); got != want {
			t.Errorf("%s closes %q, want %q", address, got, want)
		}
	}
}

// Whatever a list says: no name that many use is closed, with and without www, by a page, by the front page or as a name.
func TestNoListClosesANameThatManyUse(t *testing.T) {
	if got := len(mostUsed()); got < 49_000 {
		t.Fatalf("there are %d of them", got)
	}
	for name := range mostUsed() {
		for _, address := range []string{name, "www." + name, "https://" + name + "/", "https://www." + name + "/a/page?x=y"} {
			if got := closes(address); got != "" {
				t.Errorf("%s closes %s", address, got)
			}
		}
	}
}
