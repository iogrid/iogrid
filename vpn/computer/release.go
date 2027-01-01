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

// entry is the file for a system in the list of a version.
type entry struct {
	System string `json:"system"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// entryIn finds it, if we have signed this list. The version stands in the list because a right signature stays right for
// ever: under the address of a newer version, an older list would be the way back to a fault that is repaired.
func entryIn(list, signature []byte, keys []string, want release, system string) (entry, error) {
	if !isSigned(list, signature, keys) {
		return entry{}, notOurs("its list is not signed by us")
	}
	var all struct {
		Version string  `json:"version"`
		Files   []entry `json:"files"`
	}
	if err := json.Unmarshal(list, &all); err != nil {
		return entry{}, notOurs("this program does not understand its list: " + err.Error())
	}
	if all.Version != want.String() {
		return entry{}, notOurs("its list is that of " + all.Version)
	}
	i := slices.IndexFunc(all.Files, func(e entry) bool { return e.System == system })
	if i < 0 {
		return entry{}, notOurs("there is no program for " + system + " in its list")
	}
	return all.Files[i], nil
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

// isFrom: macOS says that a package was signed by this team and accepted by Apple. It knows the chain only up to Apple, so
// nobody else can bring these lines.
func isFrom(team, said string) bool {
	has := func(begin, end string) bool {
		for line := range strings.Lines(said) {
			if line = strings.TrimSpace(line); strings.HasPrefix(line, begin) && strings.HasSuffix(line, end) {
				return true
			}
		}
		return false
	}
	return team != "" &&
		has("Status: signed by a developer certificate issued by Apple", "") &&
		has("Notarization: trusted by the Apple notary service", "") &&
		has("1. Developer ID Installer: ", " ("+team+")")
}

// whyNot is what macOS says of a package, in its own words: a broken file, an unknown signature and a missing yes of Apple
// are three different faults, and nobody of us sees that computer.
func whyNot(said string) string {
	var says []string
	last := "nothing"
	for line := range strings.Lines(said) {
		line = strings.TrimSpace(line)
		if line != "" {
			last = line
		}
		if strings.HasPrefix(line, "Status: ") || strings.HasPrefix(line, "Notarization: ") {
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
