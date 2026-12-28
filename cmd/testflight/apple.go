package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const appleHost = "https://api.appstoreconnect.apple.com"

// All that this program can ask Apple for. {id} stands for one of Apple's numbers.
var reads = map[string]bool{
	"GET /v1/apps":                                 true,
	"GET /v1/appEncryptionDeclarations":            true,
	"GET /v1/apps/{id}/appAvailabilityV2":          true,
	"GET /v1/apps/{id}/appPriceSchedule":           true,
	"GET /v1/apps/{id}/appStoreVersions":           true,
	"GET /v1/apps/{id}/betaAppLocalizations":       true,
	"GET /v1/apps/{id}/betaAppReviewDetail":        true,
	"GET /v1/apps/{id}/betaLicenseAgreement":       true,
	"GET /v1/apps/{id}/buildUploads":               true,
	"GET /v1/betaGroups":                           true,
	"GET /v1/betaGroups/{id}/betaTesters":          true,
	"GET /v1/betaTesters":                          true,
	"GET /v1/buildUploads/{id}":                    true,
	"GET /v1/builds":                               true,
	"GET /v1/builds/{id}/buildBetaDetail":          true,
	"GET /v1/bundleIds":                            true,
	"GET /v1/bundleIds/{id}/bundleIdCapabilities":  true,
	"GET /v1/bundleIds/{id}/profiles":              true,
	"GET /v1/certificates":                         true,
	"GET /v1/profiles":                             true,
	"GET /v1/profiles/{id}/certificates":           true,
	"GET /v1/users":                                true,
	"GET /v1/users/{id}/relationships/visibleApps": true,

	"GET /v2/appAvailabilities/{id}/territoryAvailabilities": true,
}

// And all that a step can change there, besides reading. Nothing here takes anything away: no
// step can revoke a certificate, delete a profile or remove a tester. It makes no certificate,
// registers no iPhone and gives nothing to the App Store.
var writes = map[string][]string{
	"look": nil,
	// Both only add: an identifier that is there keeps its name, and no capability is switched off.
	"identifiers": {"POST /v1/bundleIds", "POST /v1/bundleIdCapabilities"},
	"profiles":    {"POST /v1/profiles"},
	"upload":      {"POST /v1/buildUploads", "POST /v1/buildUploadFiles", "PATCH /v1/buildUploadFiles/{id}"},
	// The third one could also end a build for its testers. noPapers is the only one that sends it, and it does not.
	"declare": {"POST /v1/appEncryptionDeclarations", "POST /v1/appEncryptionDeclarations/{id}/relationships/builds", "PATCH /v1/builds/{id}"},
	// The last one only adds one app to the apps a team member may see, so an internal tester can be added for an app
	// that was just made. It adds nothing else to a user, takes nothing away, and changes no role.
	"invite": {"POST /v1/betaGroups", "POST /v1/betaTesters", "POST /v1/betaGroups/{id}/relationships/betaTesters",
		"POST /v1/betaGroups/{id}/relationships/builds", "POST /v1/users/{id}/relationships/visibleApps"},
}

// apple is the only way to Apple's API.
type apple struct {
	base  string
	http  *http.Client
	key   *apiKey
	step  string
	pause func(context.Context, time.Duration) error
}

func newApple(key *apiKey, step string) *apple {
	return &apple{base: appleHost, key: key, step: step, pause: sleep, http: &http.Client{
		Timeout:       time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("a redirect is not followed") },
	}}
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

var numbered = regexp.MustCompile(`^(/v[12]/[A-Za-z]+)/[A-Za-z0-9_-]{1,64}((?:/[A-Za-z]+(?:V2)?)*)$`)

// allowed says whether this step may send that.
func (a *apple) allowed(method, path string) bool {
	what := method + " " + numbered.ReplaceAllString(path, "$1/{id}$2")
	if reads[what] {
		return true
	}
	for _, w := range writes[a.step] {
		if w == what {
			return true
		}
	}
	return false
}

// refused is an answer of Apple that is no.
type refused struct {
	status int
	what   string
	text   string
}

func (r *refused) Error() string { return fmt.Sprintf("%s: %d %s", r.what, r.status, r.text) }

// do sends one request. What only reads is tried again when Apple stumbles. What changes
// something is sent once: whoever does not know whether it has arrived has to look first.
func (a *apple) do(ctx context.Context, method, path string, query url.Values, body, into any) error {
	if !a.allowed(method, path) {
		return fmt.Errorf("%s %s is not on the list of the step %s", method, path, a.step)
	}
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			return err
		}
	}
	tries := 1
	if method == http.MethodGet {
		tries = 4
	}
	for n := 1; ; n++ {
		err := a.once(ctx, method, path, query, raw, into)
		var no *refused
		if err == nil || n >= tries || errors.As(err, &no) && no.status != http.StatusTooManyRequests && no.status < 500 {
			return err
		}
		if err := a.pause(ctx, time.Duration(n)*5*time.Second); err != nil {
			return err
		}
	}
}

func (a *apple) once(ctx context.Context, method, path string, query url.Values, body []byte, into any) error {
	token, err := a.key.token(time.Now())
	if err != nil {
		return err
	}
	to := a.base + path
	if len(query) > 0 {
		to += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, to, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := a.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: no answer: %w", method, path, err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return fmt.Errorf("%s %s: the answer broke off: %w", method, path, err)
	}
	if res.StatusCode >= 300 {
		return &refused{res.StatusCode, method + " " + path, reasons(raw)}
	}
	if into == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("%s %s: the answer is no JSON of the kind that Apple describes: %w", method, path, err)
	}
	return nil
}

// reasons is what Apple says about a refusal.
func reasons(raw []byte) string {
	var said struct {
		Errors []struct{ Code, Title, Detail string }
	}
	if json.Unmarshal(raw, &said) != nil || len(said.Errors) == 0 {
		return "without a reason"
	}
	var all []string
	for _, e := range said.Errors {
		all = append(all, e.Code+": "+e.Title+" "+e.Detail)
	}
	return strings.Join(all, "; ")
}

// thing is one entry of Apple's, whatever its kind.
type thing struct {
	Type       string          `json:"type"`
	ID         string          `json:"id"`
	Attributes json.RawMessage `json:"attributes,omitempty"`
	// Relationships are the two that this program follows.
	Relationships struct {
		Territory, BuildBetaDetail struct{ Data link }
	} `json:"relationships"`
}

func (t thing) read(into any) error {
	if len(t.Attributes) == 0 {
		return nil
	}
	if err := json.Unmarshal(t.Attributes, into); err != nil {
		return fmt.Errorf("%s: its fields are not what Apple describes: %w", t.Type, err)
	}
	return nil
}

// link is how one entry names another one.
type link struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type answer struct {
	Data, Included []thing
	Links          struct{ Next string }
}

// list returns all entries. A list that goes on behind the first page is an error: a missing
// entry must never be taken for one that is not there.
func (a *apple) list(ctx context.Context, path string, query url.Values) ([]thing, error) {
	if query == nil {
		query = url.Values{}
	}
	query.Set("limit", "200")
	return a.whole(ctx, path, query)
}

// whole is list for where Apple takes no limit.
func (a *apple) whole(ctx context.Context, path string, query url.Values) ([]thing, error) {
	var found answer
	if err := a.do(ctx, http.MethodGet, path, query, nil, &found); err != nil {
		return nil, err
	}
	if found.Links.Next != "" {
		return nil, fmt.Errorf("GET %s: more than one page. This program does not read on, so it says nothing about what is missing", path)
	}
	return found.Data, nil
}

// some returns the first entries of a list that may be longer.
func (a *apple) some(ctx context.Context, path string, query url.Values, most string) ([]thing, error) {
	query.Set("limit", most)
	var found answer
	err := a.do(ctx, http.MethodGet, path, query, nil, &found)
	return found.Data, err
}

// send changes something, and returns what Apple has made of it.
func (a *apple) send(ctx context.Context, method, path string, body any) (thing, error) {
	var made struct{ Data thing }
	err := a.do(ctx, method, path, nil, map[string]any{"data": body}, &made)
	return made.Data, err
}
