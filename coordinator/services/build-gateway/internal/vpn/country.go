package vpn

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// NotOffered are the countries in which we offer no VPN, neither to a person there nor for a computer there,
// because reports of the last years say that the law forbids it or wants a permit. No lawyer has read this
// list. VPN_NOT_OFFERED_IN takes its place without a new version.
var NotOffered = []string{
	"AE", // United Arab Emirates
	"BY", // Belarus
	"CN", // China
	"IQ", // Iraq
	"IR", // Iran
	"KP", // North Korea
	"MM", // Myanmar
	"OM", // Oman
	"RU", // Russia
	"TM", // Turkmenistan
}

var country = regexp.MustCompile(`^[A-Z]{2}$`)

// Countries reads VPN_NOT_OFFERED_IN: codes of two letters with commas. Empty: NotOffered.
func Countries(setting string) ([]string, error) {
	if strings.TrimSpace(setting) == "" {
		return NotOffered, nil
	}
	var all []string
	for code := range strings.SplitSeq(setting, ",") {
		code = strings.ToUpper(strings.TrimSpace(code))
		if !country.MatchString(code) {
			return nil, fmt.Errorf("vpn: %q is no country code of two letters", code)
		}
		all = append(all, code)
	}
	return all, nil
}

// offeredIn says whether a computer in this country may be used. One that nobody knows counts as one where it
// is not allowed.
func offeredIn(code string, not []string) bool {
	return country.MatchString(code) && !slices.Contains(not, code)
}
