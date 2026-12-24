package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// This file is the only one that can talk to a network (a test looks at the imports).

// appleHost is the only machine that this program talks to.
const appleHost = "api.appstoreconnect.apple.com"

// allowed is everything that this program can ask of Apple. True: it makes something there.
//
// A certificate of the team signs apps that people have installed, and revoking it ends them
// all at once. So nothing here can delete or change anything, and nothing can make a
// certificate or register a device. Whoever adds a line takes that promise back.
var allowed = map[string]bool{
	"GET /v1/certificates":          false,
	"GET /v1/devices":               false,
	"GET /v1/bundleIds":             false,
	"GET /v1/profiles":              false,
	"POST /v1/bundleIds":            true,
	"POST /v1/bundleIdCapabilities": true,
	"POST /v1/profiles":             true,
}

// forbidden is a request that did not leave this program.
type forbidden struct{ what string }

func (f forbidden) Error() string { return "this program does not send " + f.what }

// gate is what every request goes through last. Without mayMake it only lets reads pass.
type gate struct {
	mayMake bool
	next    http.RoundTripper
}

func (g gate) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := g.look(r); err != nil {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return nil, err
	}
	return g.next.RoundTrip(r)
}

func (g gate) look(r *http.Request) error {
	u := r.URL
	makes, known := allowed[r.Method+" "+u.Path]
	switch {
	case u.Scheme != "https" || u.Host != appleHost || r.Host != appleHost || u.User != nil:
		return forbidden{"anything to another address than https://" + appleHost}
	case !known || u.RawPath != "" || u.Opaque != "" || makes && u.RawQuery != "":
		// Not the path: it can hold the id of a device.
		return forbidden{fmt.Sprintf("a request (%.10q) that is not on its list", r.Method)}
	case makes && !g.mayMake:
		return forbidden{r.Method + " " + u.Path + " without --make"}
	}
	return nil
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
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
	// note keeps what is not for the log: Apple's own words can name a person's device.
	note func(string)
}

func newClient(p *program, key *apiKey, mayMake bool, note func(string)) *client {
	return &client{
		http: &http.Client{
			Transport: gate{mayMake, p.apple},
			Timeout:   time.Minute,
			// A redirect is then an answer like any other that is not the expected one.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		key: key, now: p.now, sleep: p.sleep, note: note,
	}
}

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
		text += ". The key may not do this: it has to be a team key with the role Admin. Or an agreement waits for the account holder"
	case r.status == http.StatusTooManyRequests:
		text += ". The key has used up its requests of this hour: try again in an hour"
	case r.status >= 500:
		text += ". That is a problem at Apple: try again later"
	case r.status < 400:
		text += ". This program expected something else and follows no redirect"
	}
	return text
}

// passing reports whether the same request may well succeed a little later.
func passing(err error) bool {
	var no *refusal
	return errors.As(err, &noAnswer{}) ||
		errors.As(err, &no) && (no.status == http.StatusTooManyRequests || no.status >= 500)
}

func isConflict(err error) bool {
	var no *refusal
	return errors.As(err, &no) && no.status == http.StatusConflict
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

// ask sends one request, once.
func (c *client) ask(ctx context.Context, method string, u *url.URL, body, into any) error {
	var content io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		content = bytes.NewReader(raw)
	}
	r, err := http.NewRequestWithContext(ctx, method, u.String(), content)
	if err != nil {
		return errors.New("this program made a request that is none")
	}
	token, err := c.key.token(c.now())
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	lost := func(err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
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
	if answer.StatusCode/100 != 2 {
		c.note(fmt.Sprintf("%s %s: %d %.20000s", method, u.Path, answer.StatusCode, raw))
		return newRefusal(answer.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		c.note(fmt.Sprintf("%s %s: %v", method, u.Path, err))
		return fmt.Errorf("the answer to %s %s is not what Apple documents", method, u.Path)
	}
	return nil
}

const tries = 6

// pause is the time before try n+1: twice as long each time, and half of it by chance, so that
// two runs do not come back at the same moment.
func pause(n int) time.Duration {
	most := time.Second << n
	return most/2 + rand.N(most/2)
}

// list reads every page of a list.
func (c *client) list(ctx context.Context, path string, query url.Values) (found, included []resource, err error) {
	query.Set("limit", "200")
	at := &url.URL{Scheme: "https", Host: appleHost, Path: path, RawQuery: query.Encode()}
	for range 100 {
		var page struct {
			Data, Included []resource
			Links          struct{ Next string }
		}
		for n := 1; ; n++ {
			err := c.ask(ctx, http.MethodGet, at, nil, &page)
			if err == nil {
				break
			}
			if !passing(err) || n == tries {
				return nil, nil, err
			}
			if err := c.sleep(ctx, pause(n)); err != nil {
				return nil, nil, err
			}
		}
		found, included = append(found, page.Data...), append(included, page.Included...)
		if page.Links.Next == "" {
			return found, included, nil
		}
		// Apple says where the next page is. The gate looks at that address like at any other.
		if at, err = at.Parse(page.Links.Next); err != nil {
			return nil, nil, fmt.Errorf("the address of the next page of %s is none", path)
		}
	}
	return nil, nil, fmt.Errorf("%s has more than 100 pages", path)
}

// create makes something and returns it. After an answer that was lost nobody knows whether it
// was made, so find looks for it before each further try; it returns nil if it is not there.
func (c *client) create(ctx context.Context, path string, body any, find func() (*resource, error)) (*resource, error) {
	at := &url.URL{Scheme: "https", Host: appleHost, Path: path}
	for n := 1; ; n++ {
		var made struct{ Data resource }
		err := c.ask(ctx, http.MethodPost, at, body, &made)
		if err == nil {
			if made.Data.ID == "" {
				return nil, fmt.Errorf("the answer to POST %s is not what Apple documents", path)
			}
			return &made.Data, nil
		}
		collides := isConflict(err) && n > 1 // perhaps with what a lost try has made
		if !passing(err) && !collides {
			return nil, err
		}
		for look := n; ; look++ {
			if err := c.sleep(ctx, pause(look)); err != nil {
				return nil, err
			}
			if there, err := find(); err != nil || there != nil {
				return there, err
			}
			if !collides {
				break
			}
			if look == tries {
				return nil, unsure{err}
			}
		}
		if n == tries {
			return nil, unsure{err}
		}
	}
}

// unsure is an error after a try of which nobody knows whether it worked.
type unsure struct{ error }

func (u unsure) Unwrap() error { return u.error }

func (u unsure) Error() string {
	return u.error.Error() + ". An earlier try may have worked all the same: before anything else run this again in some minutes"
}

// until looks until is says yes: what was made a moment ago may not be in Apple's lists yet.
func (c *client) until(ctx context.Context, what string, is func() (bool, error)) error {
	for n := 1; ; n++ {
		if yes, err := is(); err != nil || yes {
			return err
		}
		if n == tries {
			return fmt.Errorf("%s: Apple took it, but does not show it as it was ordered. Run this again in some minutes", what)
		}
		if err := c.sleep(ctx, pause(n)); err != nil {
			return err
		}
	}
}

// resource is one entry of Apple's answers, with the attributes of all kinds that we read.
type resource struct {
	Type, ID   string
	Attributes struct {
		Name, Platform, Identifier    string
		CertificateType, SerialNumber string
		DeviceClass, Status           string
		CapabilityType                string
		ProfileType, ProfileState     string
		ProfileContent                []byte
		ExpirationDate                appleTime
	}
	Relationships map[string]struct {
		Data *refs
		Meta struct{ Paging struct{ Total *int } }
	}
}

// refs are the ids that a relationship names: a list, or one entry without a list.
type refs []string

func (r *refs) UnmarshalJSON(raw []byte) error {
	type ref struct{ ID string }
	var many []ref
	if bytes.HasPrefix(raw, []byte("{")) {
		raw = append(append([]byte("["), raw...), ']')
	}
	if err := json.Unmarshal(raw, &many); err != nil {
		return err
	}
	*r = refs{}
	for _, one := range many {
		*r = append(*r, one.ID)
	}
	return nil
}

// mostRelated is how many of one relationship Apple shows, at most, beside an entry of a list.
const mostRelated = 50

// related returns the ids that r names, and whether these are all.
func (r *resource) related(name string) (ids []string, all bool, err error) {
	relation := r.Relationships[name]
	total := relation.Meta.Paging.Total
	if relation.Data == nil {
		if total != nil && *total == 0 {
			return nil, true, nil
		}
		return nil, false, fmt.Errorf("one of the %s comes without its %s, so this program cannot decide", r.Type, name)
	}
	ids = *relation.Data
	return ids, len(ids) < mostRelated && (total == nil || *total == len(ids)), nil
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
