package settings

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

const hiddenText = "[hidden]"

// minHidden is the length from which a value is hidden. A shorter one is an
// ordinary word, such as the password of a local database, and hiding it would
// make the log unreadable.
const minHidden = 8

var (
	hiddenMu sync.Mutex
	hidden   = map[string]bool{}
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
	case address:
		// NATS_URL can be a list.
		for _, one := range append([]string{value}, strings.Split(value, ",")...) {
			u, err := url.Parse(one)
			if err != nil {
				continue
			}
			if password, has := u.User.Password(); has {
				hide(password)
			} else if u.Scheme == "nats" || u.Scheme == "tls" {
				hide(u.User.Username()) // nats://<token>@host
			}
		}
	case keyed:
		if u, err := url.Parse(value); err == nil {
			hide(u.RequestURI())
		}
	}
}

// hide adds a value, and the forms it takes inside a URL and inside JSON.
func hide(value string) {
	if len(value) < minHidden {
		return
	}
	hiddenMu.Lock()
	defer hiddenMu.Unlock()
	if hidden[inJSON(value)] {
		return
	}
	userinfo := strings.TrimPrefix(url.UserPassword("", value).String(), ":")
	withComma := strings.ReplaceAll(userinfo, ",", "%2C") // see loadNATS
	for _, form := range []string{value, userinfo, withComma, url.QueryEscape(value), url.PathEscape(value)} {
		hidden[inJSON(form)] = true
	}
	// The longest first: one secret can be the beginning of another.
	forms := make([]string, 0, len(hidden))
	for form := range hidden {
		forms = append(forms, form)
	}
	slices.SortFunc(forms, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	pairs := make([]string, 0, 2*len(forms))
	for _, form := range forms {
		pairs = append(pairs, form, hiddenText)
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
