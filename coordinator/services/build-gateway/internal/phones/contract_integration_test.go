//go:build integration

package phones

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/server"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// serve is the service as the machines reach it: with the limits of main, over real connections.
func (e *env) serve(s *Service) string {
	e.t.Helper()
	r := chi.NewRouter()
	r.Use(sharedserver.BodySize(server.LargerBodies))
	HTTP{Service: s}.Mount(r)
	web := httptest.NewServer(r)
	e.t.Cleanup(web.Close)
	return web.URL
}

// machine is the program of the device of one opening, as far as the data goes.
type machine struct {
	e        *env
	address  string // of the service, and then PHONE_DATA_URL without its host
	key, own string
	demo     *demos.Started
	order    string
	number   int64
}

const ownKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

// machine is there when the order of an opening has come to a Mac.
func (e *env) machine(base string, d *demos.Started) *machine {
	e.t.Helper()
	e.hold(d, demos.HoldRequest{As: demos.AsViewer, KeySHA256: hashOf(d.ViewerKey)})
	e.round(d)
	m := &machine{e: e, own: ownKey, demo: d, order: one[string](e, `SELECT order_id FROM build_gateway_demos WHERE id = $1`, d.ID)}
	job, err := e.builds.Job(bg, m.order)
	if err != nil {
		e.t.Fatal(err)
	}
	u, err := url.Parse(job.Env["PHONE_DATA_URL"])
	if err != nil || u.Host != "builds.example" || u.Scheme != "https" {
		e.t.Fatalf("PHONE_DATA_URL: %v, %v", job.Env, err)
	}
	m.address, m.key = base+u.Path, job.Secrets["PHONE_KEY"]
	m.number, _ = strconv.ParseInt(u.Path[strings.LastIndex(u.Path, "/")+1:], 10, 64)
	return m
}

type reply struct {
	status int
	body   string
	header http.Header
	err    error // it broke off
}

func (r reply) field(name string) any {
	var all map[string]any
	_ = json.Unmarshal([]byte(r.body), &all)
	return all[name]
}

func (r reply) code() string { s, _ := r.field("error").(string); return s }

func (m *machine) call(method, path, key string, headers map[string]string, body io.Reader, size int64) reply {
	m.e.t.Helper()
	req, err := http.NewRequest(method, m.address+path, body)
	if err != nil {
		m.e.t.Fatal(err)
	}
	req.ContentLength = size
	req.Header.Set("Authorization", "Bearer "+key)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return reply{err: err}
	}
	defer func() { _ = res.Body.Close() }()
	got, err := io.ReadAll(res.Body)
	return reply{res.StatusCode, string(got), res.Header, err}
}

func (m *machine) post(path, key, body string) reply {
	return m.call("POST", path, key, nil, strings.NewReader(body), int64(len(body)))
}

func (m *machine) begin() reply { return m.post("/begin", m.key, `{"key_sha256":"`+hashOf(m.own)+`"}`) }

func (m *machine) fetch() reply { return m.call("GET", "/data", m.own, nil, nil, 0) }

func asPackage(save int64, content string) map[string]string {
	return map[string]string{
		"X-Iogrid-Save": strconv.FormatInt(save, 10), "X-Iogrid-Recipe": "android-1", "X-Iogrid-Platform-Version": "34", "X-Iogrid-Sha256": hashOf(content),
	}
}

func (m *machine) save(number int64, content string) reply {
	return m.call("PUT", "/data", m.own, asPackage(number, content), strings.NewReader(content), int64(len(content)))
}

func (m *machine) done(last int64, why string) reply {
	return m.post("/done", m.own, fmt.Sprintf(`{"last_save":%d,"why":%q}`, last, why))
}

// must have this status.
func (r reply) must(t *testing.T, what string, status int, code string) reply {
	t.Helper()
	if r.err != nil || r.status != status || r.code() != code {
		t.Fatalf("%s: %d %s %v, want %d %s", what, r.status, r.body, r.err, status, code)
	}
	return r
}

// over ends the opening of a machine as its owner does it, and the Mac says that the order has ended.
func (m *machine) over() {
	m.e.t.Helper()
	if err := m.e.pod().demos.PauseOwned(bg, one[string](m.e, `SELECT link_id FROM build_gateway_demos WHERE id = $1`, m.demo.ID), nothing); err != nil {
		m.e.t.Fatal(err)
	}
}

func (m *machine) gone() {
	m.e.t.Helper()
	m.e.mac(m.order, builds.StatusCancelled)
	if err := m.e.demos().Round(bg); err != nil {
		m.e.t.Fatal(err)
	}
}

type step struct {
	Open, WithVersion int64
	Forced            bool
	Of                int64
	Call, Key         string
	Body              json.RawMessage
	Headers           map[string]string
	Package           *string
	Times, Cut        int
	Status            int
	Answer            json.RawMessage
	Got               *string
}

func (s *step) UnmarshalJSON(b []byte) error {
	type plain step
	var names struct {
		*plain
		WithVersion *int64 `json:"with_version"`
	}
	names.plain, names.WithVersion = (*plain)(s), &s.WithVersion
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields() // a step that cannot be played
	return d.Decode(&names)
}

// The conversations of the contract, over real connections. The device program plays the same ones against its stand-in.
func TestContract(t *testing.T) {
	raw, err := os.ReadFile("../../../../../docs/contracts/phones-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var all struct {
		Keys    map[string]string
		Stories []struct {
			Name  string
			Steps []step
		}
	}
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	if len(all.Stories) < 9 {
		t.Fatalf("only %d stories", len(all.Stories))
	}
	for _, story := range all.Stories {
		t.Run(story.Name, func(t *testing.T) {
			e := newEnv(t)
			e.most, e.places = 4000, 5 // one package may have a quarter of it, see shares
			p := e.android()
			base := e.serve(e.pod())
			machines, newest := map[int64]*machine{}, int64(0)
			for i, s := range story.Steps {
				if s.Open > 0 {
					if before := machines[newest]; before != nil {
						before.over()
						if !s.Forced {
							before.gone()
						}
					}
					newest = s.Open
					d, fresh, err := e.pod().Open(bg, ours, p.ID, Choice{Version: s.WithVersion, Now: s.Forced})
					if err != nil || !fresh {
						t.Fatalf("step %d: fresh %v, %v", i, fresh, err)
					}
					if machines[newest] = e.machine(base, d); machines[newest].number != newest {
						t.Fatalf("step %d: it is opening %d", i, machines[newest].number)
					}
					continue
				}
				if s.Of == 0 {
					s.Of = 1
				}
				play(t, i, machines[s.Of], s, all.Keys)
			}
		})
	}
}

func play(t *testing.T, i int, m *machine, s step, keys map[string]string) {
	t.Helper()
	method, path, ok := strings.Cut(s.Call, " ")
	key := map[string]string{"order": m.key, "own": keys["own"], "second": keys["second"], "other": strings.Repeat("C", 42) + "A"}[s.Key]
	if !ok || key == "" {
		t.Fatalf("step %d cannot be played: %+v", i, s)
	}
	body, headers := []byte(s.Body), map[string]string{}
	if s.Package != nil {
		body = []byte(strings.Repeat(*s.Package, max(1, s.Times)))
		sum := sha256.Sum256(body)
		headers["X-Iogrid-Sha256"] = hex.EncodeToString(sum[:])
	}
	for name, v := range s.Headers {
		headers[name] = v
	}
	if s.Cut > 0 {
		m.cut(path, key, headers, body, s.Cut)
		return
	}
	got := m.call(method, path, key, headers, bytes.NewReader(body), int64(len(body)))
	if got.err != nil || got.status != s.Status {
		t.Fatalf("step %d, %s with %s: %d %s %v, want %d", i, s.Call, s.Key, got.status, got.body, got.err, s.Status)
	}
	if s.Got != nil {
		sum := sha256.Sum256([]byte(*s.Got))
		if got.body != *s.Got || got.header.Get("X-Iogrid-Sha256") != hex.EncodeToString(sum[:]) || got.header.Get("Content-Length") != strconv.Itoa(len(*s.Got)) {
			t.Errorf("step %d: got %q, %v", i, got.body, got.header)
		}
	}
	if s.Answer != nil {
		var want, is any
		if err := json.Unmarshal(s.Answer, &want); err != nil {
			t.Fatal(err)
		}
		_ = json.Unmarshal([]byte(got.body), &is)
		if at := differs("", want, is); at != "" {
			t.Errorf("step %d, %s: %s in %s", i, s.Call, at, got.body)
		}
	}
}

// differs names the first field of want that is another one in is.
func differs(at string, want, is any) string {
	fields, ok := want.(map[string]any)
	if !ok {
		if want == "any" && is != nil || want == is {
			return ""
		}
		return fmt.Sprintf("%s is %v, not %v,", at, is, want)
	}
	has, ok := is.(map[string]any)
	if !ok {
		return at + " is no object"
	}
	for name, w := range fields {
		v, there := has[name]
		if !there {
			return at + "." + name + " is missing"
		}
		if d := differs(at+"."+name, w, v); d != "" {
			return d
		}
	}
	return ""
}

// cut sends a package whose connection ends after so many bytes, and waits until the service has noticed.
func (m *machine) cut(path, key string, headers map[string]string, body []byte, after int) {
	t := m.e.t
	t.Helper()
	u, _ := url.Parse(m.address + path)
	c, err := net.Dial("tcp", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	var head strings.Builder
	fmt.Fprintf(&head, "PUT %s HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nContent-Length: %d\r\n", u.Path, u.Host, key, len(body))
	for k, v := range headers {
		fmt.Fprintf(&head, "%s: %s\r\n", k, v)
	}
	if _, err := io.WriteString(c, head.String()+"\r\n"+string(body[:after])); err != nil {
		t.Fatal(err)
	}
	m.e.eventually("the package is on its way", func() bool { return m.e.onTheirWay() == 1 })
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	m.e.eventually("it is forgotten", func() bool { return m.e.onTheirWay() == 0 })
}

func (e *env) onTheirWay() int {
	return one[int](e, `SELECT count(*)::int FROM build_gateway_phone_files WHERE version IS NULL`)
}
