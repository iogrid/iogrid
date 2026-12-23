package settings

import (
	"net/url"
	"strings"
)

// Misread reports whether a URL parser takes a part of the password in addr for
// something else. A "/", "?" or "#" ends the host part of an address, so when
// the password has one that is not percent-encoded, the "@" comes after it. Such
// an address can still be a valid URL, but then the rest of the password is the
// host or the name of the database, and libraries put those into their errors.
//
// An "@" there that means itself must be written %40.
func Misread(addr string) bool {
	_, _, rest := split(addr)
	return strings.Contains(rest, "@")
}

// Host returns the host and port of an address, the part that can be logged. It
// is empty for an address that is not valid.
func Host(addr string) string {
	u, err := url.Parse(addr)
	if err != nil || Misread(addr) {
		return ""
	}
	return u.Host
}

// split returns the parts of an address as they are written there. It works
// also where url.Parse fails.
func split(addr string) (login, host, rest string) {
	if _, after, ok := strings.Cut(addr, "://"); ok {
		addr = after
	}
	if i := strings.IndexAny(addr, "/?#"); i >= 0 {
		addr, rest = addr[:i], addr[i:]
	}
	if i := strings.LastIndexByte(addr, '@'); i >= 0 {
		return addr[:i], addr[i+1:], rest
	}
	return "", addr, rest
}
