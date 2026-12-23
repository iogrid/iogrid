package settings

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

const hiddenText = "[hidden]"

// minHidden is the length from which a value is hidden wherever it stands.
const minHidden = 8

var (
	hiddenMu sync.Mutex
	hidden   = map[string]string{} // what is replaced, and by what
	replacer atomic.Pointer[strings.Replacer]
)

// Writer returns a writer for the log that replaces every secret Load knows
// before it reaches w. It is a net under the services: libraries put whole
// addresses into their errors, with the password or the API key in them.
//
// It expects one record per Write, as slog does it.
func Writer(w io.Writer) io.Writer { return hidingWriter{w} }

type hidingWriter struct{ w io.Writer }

func (h hidingWriter) Write(p []byte) (int, error) {
	r := replacer.Load()
	if r == nil {
		return h.w.Write(p)
	}
	if _, err := io.WriteString(h.w, r.Replace(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// hideSetting hides what is secret in the value of a setting of this kind.
func hideSetting(k kind, value string) {
	switch k {
	case secret:
		hide(value)
	case servers:
		all := strings.Split(value, ",")
		for i, one := range all {
			hideAddress(k, one)
			if inPassword(all[i+1:]) {
				_, host, rest := split(one)
				hidePieces(host + rest)
			}
		}
	case address, keyed:
		hideAddress(k, value)
	}
}

// inPassword reports whether a server is followed by the rest of its password.
// A comma in a password that is not percent-encoded cuts the list there, and
// what stands before the comma is then read as a host.
func inPassword(next []string) bool {
	for _, one := range next {
		if strings.Contains(one, "://") {
			return false
		}
		if strings.Contains(one, "@") {
			return true
		}
	}
	return false
}

// hideAddress works on the text of the address and not on what url.Parse makes
// of it: an address that is not valid is quoted in an error, too.
func hideAddress(k kind, addr string) {
	login, host, rest := split(addr)
	user, password, hasPassword := strings.Cut(login, ":")
	hideIn(":", password, "@")
	switch {
	case k == keyed && hasPassword: // the user can be the API key
		replace("//", login, "@")
		hideIn("//", user, ":")
	case hasPassword: // for when "//user:" is hidden because of another setting
		hideIn("//"+user+":", password, "@")
	case k != address: // nats://<token>@host
		hideIn("//", user, "@")
	}
	if Misread(addr) { // the host is a part of the password
		if _, after, ok := strings.Cut(addr, "://"); ok {
			addr = after
		}
		replace("//", addr, "")
		misread := addr[:strings.LastIndexByte(addr, '@')]
		if _, after, ok := strings.Cut(misread, ":"); ok {
			misread = after
		}
		hide(misread)
		hidePieces(misread)
	} else if k == keyed && strings.Trim(rest, "/?#") != "" {
		replace(host, rest, "")
	}
	if k == keyed {
		hidePieces(rest)
	}
}

// hidePieces hides what stands between the separators of an address: a part of
// a password that was misread, or an API key in a path or a query.
func hidePieces(s string) {
	for _, piece := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(":/?#@&=", r) }) {
		if !ordinary(piece) {
			hide(piece)
		}
	}
}

// ordinary reports whether a password can be a word of the log itself, such as
// "postgres" or "identity-svc" on a developer's machine.
func ordinary(s string) bool {
	return len(s) < minHidden || len(s) < 2*minHidden && strings.Trim(s, "abcdefghijklmnopqrstuvwxyz-_") == ""
}

// hideIn hides a part of an address as it is written there, and decoded. An
// ordinary word is hidden only where it stands between before and after.
func hideIn(before, part, after string) {
	forms := []string{part}
	if decoded, err := url.PathUnescape(part); err == nil {
		forms = append(forms, decoded)
	}
	for _, form := range forms {
		if !ordinary(form) {
			hide(form)
		} else if form != "" {
			replace(before, form, after)
		}
	}
}

// hide hides a value wherever it stands.
func hide(value string) {
	if len(value) >= minHidden {
		replace("", value, "")
	}
}

// replace hides a value where it stands between before and after, also in the
// forms it takes inside a URL, a quoted string and JSON.
func replace(before, value, after string) {
	hiddenMu.Lock()
	defer hiddenMu.Unlock()
	if _, known := hidden[before+value+after]; known {
		return
	}
	userinfo := strings.TrimPrefix(url.UserPassword("", value).String(), ":")
	withComma := strings.ReplaceAll(userinfo, ",", "%2C") // see loadNATS
	for _, form := range []string{value, userinfo, withComma, url.QueryEscape(value), url.PathEscape(value)} {
		quoted := strconv.Quote(form)
		for _, text := range []string{form, inJSON(form), inJSON(quoted[1 : len(quoted)-1])} {
			hidden[before+text+after] = before + hiddenText + after
		}
	}
	// The longest first: one secret can be the beginning of another.
	texts := make([]string, 0, len(hidden))
	for text := range hidden {
		texts = append(texts, text)
	}
	slices.SortFunc(texts, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	pairs := make([]string, 0, 2*len(texts))
	for _, text := range texts {
		pairs = append(pairs, text, hidden[text])
	}
	replacer.Store(strings.NewReplacer(pairs...))
}

// inJSON returns s as it stands between the quotes of a log line.
func inJSON(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false) // as in slog
	if err := enc.Encode(s); err != nil {
		return s
	}
	return strings.TrimSuffix(strings.TrimPrefix(b.String(), `"`), "\"\n")
}
