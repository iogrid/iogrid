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

// allowed is everything that this program can ask of Apple. True: it makes something there.
//
// A certificate of the team signs apps that people have installed, and revoking it ends them
// all at once. So nothing here can delete or change anything, and nothing can make a
// certificate or register a device. Whoever adds a line takes that promise back.
var allowed = map[string]bool{
	"GET /v1/certificates":                        false,
	"GET /v1/devices":                             false,
	"GET /v1/bundleIds":                           false,
	"GET /v1/bundleIds/{id}/bundleIdCapabilities": false,
	"GET /v1/profiles":                            false,
	"GET /v1/profiles/{id}/certificates":          false,
	"GET /v1/profiles/{id}/devices":               false,
	"POST /v1/bundleIds":                          true,
	"POST /v1/bundleIdCapabilities":               true,
	"POST /v1/profiles":                           true,
}

// under is the address of a list that belongs to one entry.
var under = regexp.MustCompile(`^(/v1/[A-Za-z]+)/[A-Za-z0-9-]{1,64}/([A-Za-z]+)$`)

// route is an address as allowed writes it, with {id} for the id of an entry.
func route(path string) string {
	if strings.Contains(path, "{") {
		return "" // it only looks like one
	}
	return under.ReplaceAllString(path, "$1/{id}/$2")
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
	makes, known := allowed[r.Method+" "+route(u.Path)]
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
	// took: Apple has accepted a token that can only read. plain: it has not, so the reads go
	// on with one that names no limits.
	took, plain bool
	// uncounted are the lists that came without a number of their entries that can be true.
	uncounted map[string]bool
}

func newClient(p *program, key *apiKey, mayMake bool, note func(string)) *client {
	return &client{
		http: &http.Client{
			Transport: gate{mayMake, p.apple},
			Timeout:   time.Minute,
			// A redirect is then an answer like any other that is not the expected one.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		key: key, now: p.now, note: note, uncounted: map[string]bool{},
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

// notAccepted reports whether Apple did not accept the token, or not for this.
func notAccepted(err error) bool {
	var no *refusal
	return errors.As(err, &no) && (no.status == http.StatusUnauthorized || no.status == http.StatusForbidden)
}

// isMissing reports whether Apple does not know the entry that a list belongs to.
func isMissing(err error) bool {
	var no *refusal
	return errors.As(err, &no) && no.status == http.StatusNotFound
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

// scope is what the token of a request allows. That of a read allows this read and nothing
// else, so that Apple, too, refuses every order with it; Apple knows scopes for GET only. The
// documentation does not say whether an entry without the query is enough for a request that
// has one, so there is one of each kind.
func (c *client) scope(method string, u *url.URL) []string {
	if method != http.MethodGet || c.plain {
		return nil
	}
	entries := []string{"GET " + u.Path}
	values, query := u.Query(), []string(nil)
	for _, k := range slices.Sorted(maps.Keys(values)) {
		if !slices.Contains([]string{"limit", "cursor", "sort"}, k) { // Apple does not look at these
			query = append(query, k+"="+values.Get(k))
		}
	}
	if len(query) > 0 {
		entries = append(entries, entries[0]+"?"+strings.Join(query, "&"))
	}
	return entries
}

// ask sends one request, once.
func (c *client) ask(ctx context.Context, method string, u *url.URL, body, into any) error {
	if ctx.Err() != nil {
		return unsent{errEnded}
	}
	var content io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return unsent{err}
		}
		content = bytes.NewReader(raw)
	}
	r, err := http.NewRequestWithContext(ctx, method, u.String(), content)
	if err != nil {
		return unsent{errors.New("this program made a request that is none")}
	}
	token, err := c.key.token(c.now(), c.scope(method, u)...)
	if err != nil {
		return unsent{err}
	}
	r.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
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
	status := answer.StatusCode
	orders := method == http.MethodPost
	if status/100 != 2 || orders && status != http.StatusCreated {
		c.note(fmt.Sprintf("%s %s: %d %.20000s", method, u.Path, status, raw))
	}
	switch {
	case orders && status != http.StatusCreated && status < 400:
		return odd{fmt.Errorf("the answer to POST %s is %d, and Apple documents only 201", u.Path, status)}
	case status/100 != 2:
		return newRefusal(status, raw)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		c.note(fmt.Sprintf("%s %s: %v", method, u.Path, err))
		return odd{fmt.Errorf("the answer to %s %s is not what Apple documents", method, route(u.Path))}
	}
	return nil
}

// odd is an answer that we do not understand. To an order it is no yes, whatever is in it: the
// entry that it names can be one that somebody else has made.
type odd struct{ error }

const tries = 6

// pause is the time before try n+1: twice as long each time, and half of it by chance, so that
// two runs do not come back at the same moment.
func pause(n int) time.Duration {
	most := time.Second << n
	return most/2 + rand.N(most/2)
}

// list reads a list. If it is shorter than Apple itself says, it may hide that two devices have
// one name, or that something is there. Apple may also count a new entry a moment before it shows
// it, so the list is read again before that is the end.
//
// What belongs to an entry has a list of its own. Apple can also send it along with the entry
// (include), but beside it stands "total": 0, however many there are, so nobody could see whether
// that is all.
func (c *client) list(ctx context.Context, path string, query url.Values) ([]resource, error) {
	for n := 1; ; n++ {
		found, total, err := c.pages(ctx, path, query)
		if err != nil || len(found) >= total {
			return found, err
		}
		if n == tries {
			c.saw(fmt.Sprintf("%s, which has %d entries in Apple's own words", route(path), total), found)
			return nil, fmt.Errorf("%s: Apple shows only %d of its %d entries, so this program cannot decide", route(path), len(found), total)
		}
		if err := c.sleep(ctx, pause(n)); err != nil {
			return nil, err
		}
	}
}

// saw keeps what Apple has shown, for whoever has to find out why it was not enough. Of a device
// that is only that there is one.
func (c *client) saw(what string, all []resource) {
	text := fmt.Sprintf("%s: this program was shown %d.", what, len(all))
	for _, r := range all {
		if text += fmt.Sprintf("\n  %.60q", r.Type); r.Type == "devices" {
			continue
		}
		text += fmt.Sprintf(" %.80q", r.ID)
		a := r.Attributes
		for _, one := range [][2]string{{"identifier", a.Identifier}, {"platform", a.Platform}, {"capabilityType", a.CapabilityType}, {"profileType", a.ProfileType}} {
			if one[1] != "" || one[0] == "capabilityType" && r.Type == "bundleIdCapabilities" {
				text += fmt.Sprintf(", %s %.80q", one[0], one[1])
			}
		}
	}
	c.note(text)
}

// pages reads every page of a list, and how many entries it has in Apple's own words. That is 0 if
// Apple does not say it. A list without a query is one of which Apple takes no limit: it answers
// that with 400, and shows all entries at once.
func (c *client) pages(ctx context.Context, path string, query url.Values) (found []resource, total int, err error) {
	if query != nil {
		query.Set("limit", "200")
	}
	of := route(path)
	uncounted := func(text string, about ...any) {
		if !c.uncounted[of] {
			c.uncounted[of] = true
			c.note(fmt.Sprintf(text+" So nobody can tell whether a list is whole.", about...))
		}
	}
	at := &url.URL{Scheme: "https", Host: appleHost, Path: path, RawQuery: query.Encode()}
	for range 100 {
		var page struct {
			Data  []resource
			Links struct{ Next string }
			Meta  struct{ Paging struct{ Total *int } }
		}
		for n := 1; ; n++ {
			err := c.ask(ctx, http.MethodGet, at, nil, &page)
			if !c.took && !c.plain && notAccepted(err) {
				c.plain = true
				err = c.ask(ctx, http.MethodGet, at, nil, &page)
			}
			if err == nil {
				c.took = !c.plain
				break
			}
			late := of != path && isMissing(err) // the entry is there, or nobody would ask for its list
			if !passing(err) && !late || n == tries {
				return nil, 0, err
			}
			if err := c.sleep(ctx, pause(n)); err != nil {
				return nil, 0, err
			}
		}
		found = append(found, page.Data...)
		if count := page.Meta.Paging.Total; count != nil {
			total = max(total, *count)
		} else {
			uncounted("Apple does not say how many entries %s has.", of)
		}
		if page.Links.Next == "" {
			if len(found) > total {
				uncounted("Apple says that %s has %d entries, and shows %d.", of, total, len(found))
			}
			return found, total, nil
		}
		// Apple says where the next page is. The gate looks at that address like at any other.
		if at, err = at.Parse(page.Links.Next); err != nil {
			return nil, 0, fmt.Errorf("the address of the next page of %s is none", of)
		}
		if at.Path != path {
			return nil, 0, forbidden{"a question for a next page that is not one of " + of}
		}
	}
	return nil, 0, fmt.Errorf("%s has more than 100 pages", of)
}

// onlyOnce is what Apple can hold only once, so that a second order for the same cannot make a
// second one. Of profiles nobody has written that down.
var onlyOnce = map[string]bool{"/v1/bundleIds": true, "/v1/bundleIdCapabilities": true}

// create sends an order and returns what Apple's 201 to it says was made. Nothing else is
// ours, not even what looks the same and is there right after an order without an answer:
// somebody else of the team may have made it in that second.
//
// It sends an order again when Apple has refused it for a passing reason (429), and when nobody
// knows whether it has worked only if that is onlyOnce. Before that look says whether it is
// there now. If it is, that is the end.
func (c *client) create(ctx context.Context, path string, body any, look func() (bool, error)) (*resource, error) {
	at := &url.URL{Scheme: "https", Host: appleHost, Path: path}
	maybe := false // an order has gone out of which nobody knows whether it has worked
	for n := 1; ; n++ {
		var made struct{ Data resource }
		err := c.ask(ctx, http.MethodPost, at, body, &made)
		if err == nil {
			if made.Data.ID != "" {
				return &made.Data, nil
			}
			err = odd{fmt.Errorf("the answer to POST %s names nothing that was made", path)}
		}
		maybe = maybe || !refused(err)
		end := func(why error) error {
			if maybe {
				return unsure{err, true}
			}
			return why
		}
		if n == tries || !passing(err) || maybe && !onlyOnce[path] {
			return nil, end(err)
		}
		if ended := c.sleep(ctx, pause(n)); ended != nil {
			return nil, end(ended)
		}
		if there, failed := look(); failed != nil {
			return nil, end(failed)
		} else if there {
			return nil, unsure{err, maybe}
		}
	}
}

// refused reports whether it is certain that an order has made nothing: Apple says so (4xx), or
// it has never left this program.
func refused(err error) bool {
	var no *refusal
	if errors.As(err, &no) {
		return no.status/100 == 4
	}
	return errors.As(err, &forbidden{}) || errors.As(err, &unsent{})
}

// unsure ends a run after which a person has to look at Apple's website before anybody goes on.
type unsure struct {
	error
	maybe bool // an order of this run may have worked, although no answer of Apple says so
}

func (u unsure) Unwrap() error { return u.error }

func (u unsure) Error() string {
	if !u.maybe {
		return u.error.Error()
	}
	return u.error.Error() + ". The order may have worked all the same"
}

// until looks until is says yes: what was made a moment ago may not be in Apple's lists yet.
func (c *client) until(ctx context.Context, what string, is func() (bool, error)) error {
	for n := 1; ; n++ {
		if yes, err := is(); err != nil || yes {
			return err
		}
		if n == tries {
			return fmt.Errorf("%s: Apple took it, but does not show it as it was ordered", what)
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
	// Of a profile. It has one identifier, so there is no number that could be wrong.
	Relationships struct {
		BundleID struct{ Data struct{ ID string } }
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
