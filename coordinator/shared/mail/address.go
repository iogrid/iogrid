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
// log: the address alone, as it was typed, but with the letters of a domain that
// came as xn--. It refuses a name, a comment, a second address, a domain in
// brackets, more than 254 bytes, white space and control and format characters,
// and a domain that is written in neither of its two forms.
func Address(typed string) (string, error) {
	address := strings.TrimSpace(typed)
	parsed, err := mail.ParseAddress(address)
	if err != nil || parsed.Address != address ||
		strings.Contains(address, "[") || strings.ContainsFunc(address, control) {
		return "", ErrNotOneAddress
	}
	letters, ascii := Forms(address)
	if len(ascii) > 254 || (letters == ascii && !oneForm(domainOf(address))) {
		return "", ErrNotOneAddress
	}
	return letters, nil
}

// Forms returns the two forms of an address whose domain has letters outside
// ASCII: with these letters, and with the domain as DNS has it (xn--). Browsers
// and mail programs send one or the other, and both are the same mailbox. Every
// other address has one form, which is returned twice.
func Forms(address string) (letters, ascii string) {
	domain := domainOf(address)
	if oneForm(domain) {
		return address, address
	}
	inLetters, err := idna.Lookup.ToUnicode(domain)
	inASCII, err2 := idna.Lookup.ToASCII(domain)
	if err != nil || err2 != nil || (domain != inLetters && !strings.EqualFold(domain, inASCII)) {
		return address, address
	}
	before := strings.TrimSuffix(address, domain)
	return before + inLetters, before + inASCII
}

func domainOf(address string) string {
	if at := strings.LastIndex(address, "@"); at >= 0 {
		return address[at+1:]
	}
	return ""
}

// oneForm reports whether a domain has no second form: it is in ASCII and not
// xn--. It may have capitals.
func oneForm(domain string) bool {
	return !strings.ContainsFunc(domain, func(r rune) bool { return r > unicode.MaxASCII }) &&
		!strings.Contains(strings.ToLower(domain), "xn--")
}

func control(r rune) bool { return !unicode.IsGraphic(r) || unicode.IsSpace(r) }

// oneLine reports whether a text can stand in a header: without a line end and
// without another control character.
func oneLine(text string) bool {
	return !strings.ContainsFunc(text, func(r rune) bool {
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
	})
}
