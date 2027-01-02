package computer

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// What a new version has to show before this computer takes it. The whole ioGrid asks the same in the same order
// (daemon/crates/update/src/signed.rs, daemon/crates/platform-mac/src/update_host.rs), and the tests have its cases.

// A release is built with these (installer/macos/vpn/programs.sh). A program without them takes no new version.
var (
	signer     string // the public half of the key that signs our lists: Ed25519, in base64
	nextSigner string // the one after it, so that it is in every program before the first one goes
	team       string // our number at Apple
)

// notOurs: to ask again soon would change nothing. Every other reason may be gone by then.
type notOurs string

func (n notOurs) Error() string { return string(n) }

// release is the number of a version, and there is one way to write it.
type release [3]int

var releaseName = regexp.MustCompile(`^(0|[1-9][0-9]{0,4})\.(0|[1-9][0-9]{0,4})\.(0|[1-9][0-9]{0,4})$`)

func releaseOf(text string) (r release, isOne bool) {
	parts := releaseName.FindStringSubmatch(text)
	if parts == nil {
		return r, false
	}
	for i := range r {
		r[i], _ = strconv.Atoi(parts[i+1])
	}
	return r, true
}

func (r release) String() string            { return fmt.Sprintf("%d.%d.%d", r[0], r[1], r[2]) }
func (r release) isNewer(than release) bool { return slices.Compare(r[:], than[:]) > 0 }

// IsNewer compares two versions by their names. One that is none is never newer.
func IsNewer(one, than string) bool {
	a, isOne := releaseOf(one)
	b, isOther := releaseOf(than)
	return isOne && isOther && a.isNewer(b)
}

// released: our signature over the list of a version is our word that computers may take it by themselves. The version stands
// in the list because a right signature stays right for ever: under the address of a newer version, an older list would be
// the way back to a fault that is repaired. The package is not in it, because Apple sees that one later: it has to show by
// itself whose it is (unpack).
func released(list, signature []byte, keys []string, want release) error {
	if !isSigned(list, signature, keys) {
		return notOurs("its list is not signed by us")
	}
	var its struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(list, &its); err != nil {
		return notOurs("this program does not understand its list: " + err.Error())
	}
	if its.Version != want.String() {
		return notOurs("its list is that of " + its.Version)
	}
	return nil
}

func isSigned(list, signature []byte, keys []string) bool {
	sign, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(signature)))
	return err == nil && slices.ContainsFunc(keys, func(key string) bool {
		b, isOne := keyOf(key)
		return isOne && ed25519.Verify(b, list, sign)
	})
}

// keyOf: what is empty or not a key is none.
func keyOf(text string) (ed25519.PublicKey, bool) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
	return b, err == nil && len(b) == ed25519.PublicKeySize
}

// isFrom: macOS says that a package was signed by this team and accepted by Apple. Whoever makes a certificate chooses the
// name in it, also one with ends of lines and with these very words, and pkgutil prints it as it is. But it always says its own
// words too: so there is one line of each kind, and a second one means that somebody else speaks.
func isFrom(team, said string) bool {
	only := func(begin string) (its string) {
		for line := range strings.Lines(said) {
			if line = strings.TrimSpace(line); strings.HasPrefix(line, begin) {
				if its != "" {
					return ""
				}
				its = line
			}
		}
		return its
	}
	first := only("1.") // of the chain
	return team != "" &&
		strings.HasPrefix(only("Status:"), "Status: signed by a developer certificate issued by Apple") &&
		strings.HasPrefix(only("Notarization:"), "Notarization: trusted by the Apple notary service") &&
		strings.HasPrefix(first, "1. Developer ID Installer: ") && strings.HasSuffix(first, " ("+team+")")
}

// whyNot is what macOS says of a package, in its own words: a broken file, an unknown signature and a missing yes of Apple
// are three different faults, and nobody of us sees that computer. The source is the word of spctl for it.
func whyNot(said string) string {
	var says []string
	last := "nothing"
	for line := range strings.Lines(said) {
		line = strings.TrimSpace(line)
		if line != "" {
			last = line
		}
		if strings.HasPrefix(line, "Status: ") || strings.HasPrefix(line, "Notarization: ") || strings.HasPrefix(line, "source=") {
			says = append(says, line)
		}
	}
	if len(says) == 0 {
		return last
	}
	return strings.Join(says, "; ")
}

// onlyOurs is the rule for codesign: a program of this name, with a Developer ID of this team from Apple.
func onlyOurs(name, team string) string {
	return `identifier "` + name + `" and anchor apple generic` +
		` and certificate 1[field.1.2.840.113635.100.6.2.6] exists` +
		` and certificate leaf[field.1.2.840.113635.100.6.1.13] exists` +
		` and certificate leaf[subject.OU] = "` + team + `"`
}
