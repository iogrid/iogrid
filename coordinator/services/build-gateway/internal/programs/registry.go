package programs

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/publicnet"
)

// Registry asks the registry of an image for its digest and its size, before anybody pays and before a
// computer begins. The address is one that a customer wrote. So it is reached over https only, and every
// connection, also of a redirect and of the service that gives out tokens, goes to a public address: that is
// looked at after its name was resolved.
type Registry struct{ client *http.Client }

// Image is what an order runs.
type Image struct {
	Name string // whole, with its digest: docker.io/library/busybox@sha256:...
	MiB  int    // packed; 0: the registry does not say it
	// Processor is the one that it is for. "": every computer finds its own behind the digest.
	Processor string
}

// errRegistry: the registry gives no answer that says something about the image. It may do so later.
var errRegistry = errors.New("programs: no answer of the registry")

const (
	registryWait = 20 * time.Second // for all questions about one image
	maxManifest  = 4 << 20          // as registries limit it
	dockerHub    = "docker.io"
)

// NewRegistry returns one that reaches public addresses only.
func NewRegistry() *Registry { return newRegistry(publicnet.Control, nil) }

func newRegistry(control func(network, address string, c syscall.RawConn) error, base *http.Transport) *Registry {
	if base == nil {
		base = &http.Transport{}
	}
	// No proxy: it would resolve the name itself, and nobody would look at the address.
	base.Proxy = nil
	base.DialContext = (&net.Dialer{Timeout: 5 * time.Second, Control: control}).DialContext
	base.TLSHandshakeTimeout, base.ResponseHeaderTimeout = 5*time.Second, 10*time.Second
	base.MaxResponseHeaderBytes, base.IdleConnTimeout = 64<<10, 30*time.Second
	return &Registry{&http.Client{Transport: base, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if r.URL.Scheme != "https" || len(via) > 3 {
			return errors.New("not followed")
		}
		return nil
	}}}
}

// What a registry has for a name: a list with one image for each kind of computer, or one image.
var manifestTypes = strings.Join([]string{
	"application/vnd.oci.image.index.v1+json", "application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.oci.image.manifest.v1+json", "application/vnd.docker.distribution.manifest.v2+json",
}, ", ")

type descriptor struct {
	Digest   string `json:"digest"`
	Size     int64  `json:"size"`
	Platform *struct {
		OS           string `json:"os"`
		Architecture string `json:"architecture"`
	} `json:"platform"`
}

type manifest struct {
	Manifests []descriptor `json:"manifests"`
	Config    descriptor   `json:"config"`
	Layers    []descriptor `json:"layers"`
}

var digestForm = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Find returns the image with its digest: that of its tag now, or the one that the order names. What is wrong
// with the image is a *Fault; errRegistry says that nobody knows. Without a processor it takes every one of ours that
// the image has.
func (r *Registry) Find(ctx context.Context, image, processor string) (Image, error) {
	host, repository, reference := parts(image)
	q := &question{client: r.client, base: "https://" + host + "/v2/" + repository}
	if host == dockerHub {
		q.base = "https://registry-1.docker.io/v2/" + repository
	}
	if h, port, err := net.SplitHostPort(host); err == nil && port != "443" {
		return Image{}, &Fault{"image", "is at " + h + " on port " + port + ". ioGrid reaches registries on port 443 only"}
	}
	ctx, cancel := context.WithTimeout(ctx, registryWait)
	defer cancel()

	m, digest, err := q.manifest(ctx, reference)
	if err != nil {
		return Image{}, err
	}
	wanted := processors
	if processor != "" {
		wanted = []string{processor}
	}
	none := &Fault{"image", "has no version for Linux on " + strings.Join(wanted, " or ")}
	found := Image{Name: host + "/" + repository + "@" + digest}
	if len(m.Manifests) == 0 {
		// One that does not say it is taken for what the order wants, or for what most images are.
		found.Processor = cmp.Or(q.processor(ctx, m.Config.Digest), processor, "amd64")
		switch {
		case slices.Contains(wanted, found.Processor):
			found.MiB, err = packed(m)
			return found, err
		case processor == "":
			return Image{}, none
		}
		return Image{}, &Fault{"image", "is for " + found.Processor + ", and the order wants " + processor}
	}
	var has []string
	var fault *Fault
	for _, one := range wanted {
		at := slices.IndexFunc(m.Manifests, func(d descriptor) bool {
			return d.Platform != nil && d.Platform.OS == "linux" && d.Platform.Architecture == one && digestForm.MatchString(d.Digest)
		})
		if at < 0 {
			continue
		}
		its, _, err := q.manifest(ctx, m.Manifests[at].Digest)
		mib := 0
		if err == nil {
			mib, err = packed(its)
		}
		// A bad one is left out as long as another one is good. When the registry does not answer, nobody knows.
		if bad := (*Fault)(nil); errors.As(err, &bad) {
			fault = cmp.Or(fault, bad)
			continue
		}
		if err != nil {
			return Image{}, err
		}
		// Of two the larger one: nobody knows yet which computer comes.
		has, found.MiB = append(has, one), max(found.MiB, mib)
	}
	switch len(has) {
	case 0:
		return Image{}, cmp.Or(fault, none)
	case 1:
		found.Processor = has[0]
	}
	return found, nil
}

// packed is how much a computer has to fetch for one image, in MiB.
func packed(m manifest) (int, error) {
	if len(m.Layers) == 0 {
		return 0, &Fault{"image", "is no image that a computer can run"}
	}
	bytes := int64(0)
	for _, l := range m.Layers {
		if l.Size < 0 || l.Size > 1<<40 || !digestForm.MatchString(l.Digest) {
			return 0, &Fault{"image", "is no image that a computer can run"}
		}
		bytes += l.Size
	}
	mib := int((bytes + 1<<20 - 1) >> 20)
	if mib > maxImageMiB {
		return 0, &Fault{"image", fmt.Sprintf("has %d GB, and at most %d are possible", mib>>10, maxImageMiB>>10)}
	}
	return mib, nil
}

// maxImageMiB is what a computer at home can still fetch in a sensible time.
const maxImageMiB = 40 << 10

// parts takes the name of an image apart, as Docker does: what comes first is a host only with a dot or a
// port. Without a tag it is latest.
func parts(image string) (host, repository, reference string) {
	image, reference, _ = strings.Cut(image, "@")
	if at := strings.LastIndexByte(image, ':'); at > strings.LastIndexByte(image, '/') {
		if reference == "" {
			reference = image[at+1:]
		}
		image = image[:at]
	}
	if reference == "" {
		reference = "latest"
	}
	first, rest, more := strings.Cut(image, "/")
	switch {
	case more && (strings.ContainsAny(first, ".:") || first == "localhost"):
		host, repository = first, rest
	default:
		host, repository = dockerHub, image
	}
	if host == "index.docker.io" {
		host = dockerHub
	}
	if host == dockerHub && !strings.Contains(repository, "/") {
		repository = "library/" + repository
	}
	return host, repository, reference
}

// question is all that is asked about one image, with the token that the registry gives to everybody.
type question struct {
	client *http.Client
	base   string
	token  string
}

func (q *question) manifest(ctx context.Context, reference string) (m manifest, digest string, err error) {
	raw, err := q.get(ctx, "/manifests/"+reference, manifestTypes, maxManifest)
	if err != nil {
		return m, "", err
	}
	// Counted and not believed: the computer looks for exactly these bytes.
	sum := sha256.Sum256(raw)
	digest = "sha256:" + hex.EncodeToString(sum[:])
	if strings.HasPrefix(reference, "sha256:") && digest != reference {
		return m, "", &Fault{"image", "is not what its digest says"}
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, "", &Fault{"image", "is no image that a computer can run"}
	}
	return m, digest, nil
}

// processor of an image that is for one kind of computer, "" when the registry does not say it.
func (q *question) processor(ctx context.Context, config string) string {
	if !digestForm.MatchString(config) {
		return ""
	}
	raw, err := q.get(ctx, "/blobs/"+config, "application/octet-stream", maxManifest)
	var c struct {
		Architecture string `json:"architecture"`
	}
	if err != nil || json.Unmarshal(raw, &c) != nil || !plainWord.MatchString(c.Architecture) {
		return ""
	}
	return c.Architecture
}

var plainWord = regexp.MustCompile(`^[a-z0-9_]{1,20}$`)

func (q *question) get(ctx context.Context, path, accept string, limit int64) ([]byte, error) {
	for range 2 {
		resp, err := q.ask(ctx, q.base+path, accept)
		if err != nil {
			return nil, err
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		_ = resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusOK && err == nil && int64(len(raw)) <= limit:
			return raw, nil
		case resp.StatusCode == http.StatusOK && err == nil:
			return nil, &Fault{"image", "has a description that is too long"}
		case resp.StatusCode == http.StatusUnauthorized && q.token == "":
			if err := q.login(ctx, resp.Header.Get("WWW-Authenticate")); err != nil {
				return nil, err
			}
		case resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
			return nil, notThere
		default:
			return nil, fmt.Errorf("%w: %d", errRegistry, resp.StatusCode)
		}
	}
	return nil, notThere
}

var notThere = &Fault{"image", "is not in a registry that everybody can read, or has no such tag"}

func (q *question) ask(ctx context.Context, address, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, notThere
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "iogrid")
	if q.token != "" {
		req.Header.Set("Authorization", "Bearer "+q.token)
	}
	resp, err := q.client.Do(req)
	var dns *net.DNSError
	switch {
	case errors.Is(err, publicnet.ErrNotPublic), errors.Is(err, publicnet.ErrRefusedPort), errors.As(err, &dns) && dns.IsNotFound:
		return nil, &Fault{"image", "is in a registry that cannot be reached from the internet"}
	case err != nil:
		return nil, fmt.Errorf("%w: %w", errRegistry, err)
	}
	return resp, nil
}

var challengePart = regexp.MustCompile(`([a-z]+)="([^"]*)"`)

// login gets the token that a registry gives to whoever asks, for what everybody may read.
func (q *question) login(ctx context.Context, challenge string) error {
	kind, rest, _ := strings.Cut(challenge, " ")
	if !strings.EqualFold(kind, "Bearer") {
		return notThere
	}
	said := map[string]string{}
	for _, p := range challengePart.FindAllStringSubmatch(rest, -1) {
		said[p[1]] = p[2]
	}
	realm, err := url.Parse(said["realm"])
	if err != nil || realm.Scheme != "https" || realm.Host == "" || realm.User != nil {
		return notThere
	}
	query := realm.Query()
	for _, name := range []string{"service", "scope"} {
		if said[name] != "" {
			query.Set(name, said[name])
		}
	}
	realm.RawQuery = query.Encode()
	resp, err := q.ask(ctx, realm.String(), "application/json")
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	switch raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10)); {
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		return notThere
	case err != nil, resp.StatusCode != http.StatusOK, json.Unmarshal(raw, &out) != nil:
		return fmt.Errorf("%w: no token, %d", errRegistry, resp.StatusCode)
	}
	if q.token = out.Token; q.token == "" {
		q.token = out.AccessToken
	}
	if q.token == "" || strings.ContainsAny(q.token, "\r\n") {
		return notThere
	}
	return nil
}
