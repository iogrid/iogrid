package mail

import (
	"errors"
	"strings"
	"testing"
)

func TestAddress(t *testing.T) {
	for typed, want := range map[string]string{
		"kate@example.org":                        "kate@example.org",
		" Kate.O'Hara+x@Example.org\t":            "Kate.O'Hara+x@Example.org",
		"jürgen@bücher.example":                   "jürgen@bücher.example",
		"kate@例え.example":                         "kate@例え.example",
		"kate@a--b.example":                       "kate@a--b.example",
		"a!#$%&'*+-/=?^_`{|}~@example.org":        "a!#$%&'*+-/=?^_`{|}~@example.org",
		strings.Repeat("a", 242) + "@example.org": strings.Repeat("a", 242) + "@example.org",
	} {
		if got, err := Address(typed); got != want || err != nil {
			t.Errorf("%q: %q, %v", typed, got, err)
		}
	}
	for what, typed := range map[string]string{
		"nothing":                     "",
		"no domain":                   "kate",
		"an empty domain":             "kate@",
		"nobody":                      "@example.org",
		"a name":                      "Kate <kate@example.org>",
		"a name in quotes":            `"Kate" <kate@example.org>`,
		"brackets":                    "<kate@example.org>",
		"a comment":                   "kate@example.org (Kate)",
		"a comment before":            "(Kate) kate@example.org",
		"a comment with a line end":   "kate@example.org (a\r\nb)",
		"two addresses":               "kate@example.org,ann@example.org",
		"two domains":                 "kate@example.org@example.com",
		"quotes":                      `"kate"@example.org`,
		"quotes with an address":      `"kate@example.org"@example.com`,
		"a space":                     "kate x@example.org",
		"a line end":                  "kate@example.org\r\nann@example.org",
		"a line end alone":            "kate\n@example.org",
		"a line end of Unicode":       "kate\u2028@example.org",
		"NEL":                         "ka\u0085te@example.org",
		"a zero byte":                 "kate\x00@example.org",
		"DEL":                         "kate\x7f@example.org",
		"a space without a width":     "ka\u200bte@example.org",
		"a space that does not break": "ka\u00a0te@example.org",
		"a turn of the direction":     "ka\u202ete@example.org",
		"no Unicode":                  "ka\xffte@example.org",
		"a domain in brackets":        "kate@[192.0.2.1]",
		"a domain as xn--":            "kate@xn--bcher-kva.example",
		"the same with capitals":      "kate@XN--BCHER-KVA.example",
		"an xn-- that is none":        "kate@xn--a.example",
		"capitals beside a letter":    "kate@Bücher.example",
		"the Kelvin sign for a k":     "kate@\u212aate.example",
		"a domain in two characters":  "kate@bu\u0308cher.example",
		"a wide letter in the domain": "kate@ｅxample.org",
		"another dot in the domain":   "kate@example。org",
		"a mark in the domain":        "kate@exam\ufe0fple.org",
		"another mark in the domain":  "kate@exam\U000e0100ple.org",
		"a soft hyphen in the domain": "kate@exam\u00adple.org",
		"255 bytes":                   strings.Repeat("a", 243) + "@example.org",
	} {
		if got, err := Address(typed); got != "" || !errors.Is(err, ErrNotOneAddress) {
			t.Errorf("%s: %q, %v, want ErrNotOneAddress", what, got, err)
		} else if typed != "" && strings.Contains(err.Error(), typed) {
			t.Errorf("%s: the error repeats what was typed", what)
		}
	}
}
