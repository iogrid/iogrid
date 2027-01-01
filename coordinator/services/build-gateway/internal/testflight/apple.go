package testflight

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
)

const appleHost = "https://api.appstoreconnect.apple.com"

// calls are all that we ever ask Apple for with a customer's key; {id} stands for an ID of Apple's. Nothing here deletes,
// invites, releases or reads who is in the team.
var calls = map[string]bool{
	"GET /v1/apps":                        true,
	"GET /v1/apps/{id}/buildUploads":      true,
	"POST /v1/buildUploads":               true,
	"GET /v1/buildUploads/{id}":           true,
	"POST /v1/buildUploadFiles":           true,
	"GET /v1/buildUploadFiles/{id}":       true,
	"PATCH /v1/buildUploadFiles/{id}":     true,
	"GET /v1/builds/{id}/buildBetaDetail": true,
}

var numbered = regexp.MustCompile(`^(/v1/[A-Za-z]+)/[A-Za-z0-9_-]{1,64}((?:/[A-Za-z]+)?)$`)

func onList(method, path string) bool {
	return calls[method+" "+numbered.ReplaceAllString(path, "$1/{id}$2")]
}

// errAway: Apple does not answer, or says that it cannot answer now. A later try may go through.
var errAway = errors.New("testflight: Apple does not answer now")

// refused is a no of Apple.
type refused struct {
	status int
	codes  []string
	said   string // its own words, one line
}

func (r *refused) Error() string { return fmt.Sprintf("testflight: Apple answers %d", r.status) }

// has says whether a code of Apple's begins like this: its codes may get further parts at their end.
func (r *refused) has(start string) bool {
	for _, c := range r.codes {
		if strings.HasPrefix(c, start) {
			return true
		}
	}
	return false
}

// appleAPI is the only way to Apple.
type appleAPI struct {
	base  string
	api   *http.Client
	parts *http.Client // for the file itself: other hosts of Apple's, which never get our token
	now   func() time.Time
}

// partTakes is how long one part of a file may take.
const partTakes = 10 * time.Minute

// newApple goes to the public internet and nowhere else, whatever address Apple names for a part; control says so.
func newApple(control func(network, address string, c syscall.RawConn) error) *appleAPI {
	client := func(timeout time.Duration) *http.Client {
		return &http.Client{
			Timeout: timeout,
			// Without a proxy: it would resolve the name itself.
			Transport: &http.Transport{
				DialContext:       (&net.Dialer{Timeout: 10 * time.Second, Control: control}).DialContext,
				ForceAttemptHTTP2: true, TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: 30 * time.Second,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	return &appleAPI{base: appleHost, api: client(time.Minute), parts: client(partTakes), now: time.Now}
}

const largestAnswer = 8 << 20

// do sends one request, once. Whoever does not know whether a change has arrived has to look first. No error has the token, the
// address of a part or anything of the request in it.
func (a *appleAPI) do(ctx context.Context, k *Key, method, path string, query url.Values, body, into any) error {
	if !onList(method, path) {
		return fmt.Errorf("testflight: %s %s is not on the list of calls", method, path)
	}
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(map[string]any{"data": body}); err != nil {
			return err
		}
	}
	token, err := k.token(a.now())
	if err != nil {
		return err
	}
	to := a.base + path
	if len(query) > 0 {
		to += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, to, bytes.NewReader(raw))
	if err != nil {
		return errors.New("testflight: no request can be made of an ID of Apple's")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := a.api.Do(req)
	if err != nil {
		return awayOr(ctx)
	}
	defer func() { _ = res.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(res.Body, largestAnswer))
	switch {
	case err != nil:
		return awayOr(ctx)
	case res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500:
		return errAway
	case res.StatusCode >= 300:
		return refusal(res.StatusCode, answer)
	case into == nil:
		return nil
	}
	if json.Unmarshal(answer, into) != nil {
		return errAway // half an answer, or a page of something in between
	}
	return nil
}

// awayOr is for a request that has no answer: that is nobody's fault if it was us who hung up.
func awayOr(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errAway
}

const longestSaid = 600 // letters of Apple's words that we keep

// refusal is a no of Apple's, or errAway for a redirect or a page of something in between.
func refusal(status int, raw []byte) error {
	var body struct {
		Errors []struct{ Code, Title, Detail string }
	}
	_ = json.Unmarshal(raw, &body)
	if status < 400 || len(body.Errors) == 0 && len(bytes.TrimSpace(raw)) > 0 {
		return errAway
	}
	r := &refused{status: status} // without a reason, the number has to do
	var said []string
	for _, e := range body.Errors {
		r.codes = append(r.codes, e.Code)
		said = append(said, strings.TrimSpace(e.Title+" "+e.Detail))
	}
	r.said = archive.OneLine(strings.Join(said, " "), longestSaid)
	return r
}

type link struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

func to(kind, id string) map[string]any { return map[string]any{"data": link{kind, id}} }

// check asks for the smallest thing that the key can be used for.
func (a *appleAPI) check(ctx context.Context, k *Key) error {
	return a.do(ctx, k, http.MethodGet, "/v1/apps", url.Values{"limit": {"1"}, "fields[apps]": {"bundleId"}}, nil, nil)
}

// app returns Apple's ID of the app with this identifier, or "" if the key sees none.
func (a *appleAPI) app(ctx context.Context, k *Key, bundleID string) (string, error) {
	var found struct {
		Data []struct {
			ID         string
			Attributes struct{ BundleID string }
		}
	}
	err := a.do(ctx, k, http.MethodGet, "/v1/apps", url.Values{"filter[bundleId]": {bundleID}, "fields[apps]": {"bundleId"}, "limit": {"200"}}, nil, &found)
	for _, one := range found.Data { // the filter also finds longer ones
		if one.Attributes.BundleID == bundleID {
			return one.ID, err
		}
	}
	return "", err
}

// The states of an upload at Apple.
const (
	awaiting   = "AWAITING_UPLOAD"
	processing = "PROCESSING"
	complete   = "COMPLETE"
	broken     = "FAILED"
)

type remark struct{ Code, Description string }

// upload is one build on its way in, as Apple tells it.
type upload struct {
	ID         string
	Attributes struct {
		Version string `json:"cfBundleShortVersionString"`
		Build   string `json:"cfBundleVersion"`
		State   struct {
			State  string
			Errors []remark
		}
	}
	Relationships struct{ Build struct{ Data *link } }
}

func (u *upload) state() string { return u.Attributes.State.State }

// reasons are Apple's own words, one line.
func (u *upload) reasons() (codes []string, said string) {
	var all []string
	for _, e := range u.Attributes.State.Errors {
		codes = append(codes, e.Code)
		all = append(all, strings.TrimSpace(e.Description))
	}
	return codes, archive.OneLine(strings.Join(all, " "), longestSaid)
}

func (a *appleAPI) upload(ctx context.Context, k *Key, id string) (*upload, error) {
	var found struct{ Data upload }
	if err := a.do(ctx, k, http.MethodGet, "/v1/buildUploads/"+id, url.Values{"include": {"build"}}, nil, &found); err != nil {
		return nil, err
	}
	return &found.Data, nil
}

// other returns an upload of the same version and build number that is through, or that Apple is looking at: a number can be
// used once. One that failed, or that never got its file, counts for nothing.
func (a *appleAPI) other(ctx context.Context, k *Key, app, version, build string) (bool, error) {
	var found struct{ Data []upload }
	err := a.do(ctx, k, http.MethodGet, "/v1/apps/"+app+"/buildUploads", url.Values{
		"filter[cfBundleShortVersionString]": {version}, "filter[cfBundleVersion]": {build}, "filter[platform]": {"IOS"}, "limit": {"200"}}, nil, &found)
	for i := range found.Data {
		u := &found.Data[i]
		if u.Attributes.Version == version && u.Attributes.Build == build && (u.state() == processing || u.state() == complete) {
			return true, err
		}
	}
	return false, err
}

// part is one piece of the file, and where Apple wants it.
type part struct {
	Method, URL    string
	Offset, Length int64
	RequestHeaders []struct{ Name, Value string }
}

type uploadFile struct {
	ID         string
	Attributes struct{ UploadOperations []part }
}

// reserve tells Apple which build is to come and how large it is. Both IDs are to be written down before a byte is sent.
func (a *appleAPI) reserve(ctx context.Context, k *Key, app, version, build string, size int64) (id string, f uploadFile, err error) {
	var up struct{ Data link }
	if err := a.do(ctx, k, http.MethodPost, "/v1/buildUploads", nil, map[string]any{
		"type":          "buildUploads",
		"attributes":    map[string]string{"cfBundleShortVersionString": version, "cfBundleVersion": build, "platform": "IOS"},
		"relationships": map[string]any{"app": to("apps", app)},
	}, &up); err != nil {
		return "", uploadFile{}, err
	}
	var at struct{ Data uploadFile }
	if err := a.do(ctx, k, http.MethodPost, "/v1/buildUploadFiles", nil, map[string]any{
		"type":          "buildUploadFiles",
		"attributes":    map[string]any{"assetType": "ASSET", "fileName": "app.ipa", "fileSize": size, "uti": "com.apple.ipa"},
		"relationships": map[string]any{"buildUpload": to("buildUploads", up.Data.ID)},
	}, &at); err != nil {
		return "", uploadFile{}, err
	}
	return up.Data.ID, at.Data, nil
}

// file asks again for the parts of a file that has been reserved.
func (a *appleAPI) file(ctx context.Context, k *Key, id string) (uploadFile, error) {
	var at struct{ Data uploadFile }
	err := a.do(ctx, k, http.MethodGet, "/v1/buildUploadFiles/"+id, nil, nil, &at)
	return at.Data, err
}

// commit says that all parts are there. From here on Apple has the build.
func (a *appleAPI) commit(ctx context.Context, k *Key, file, md5 string) error {
	return a.do(ctx, k, http.MethodPatch, "/v1/buildUploadFiles/"+file, nil, map[string]any{
		"type": "buildUploadFiles", "id": file,
		"attributes": map[string]any{"uploaded": true, "sourceFileChecksums": map[string]any{
			"file": map[string]string{"hash": md5, "algorithm": "MD5"}}},
	}, nil)
}

// testing is how a build stands for testers, in Apple's word.
func (a *appleAPI) testing(ctx context.Context, k *Key, build string) (string, error) {
	var found struct {
		Data struct {
			Attributes struct{ InternalBuildState string }
		}
	}
	err := a.do(ctx, k, http.MethodGet, "/v1/builds/"+build+"/buildBetaDetail", nil, nil, &found)
	return found.Data.Attributes.InternalBuildState, err
}

// covers wants each byte of the file in exactly one part.
func covers(parts []part, size int64) bool {
	var at int64
	for _, p := range parts {
		where, err := url.Parse(p.URL)
		if err != nil || where.Scheme != "https" || where.Host == "" || p.Offset != at || p.Length <= 0 || p.Length > size-at {
			return false
		}
		at += p.Length
	}
	return at == size && size > 0
}

// errPart: Apple does not take this part at the address that it named. A new reservation has new addresses.
var errPart = errors.New("testflight: Apple does not take a part of the file")

// put sends one part. The same part twice is the same part, so it may be sent again.
func (a *appleAPI) put(ctx context.Context, p part, content io.Reader) error {
	req, err := http.NewRequestWithContext(ctx, p.Method, p.URL, content)
	if err != nil {
		return errPart
	}
	req.ContentLength = p.Length
	for _, h := range p.RequestHeaders {
		req.Header.Set(h.Name, h.Value)
	}
	res, err := a.parts.Do(req)
	if err != nil {
		return awayOr(ctx)
	}
	defer func() { _ = res.Body.Close() }()
	switch {
	case res.StatusCode < 300:
		return nil
	case res.StatusCode == http.StatusRequestTimeout || res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500:
		return errAway
	}
	return errPart
}
