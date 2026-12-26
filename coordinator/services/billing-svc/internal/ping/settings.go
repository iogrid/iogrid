// Package ping sells tokens through Ping, the payment service
// (docs/adr/0004-paying-for-builds.md, section 7).
//
// It is the only place that knows Ping's words, and package wire below it has all of them.
// What Ping says is checked and put into the words of internal/ledger, and the ledger decides
// what becomes credit. We name one price, and how it is paid is Ping's business. Only Ping's
// test environment is read: no real money is taken.
//
// The interface is a draft of Ping's and may change.
package ping

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
)

// DefaultDir is where the files of Ping are mounted.
const DefaultDir = "/var/run/secrets/iogrid-ping"

// Settings are how this installation is connected to Ping. Without one of them it is not:
// nothing is sold, and everything else goes on.
type Settings struct {
	address   string
	wallet    string
	dir       string
	website   string
	simulated bool
}

// a public address on Solana
var walletForm = regexp.MustCompile(`^[1-9A-HJ-NP-Za-km-z]{32,44}$`)

// NewSettings checks what stands in the settings. Empty ones are fine, wrong ones are not.
//
//	address    Ping's, as in https://payments.example.com
//	wallet     the public address of the wallet that receives
//	dir        the folder with the files "token" and "events"
//	website    ours, to which a buyer comes back
//	simulated  whether a test payment, for which nobody pays, becomes test credit
func NewSettings(address, wallet, dir, website string, simulated bool) (Settings, error) {
	s := Settings{address: strings.TrimRight(address, "/"), wallet: strings.TrimSpace(wallet), dir: dir, website: strings.TrimRight(website, "/"), simulated: simulated}
	var bad []error
	if address != "" && !plainAddress(address) {
		bad = append(bad, errors.New("IOGRID_PING_URL is not an address like https://payments.example.com"))
	}
	if s.wallet != "" && !walletForm.MatchString(s.wallet) { // what it is may be the key of the wallet: nobody writes it down
		bad = append(bad, errors.New("IOGRID_PING_WALLET is not the public address of a wallet"))
	}
	if !plainAddress(website) { // others use it too, so a wrong one is only missing here
		s.website = ""
	}
	return s, errors.Join(bad...)
}

func plainAddress(s string) bool {
	u, err := url.Parse(s)
	return err == nil && safe(u) && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

// safe reports whether a call or a browser may go there: https, or this very machine in a test.
func safe(u *url.URL) bool {
	here := u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()
	return u.Host != "" && (u.Scheme == "https" || u.Scheme == "http" && here)
}

// Missing names what the connection to Ping still needs. The files are read each time, and
// one with wrong content is as good as none: they can come, change and go while the service runs.
func (s Settings) Missing() []string {
	var missing []string
	for _, setting := range [][2]string{{"IOGRID_PING_URL", s.address}, {"IOGRID_PING_WALLET", s.wallet}, {"WEB_BASE_URL", s.website}} {
		if setting[1] == "" {
			missing = append(missing, setting[0])
		}
	}
	return append(missing, s.filesOf(ledger.Shop{Address: s.address, Wallet: s.wallet}).missing()...)
}

func (s Settings) connected() bool { return len(s.Missing()) == 0 }

// broken reports whether this installation is to sell and cannot: the settings name a shop,
// and something else is missing or wrong.
func (s Settings) broken() bool { return s.address != "" && s.wallet != "" && !s.connected() }

// files are the two that belong to one shop.
type files struct{ dir, token, events string }

// filesOf names the files of a shop. "token" and "events" belong to the one that the settings
// name, or named: who takes only the address out sells nothing any more, and goes on with what
// is open. An older shop has "token-<its wallet>" and "events-<its wallet>".
func (s Settings) filesOf(shop ledger.Shop) files {
	if shop.Wallet == s.wallet && (shop.Address == s.address || s.address == "") {
		return files{s.dir, "token", "events"}
	}
	return files{s.dir, "token-" + shop.Wallet, "events-" + shop.Wallet}
}

func (f files) missing() (missing []string) {
	if _, err := f.key(); err != nil {
		missing = append(missing, "a good file "+f.token+" in IOGRID_PING_DIR")
	}
	if _, err := f.secrets(); err != nil {
		missing = append(missing, "a good file "+f.events+" in IOGRID_PING_DIR")
	}
	return missing
}

// read returns what stands in a mounted file between blanks and line ends, one or two words.
// No error says what is in it.
func (f files) read(name string, most int) ([]string, error) {
	raw, err := os.ReadFile(filepath.Join(f.dir, name))
	if err != nil {
		return nil, fmt.Errorf("ping: the file %q cannot be read", name)
	}
	if words := strings.Fields(string(raw)); len(words) >= 1 && len(words) <= most {
		return words, nil
	}
	return nil, fmt.Errorf("ping: the file %q holds nothing, or more than %d", name, most)
}

// what can stand in a header, and is long enough to be a key
var keyForm = regexp.MustCompile(`^[!-~]{16,1000}$`)

const secretPrefix = "whsec_"

// key is ours for calls to Ping.
func (f files) key() (string, error) {
	words, err := f.read(f.token, 1)
	if err != nil {
		return "", err
	}
	if !keyForm.MatchString(words[0]) || strings.HasPrefix(words[0], secretPrefix) {
		return "", fmt.Errorf("ping: what the file %q holds is no key", f.token)
	}
	return words[0], nil
}

// secrets are what Ping signs its messages with: two while one is replaced.
func (f files) secrets() (secrets [][]byte, err error) {
	words, err := f.read(f.events, 2)
	if err != nil {
		return nil, err
	}
	for _, word := range words {
		secret, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(word, secretPrefix))
		if err != nil || len(secret) < 24 || len(secret) > 64 {
			return nil, fmt.Errorf("ping: a secret in the file %q is not the base64 text of 24 to 64 bytes", f.events)
		}
		secrets = append(secrets, secret)
	}
	return secrets, nil
}
