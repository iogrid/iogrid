package filters

import (
	"slices"
	"testing"
)

func TestWhatTheOperatorOpensNoListCloses(t *testing.T) {
	open, not := OpenedBy([]string{"shop.example", "*.stars.example", "www.w.example", "https://page.example:443/x?y", "M\u00fcnchen.example", "com", "github.io", "*", "", "evil*.example", "203.0.113.7"})
	if want := []string{"com", "github.io", "*", "", "evil*.example", "203.0.113.7"}; !slices.Equal(not, want) {
		t.Errorf("open nothing: %q, want %q", not, want)
	}
	for address, want := range map[string]bool{
		"shop.example": true, "https://a.b.shop.example/x": true, "SHOP.example.": true, "x.stars.example": true, "stars.example": true,
		"w.example": true, "page.example": true, "xn--mnchen-3ya.example": true,
		"xshop.example": false, "shop.example.evil.example": false, "example": false, "": false, "a.github.io": false,
		// Ours, whatever somebody writes there.
		"iogrid.org": true, "https://build.iogrid.org/x": true, "www.openova.io": true, "iogrid.org.evil.example": false, "xiogrid.org": false,
	} {
		if got := open.Has(address); got != want {
			t.Errorf("%q is open: %v", address, got)
		}
	}
	got, err := HostsOf([]string{"https://evil.example/", "https://x.shop.example/login", "app.iogrid.org"}, 1, open)
	if err != nil || !slices.Equal(got, Hosts{"evil.example"}) {
		t.Errorf("closed are %v, %v", got, err)
	}
	if !(Opened)(nil).Has("iogrid.org") || (Opened)(nil).Has("shop.example") {
		t.Error("without the setting it is not ours alone")
	}
}
