package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	keyNames = regexp.MustCompile(`(?i)(\.(p8|p12|pfx|jks|keystore)|(^|/)(id_(rsa|dsa|ecdsa|ed25519)|\.netrc|\.env(\..+)?))$`)
	// An example of an .env file has no values, and the debug key that React Native puts
	// into every project is the same for all.
	publicNames = regexp.MustCompile(`(?i)(\.env\.(example|sample|template|dist)|(^|/)android/app/debug\.keystore)$`)
	// Both hold the numbers of iPhones. The second one is what cmd/adhoc keeps.
	profileNames = regexp.MustCompile(`(?i)\.(mobileprovision|provisionprofile)$`)
	adhocNames   = regexp.MustCompile(`(?i)(^|/)(apple-says\.txt|[^/]*adhoc-plan[^/]*\.json)$`)
	// With content, so that code which only looks for the first line is none.
	pemKey = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----\s+([A-Za-z-]+: .*\s+)*[A-Za-z0-9+/=]{32}`)
)

// An Android app has one key for all its versions, and whoever has it can make a newer one of it. So
// an order never takes it (docs/adr/0007).

// signsApps reports whether a secret of an order is such a key, or its password. build-gateway
// refuses the same ones.
func signsApps(name, value string) bool {
	name = strings.ToLower(strings.ReplaceAll(name, "_", ""))
	for _, word := range []string{"keystore", "jks", "storepassword", "keypassword"} {
		if strings.Contains(name, word) {
			return true
		}
	}
	return isKeyStore(value)
}

// isKeyStore reports whether a value is a key store in base64: one as keytool writes them today
// (PKCS #12), or an old one of Java.
func isKeyStore(value string) bool {
	value = strings.Join(strings.Fields(value[:min(len(value), 200)]), "")
	if strings.HasPrefix(value, "/u3+7Q") {
		return true
	}
	// What stands before something that is no base64 counts: the file is cut here.
	b, _ := base64.StdEncoding.DecodeString(value[:min(len(value), 64)])
	begins := func(with ...byte) bool {
		if !bytes.HasPrefix(b, with) {
			return false
		}
		b = b[len(with):]
		return true
	}
	sequence := func() bool {
		if !begins(0x30) || len(b) == 0 {
			return false
		}
		n := 1 // the length is one byte, or this says how many come
		if b[0] > 0x80 {
			n += int(b[0] & 0x7f)
		}
		b = b[min(n, len(b)):]
		return true
	}
	// PFX (RFC 7292): the version 3, and then a content of PKCS #7. Nothing else begins so.
	return sequence() && begins(2, 1, 3) && sequence() && begins(6, 9, 0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 1, 7)
}

var storePassword = regexp.MustCompile(`(?i)(store|key)[._-]?password`)

// hasStorePassword reports whether a file .properties has such a password with a value. Its form is
// that of java.util.Properties: a name ends at the first =, : or space.
func hasStorePassword(raw []byte) bool {
	for line := range strings.Lines(string(raw)) {
		line = strings.TrimSpace(line)
		i := strings.IndexAny(line, "=: \t")
		if i <= 0 || line[0] == '#' || line[0] == '!' || !storePassword.MatchString(line[:i]) {
			continue
		}
		value := strings.TrimLeft(line[i:], " \t")
		if value[0] == '=' || value[0] == ':' {
			value = strings.TrimSpace(value[1:])
		}
		if value != "" {
			return true
		}
	}
	return false
}

// token is a key that its service marks with a beginning of its own.
type token struct {
	begin, kind string
	body        string // the characters that stand behind the beginning, 16 of them or more
}

const (
	capitals = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	letters  = capitals + "abcdefghijklmnopqrstuvwxyz"
)

var tokens = []token{
	{"ghp_", "a token of GitHub", letters},
	{"gho_", "a token of GitHub", letters},
	{"ghs_", "a token of GitHub", letters},
	{"github_pat_", "a token of GitHub", letters},
	{"AKIA", "an access key of AWS", capitals},
	{"sk_live_", "a live key of Stripe", letters},
	{"rk_live_", "a live key of Stripe", letters},
	{"xoxb-", "a token of Slack", letters + "-"},
	{"xoxp-", "a token of Slack", letters + "-"},
	{"glpat-", "a token of GitLab", letters + "-_"},
	{"iog_", "an API key of ioGrid", letters},
	{"iogk_", "an API key of ioGrid", letters},
}

// in reports whether rest, which stands behind the beginning, makes a token of it. Code
// that only looks for the beginning is none.
func (t token) in(rest []byte) bool {
	n := 0
	for n < min(len(rest), 16) && strings.IndexByte(t.body, rest[n]) >= 0 {
		n++
	}
	if t.begin == "ghs_" && n < 16 && bytes.HasPrefix(rest[n:], []byte("_eyJ")) { // the newer ones: ghs_<number>_<JWT>
		return n > 0 && len(bytes.Trim(rest[:n], "0123456789")) == 0
	}
	return n == 16 && looksRandom(rest[:n])
}

const adhocList = "a list of people's iPhones, for or from cmd/adhoc"

// isAdhocPlan reports whether a file is a plan of cmd/adhoc, whatever its name is.
func isAdhocPlan(name string, raw []byte) bool {
	var plan struct {
		Devices []string
		Apps    []struct{ Identifier, Profile string }
	}
	return strings.EqualFold(path.Ext(name), ".json") && json.Unmarshal(raw, &plan) == nil &&
		len(plan.Devices) > 0 && len(plan.Apps) > 0 && plan.Apps[0].Identifier != "" && plan.Apps[0].Profile != ""
}

// looksLikeKey says what kind of key the file may be, or nothing.
func looksLikeKey(ctx context.Context, dir, name string) (string, error) {
	if keyNames.MatchString(name) && !publicNames.MatchString(name) {
		return "its name is that of a key or login", nil
	}
	if profileNames.MatchString(name) {
		return "a provisioning profile, with the numbers of iPhones", nil
	}
	if adhocNames.MatchString(name) {
		return adhocList, nil
	}
	full := filepath.Join(dir, filepath.FromSlash(name))
	info, err := os.Lstat(full)
	if err != nil || !info.Mode().IsRegular() {
		return "", err
	}
	if info.Size() <= 1<<20 {
		raw, err := os.ReadFile(full)
		if pemKey.Match(raw) {
			return "a private key", err
		}
		if isAdhocPlan(name, raw) {
			return adhocList, err
		}
		if strings.EqualFold(path.Ext(name), ".properties") && hasStorePassword(raw) {
			return "the password of a key that signs Android apps", err
		}
		return findToken(ctx, bytes.NewReader(raw), len(raw))
	}
	f, err := os.Open(full)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return findToken(ctx, f, 1<<20)
}

const (
	// textStart is how far a NUL byte is looked for: with one it is no text. Git decides
	// it in the same way.
	textStart = 8000
	// tokenRoom is more than a beginning, what has to stand behind it and the two bytes
	// before it.
	tokenRoom = 64
)

// findToken returns the kind of the first token in a text. It holds size bytes and a
// little more of it at a time.
func findToken(ctx context.Context, r io.Reader, size int) (string, error) {
	buf := make([]byte, size+2*tokenRoom)
	have, from := 0, 0
	for {
		n, err := io.ReadFull(r, buf[have:])
		end := err == io.EOF || err == io.ErrUnexpectedEOF
		if err != nil && !end {
			return "", err
		}
		have += n
		if from == 0 && bytes.IndexByte(buf[:min(have, textStart)], 0) >= 0 {
			return "", nil
		}
		if kind := tokenIn(buf[:have], from); kind != "" || end {
			return kind, nil
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		// A token may go on in the next part. The two bytes before it come along.
		copy(buf, buf[have-tokenRoom-2:have])
		have, from = tokenRoom+2, 2
	}
}

// tokenIn returns the kind of a token that begins in text at from or later.
func tokenIn(text []byte, from int) string {
	for _, t := range tokens {
		for at := from; ; {
			i := bytes.Index(text[at:], []byte(t.begin))
			if i < 0 {
				break
			}
			at += i
			rest := text[at+len(t.begin):]
			if !insideWord(text[:at]) && t.in(rest) {
				if t.begin != "AKIA" || !bytes.HasPrefix(rest[9:], []byte("EXAMPLE")) { // the one in Amazon's manuals
					return t.kind + " (" + t.begin + "...)"
				}
			}
			at += len(t.begin)
		}
	}
	return ""
}

// insideWord reports whether a name ends with before, as in "lengths_". The n of a line
// break that is written as \n is none.
func insideWord(before []byte) bool {
	n := len(before)
	if n == 0 {
		return false
	}
	if n > 1 && before[n-2] == '\\' {
		return false
	}
	c := before[n-1]
	return c == '_' || c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
}

// looksRandom tells a token from a placeholder such as xxxxxxxxxxxxxxxx or
// put-your-token-here.
func looksRandom(b []byte) bool {
	var seen [256]bool
	different, mixed := 0, false
	for _, c := range b {
		if !seen[c] {
			seen[c] = true
			different++
		}
		mixed = mixed || c >= '0' && c <= '9' || c >= 'A' && c <= 'Z'
	}
	return mixed && different >= 4
}
