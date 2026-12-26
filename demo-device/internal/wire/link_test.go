package wire

import (
	"strings"
	"testing"
)

func TestIsPage(t *testing.T) {
	for link, want := range map[string]bool{
		"https://example.org": true, "HTTP://example.org:8080/a?b=100%#c": true, "https://example.org/" + strings.Repeat("a", maxLink-20): true,
		"https://example.org/" + strings.Repeat("a", maxLink): false,
		"": false, "example.org": false, "https:": false, "https://": false, "https:///a": false, "https://?a": false, "https://a b": false, "https://a\nb": false,
		"httpsx://a": false, "example:https://a": false, "file:///etc": false, "intent://a#Intent;scheme=https;end": false, "javascript:https://a": false,
	} {
		if got := IsPage(link); got != want {
			t.Errorf("%.80q: %v", link, got)
		}
	}
}

func TestSchemeOf(t *testing.T) {
	for link, want := range map[string]string{
		"example://connect?to=a&ask=b": "example", "Example-App+1.x:a": "example-app+1.x", "example://": "example", "example:": "example",
		"": "", "example": "", ":a": "", "1example:a": "", "-d:a": "", "exam ple:a": "", "example://a b": "", "example://a\nb": "", "exämple:a": "",
		"http://a": "", "HTTPS://a": "", "file:///etc": "", "content://a": "", "intent:#Intent;end": "", "JavaScript:a": "", "data:,a": "",
		"tel:1": "", "itms-services://a": "", "x-apple.systempreferences:a": "", "com.apple.preferences:a": "", "android-app://a": "",
	} {
		if got := SchemeOf(link); got != want {
			t.Errorf("%q: %q, not %q", link, got, want)
		}
	}
}
