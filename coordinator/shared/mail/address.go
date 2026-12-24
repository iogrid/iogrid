package mail

import (
	"errors"
	"net/mail"
	"strings"
	"unicode"

	"golang.org/x/net/idna"
)

// ErrNotOneAddress is a text that is not one bare e-mail address.
var ErrNotOneAddress = errors.New("this is not one bare e-mail address")

// Address reads an e-mail address to which we send, or which somebody writes
// down for that. What it returns is the one value to count, keep, mail to and
// log: the address alone, as it was typed. It refuses a name, a comment, a second
// address, a domain in brackets, more than 254 bytes, white space and control and
// format characters, and a domain that is not written as oneForm wants it.
func Address(typed string) (string, error) {
	address := strings.TrimSpace(typed)
	parsed, err := mail.ParseAddress(address)
	if err != nil || parsed.Address != address || len(address) > 254 ||
		strings.Contains(address, "[") || strings.ContainsFunc(address, control) ||
		!oneForm(address[strings.LastIndex(address, "@")+1:]) {
		return "", ErrNotOneAddress
	}
	return address, nil
}

func control(r rune) bool { return !unicode.IsGraphic(r) || unicode.IsSpace(r) }

// oneForm reports whether a domain is written in the one form that it has. With
// letters outside ASCII that is the form of DNS, in small letters and not as
// xn--. A domain in ASCII may have capitals.
func oneForm(domain string) bool {
	ascii := !strings.ContainsFunc(domain, func(r rune) bool { return r > unicode.MaxASCII })
	if ascii && !strings.Contains(strings.ToLower(domain), "xn--") {
		return true
	}
	form, err := idna.Lookup.ToUnicode(domain)
	return err == nil && form == domain
}

// oneLine reports whether a text can stand in a header: without a line end and
// without another control character.
func oneLine(text string) bool {
	return !strings.ContainsFunc(text, func(r rune) bool {
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
	})
}
