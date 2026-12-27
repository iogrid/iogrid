package wire

import (
	"regexp"
	"slices"
	"strings"
)

// What became of a link that the visitor opens in the app.
const (
	Opened       = "opened"
	NotOfThisApp = "not_of_this_app"
	Failed       = "failed"
)

// Linked is the answer to the link with this number.
func Linked(id int, is string) []byte { return answered("link", id, is) }

func answered(what string, id int, is string) []byte {
	return write(struct {
		T  string `json:"t"`
		ID int    `json:"id"`
		Is string `json:"is"`
	}{what, id, is})
}

const maxLink = 2048 // characters

// isLink says whether a text can be a link at all: printable ASCII without a space. So it has no line break either.
func isLink(s string) bool {
	return s != "" && len(s) <= maxLink && !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' })
}

var scheme = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*):`)

// These never belong to one app, also when an app says so: they lead to the web, to files, to code, or to a program of the phone.
var notForApps = strings.Fields(`http https ws wss ftp file content intent javascript data about blob view-source
	android-app android.resource package market tel sms smsto mms mmsto mailto geo maps facetime facetime-audio
	prefs app-prefs app-settings shortcuts`)

var page = regexp.MustCompile(`(?i)^https?://[^/?#]`)

// IsPage says whether a link is the address of a page of the web. Only the phone of its owner opens one: he has its browser.
func IsPage(link string) bool { return isLink(link) && page.MatchString(link) }

// SchemeOf is the first part of a link that an app can have for itself, in small letters, or nothing.
func SchemeOf(link string) string {
	found := scheme.FindStringSubmatch(link)
	if !isLink(link) || found == nil {
		return ""
	}
	s := strings.ToLower(found[1])
	if slices.Contains(notForApps, s) || strings.HasPrefix(s, "itms") || strings.HasPrefix(s, "x-apple") || strings.HasPrefix(s, "com.apple.") {
		return ""
	}
	return s
}
