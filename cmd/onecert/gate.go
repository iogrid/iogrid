package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// This file is the only one that can talk to a network (a test looks at the imports).

// appleHost is the only machine that this program talks to.
const appleHost = "api.appstoreconnect.apple.com"

// list is the only address there that this program knows.
const list = "/v1/certificates"

// forbidden is a request that did not leave this program.
type forbidden struct{ what string }

func (f forbidden) Error() string { return "this program does not send " + f.what }

// gate is what every request goes through last. It lets two kinds pass: a read of the list of
// certificates, and the one order.
//
// A certificate of the team signs apps that people have installed, and revoking it ends them all
// at once. So nothing here can delete, revoke or change one. Whoever adds a kind of request takes
// that promise back.
type gate struct {
	// order is the only order that may pass, letter by letter. A look has none. It goes out
	// once: then it is gone, whatever comes back.
	order []byte
	next  http.RoundTripper
}

func (g *gate) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		var err error
		body, err = io.ReadAll(io.LimitReader(r.Body, 1<<20))
		_ = r.Body.Close()
		if err != nil {
			return nil, err
		}
	}
	if err := g.look(r, body); err != nil {
		return nil, err
	}
	r = r.Clone(r.Context())
	r.Body, r.GetBody, r.ContentLength = nil, nil, 0
	if r.Method == http.MethodPost {
		g.order = nil
		// Without GetBody, Go's own client cannot send it again behind our back.
		r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	}
	return g.next.RoundTrip(r)
}

func (g *gate) look(r *http.Request, body []byte) error {
	u := r.URL
	switch {
	case u.Scheme != "https" || u.Host != appleHost || r.Host != appleHost || u.User != nil:
		return forbidden{"anything to another address than https://" + appleHost}
	case u.Path != list || u.RawPath != "" || u.Opaque != "":
		return forbidden{fmt.Sprintf("a request (%.10q) that is not about the list of certificates", r.Method)}
	case r.Method == http.MethodGet && len(body) == 0:
		return nil
	case r.Method == http.MethodPost && u.RawQuery == "" && len(g.order) > 0 && bytes.Equal(body, g.order):
		return nil
	}
	return forbidden{fmt.Sprintf("a request (%.10q) that is neither a read nor the one order", r.Method)}
}

// carrier takes a request that passed the gate to Apple; in a test, to a stand-in.
type carrier = http.RoundTripper

// direct is the real one. It takes no proxy from the environment.
func direct() carrier {
	return &http.Transport{ForceAttemptHTTP2: true, TLSHandshakeTimeout: 15 * time.Second}
}

type client struct {
	http  *http.Client
	key   *apiKey
	order []byte // nil in a look
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
	// note keeps what is not for the log: Apple's own words can name a person.
	note func(string)
}

func newClient(p *program, key *apiKey, order []byte, note func(string)) *client {
	return &client{
		http: &http.Client{
			Transport: &gate{order, p.apple},
			Timeout:   time.Minute,
			// A redirect is then an answer like any other that is not the expected one.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		key: key, order: order, now: p.now, note: note,
		sleep: func(ctx context.Context, d time.Duration) error {
			if p.sleep(ctx, d) != nil {
				return errEnded
			}
			return nil
		},
	}
}

var errEnded = errors.New("this program was ended from outside")

// unsent is an error of a request that has not left this program.
type unsent struct{ error }

// noAnswer says that nobody knows whether Apple got the request.
type noAnswer struct{ error }

func (noAnswer) Error() string { return "Apple does not answer" }

// refusal is an answer of Apple that is not the wanted one.
type refusal struct {
	status int
	codes  []string // of Apple, each with the field that it is about
}

func (r *refusal) Error() string {
	text := fmt.Sprintf("Apple answers %d", r.status)
	if len(r.codes) > 0 {
		text += ", " + strings.Join(r.codes, ", ")
	}
	switch {
	case r.status == http.StatusUnauthorized:
		text += ". It does not accept the key: look at the issuer, the key id, the key itself and the clock of this machine"
	case r.status == http.StatusForbidden:
		text += ". The key is revoked, or it may not do this: it has to be a team key with the role Admin. Or an agreement waits for the account holder"
	case r.status == http.StatusTooManyRequests:
		text += ". The key has used up its requests of this hour"
	case r.status >= 500:
		text += ". That is a problem at Apple"
	case r.status < 400:
		text += ". This program expected something else and follows no redirect"
	}
	return text
}

// passing reports whether the same read may well succeed a little later.
func passing(err error) bool {
	var no *refusal
	return errors.As(err, &noAnswer{}) ||
		errors.As(err, &no) && (no.status == http.StatusTooManyRequests || no.status >= 500)
}

// refused reports whether it is certain that the order has made nothing: Apple itself says so
// (with a code of its own, and one of the answers that it documents for an order; a machine in between
// could say 4xx, too), or the order has never left this program.
func refused(err error) bool {
	var no *refusal
	if errors.As(err, &no) {
		return slices.Contains([]int{400, 401, 403, 409, 422, 429}, no.status) && len(no.codes) > 0
	}
	return errors.As(err, &forbidden{}) || errors.As(err, &unsent{})
}

// harmless is what of Apple's answer may stand in a public log: a code, and the name of a field.
var harmless = regexp.MustCompile(`^[A-Za-z0-9_./\[\]-]{1,120}$`)

func newRefusal(status int, raw []byte) *refusal {
	var said struct {
		Errors []struct {
			Code   string
			Source struct{ Pointer, Parameter string }
		}
	}
	_ = json.Unmarshal(raw, &said) // an outage page is no JSON
	no := &refusal{status: status}
	for _, e := range said.Errors {
		if !harmless.MatchString(e.Code) {
			continue
		}
		if where := e.Source.Pointer + e.Source.Parameter; harmless.MatchString(where) {
			e.Code += " (" + where + ")"
		}
		no.codes = append(no.codes, e.Code)
	}
	return no
}

const mostOfAnAnswer = 64 << 20

// scope is what the token of a read allows: this read and nothing else, so that Apple, too,
// refuses an order with it. Apple's documentation does not say whether an entry without the query
// is enough for a request that has one, so there is one of each kind.
func scope(u *url.URL) []string {
	entry := "GET " + u.Path
	values, query := u.Query(), []string(nil)
	for _, k := range slices.Sorted(maps.Keys(values)) {
		if !slices.Contains([]string{"limit", "cursor", "sort"}, k) { // Apple does not look at these
			query = append(query, k+"="+values.Get(k))
		}
	}
	if len(query) == 0 {
		return []string{entry}
	}
	return []string{entry, entry + "?" + strings.Join(query, "&")}
}

// ask sends one request, once.
func (c *client) ask(ctx context.Context, method string, u *url.URL, body []byte, into any) error {
	if ctx.Err() != nil {
		return unsent{errEnded}
	}
	r, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return unsent{errors.New("this program made a request that is none")}
	}
	var only []string
	if method == http.MethodGet {
		only = scope(u)
	} else {
		r.Header.Set("Content-Type", "application/json")
	}
	token, err := c.key.token(c.now(), only...)
	if err != nil {
		return unsent{err}
	}
	r.Header.Set("Authorization", "Bearer "+token)
	lost := func(err error) error {
		if ctx.Err() != nil {
			return errEnded
		}
		c.note(fmt.Sprintf("%s %s: %v", method, u.Path, err))
		return noAnswer{err}
	}
	answer, err := c.http.Do(r)
	if err != nil {
		var no forbidden
		if errors.As(err, &no) {
			return no
		}
		return lost(err)
	}
	defer func() { _ = answer.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(answer.Body, mostOfAnAnswer))
	if err != nil {
		return lost(err)
	}
	want := http.StatusOK
	if method == http.MethodPost {
		want = http.StatusCreated
	}
	if answer.StatusCode != want {
		c.note(fmt.Sprintf("%s %s: %d %.20000s", method, u.Path, answer.StatusCode, raw))
		return newRefusal(answer.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		c.note(fmt.Sprintf("%s %s: %v in %.20000s", method, u.Path, err, raw))
		return fmt.Errorf("the answer to %s %s is not what Apple documents", method, u.Path)
	}
	return nil
}

const tries = 6

// pause is the time before try n+1: twice as long each time, and half of it by chance.
func pause(n int) time.Duration {
	most := time.Second << n
	return most/2 + rand.N(most/2)
}

// certificates reads the list of all certificates of the team, whole or not at all: the one that
// is missing could be the one that matters. Whole is a list that has as many entries as Apple itself
// says, each with an id of its own.
func (c *client) certificates(ctx context.Context) ([]certificate, error) {
	for n := 1; ; n++ {
		found, total, err := c.pages(ctx)
		ids := map[string]bool{}
		for _, one := range found {
			if one.ID != "" {
				ids[one.ID] = true
			}
		}
		switch {
		case err != nil && !passing(err):
			return nil, err
		case err == nil && total == nil:
			c.note(byKind("Shown by Apple, without a number", found))
			return nil, errors.New("the list of the certificates comes without their number, so this program cannot know whether it sees all")
		case err == nil && len(found) == *total && len(ids) == *total:
			return found, nil
		case err == nil:
			err = fmt.Errorf("the list of the certificates is not whole: Apple says %d and shows %d, so this program cannot decide", *total, len(ids))
		}
		if n == tries {
			c.note(byKind("Shown by Apple the last time", found))
			return nil, err
		}
		if err := c.sleep(ctx, pause(n)); err != nil {
			return nil, err
		}
	}
}

// pages reads every page of the list once, and how many entries it has in Apple's own words.
func (c *client) pages(ctx context.Context) (found []certificate, total *int, err error) {
	query := url.Values{"fields[certificates]": {"certificateType,serialNumber,expirationDate,certificateContent"}, "limit": {"200"}}
	at := &url.URL{Scheme: "https", Host: appleHost, Path: list, RawQuery: query.Encode()}
	for range 100 {
		var page struct {
			Data  []certificate
			Links struct{ Next string }
			Meta  struct{ Paging struct{ Total *int } }
		}
		if err := c.ask(ctx, http.MethodGet, at, nil, &page); err != nil {
			return nil, nil, err
		}
		found, total = append(found, page.Data...), page.Meta.Paging.Total
		if page.Links.Next == "" {
			return found, total, nil
		}
		// Apple says where the next page is. The gate looks at that address like at any other.
		if at, err = at.Parse(page.Links.Next); err != nil {
			return nil, nil, errors.New("the address of the next page of the certificates is none")
		}
	}
	return nil, nil, errors.New("the list of the certificates has more than 100 pages")
}

// send sends the order. There is no loop here and no second call of it: see gate.
func (c *client) send(ctx context.Context) (*certificate, error) {
	var made struct{ Data certificate }
	err := c.ask(ctx, http.MethodPost, &url.URL{Scheme: "https", Host: appleHost, Path: list}, c.order, &made)
	return &made.Data, err
}

// certificate is one entry of Apple's list, with what this program reads of it.
type certificate struct {
	ID         string
	Attributes struct {
		CertificateType, SerialNumber string
		ExpirationDate                appleTime
		CertificateContent            []byte
	}
}

// appleTime is a time in one of the two forms that Apple writes.
type appleTime struct{ time.Time }

func (t *appleTime) UnmarshalJSON(raw []byte) error {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return err
	}
	var err error
	for _, form := range []string{time.RFC3339, "2006-01-02T15:04:05.999-0700"} {
		if t.Time, err = time.Parse(form, text); err == nil {
			return nil
		}
	}
	return errors.New("a time in a form that is not known")
}
