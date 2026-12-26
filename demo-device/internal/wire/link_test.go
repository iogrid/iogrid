package wire

import "testing"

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
