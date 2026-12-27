// Package madeup is the service for the data of phones that is none: one phone, its versions in memory, the rules of
// docs/contracts/phones-v1. The tests and the trial on a real machine use it. service_test.go plays the conversations of the contract
// against it, as the real one's tests do.
package madeup

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Version is a state of the phone.
type Version struct {
	Recipe, System string
	Package        []byte
	at             time.Time
}

type opening struct {
	key, own   string // own is the checksum of it
	from       int    // the version it gets, 0 for none
	save, made int    // the last one that counts, and which version it is
	sum        string
	done       string // the body, when it is over
}

// Service is that one phone.
type Service struct {
	*httptest.Server
	Every, Ends int
	Most        int64

	mu       sync.Mutex
	versions []Version
	openings []*opening
	faults   map[string][]Fault
	calls    []string
	refused  map[string]string
}

// Fault is what happens to one call instead of what should.
type Fault struct {
	Status int           // an answer from something on the way, no JSON
	Cut    bool          // the line breaks: a body half way, else before the answer
	Lost   bool          // the call counts, and its answer is lost
	Wrong  bool          // the package that is fetched has another byte in it
	After  time.Duration // it takes so long
}

// New is a phone that was never saved.
func New() *Service {
	s := &Service{Every: 300, Ends: 600, Most: 1 << 30, faults: map[string][]Fault{}}
	s.Server = httptest.NewServer(s)
	return s
}

// Refused is what a phone has said of its apps when they were on it. nil: nothing.
func (s *Service) Refused() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refused
}

// Open is what the order of the next opening has: PHONE_DATA_URL and PHONE_KEY.
func (s *Service) Open() (address, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open(len(s.versions))
}

// OpenWith is for a version that the owner has chosen.
func (s *Service) OpenWith(version int) (address, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open(version)
}

func (s *Service) open(version int) (address, key string) {
	random := make([]byte, 32)
	_, _ = rand.Read(random)
	o := &opening{key: base64.RawURLEncoding.EncodeToString(random), from: version}
	s.openings = append(s.openings, o)
	return fmt.Sprintf("%s/v1/phones/made-up/openings/%d", s.URL, len(s.openings)), o.key
}

// Fails says what happens to the next calls of a kind ("PUT /data"), one after the other.
func (s *Service) Fails(call string, all ...Fault) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults[call] = append(s.faults[call], all...)
}

// Versions are all that were ever saved.
func (s *Service) Versions() []Version {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.versions)
}

// Keep puts a version there, as if an opening had saved it.
func (s *Service) Keep(v Version) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.versions = append(s.versions, v)
}

// Done is what the last opening has said at its end, or nothing.
func (s *Service) Done() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.openings) == 0 {
		return ""
	}
	return s.openings[len(s.openings)-1].done
}

// Calls are all calls and how they ended.
func (s *Service) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

var path = regexp.MustCompile(`^/v1/phones/made-up/openings/([0-9]+)(/[a-z]+)$`)

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	at := path.FindStringSubmatch(r.URL.Path)
	if at == nil {
		http.NotFound(w, r)
		return
	}
	number, _ := strconv.Atoi(at[1])
	call := r.Method + " " + at[2]
	var fault Fault
	s.mu.Lock()
	if all := s.faults[call]; len(all) > 0 {
		fault, s.faults[call] = all[0], all[1:]
	}
	s.mu.Unlock()
	note := func(how any) {
		s.mu.Lock()
		s.calls = append(s.calls, fmt.Sprintf("%s: %v", call, how))
		s.mu.Unlock()
	}
	if fault.After > 0 { // only who has read all hears that nobody waits any more
		raw, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(raw))
	}
	select {
	case <-time.After(fault.After):
	case <-r.Context().Done():
		note("nobody waits")
		return
	}
	switch {
	case fault.Status != 0:
		_, _ = io.Copy(io.Discard, r.Body)
		note(fault.Status)
		http.Error(w, "<html>something on the way</html>", fault.Status)
		return
	case fault.Cut && r.Method != "GET":
		_, _ = io.CopyN(io.Discard, r.Body, r.ContentLength/2)
		note("cut")
		panic(http.ErrAbortHandler)
	}
	status, body, code := s.answer(number, call, r)
	if fault.Lost {
		note("lost")
		panic(http.ErrAbortHandler)
	}
	note(strings.TrimSpace(fmt.Sprint(status, " ", code)))
	if code != "" {
		body, _ = json.Marshal(map[string]string{"error": code, "message": "The made-up service says: " + code + "."})
	}
	if status == 200 && call == "GET /data" {
		sum := sha256.Sum256(body)
		w.Header().Set("X-Iogrid-Sha256", hex.EncodeToString(sum[:]))
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		if fault.Wrong {
			body = slices.Clone(body)
			body[len(body)/2] ^= 1
		}
		if fault.Cut {
			_, _ = w.Write(body[:len(body)/2])
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

var (
	recipe  = regexp.MustCompile(`^[a-z]+-[0-9]+$`)
	system  = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*$`)
	digits  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reasons = []string{"", "too_large", "not_sent", "not_packed", "unreadable", "other_system"}
)

// Sealed puts the checksum of a package behind it, for one that a test has changed.
func Sealed(raw []byte) []byte {
	sum := sha256.Sum256(raw)
	return append(bytes.Clone(raw), sum[:]...)
}

func hash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// answer is what the contract says.
func (s *Service) answer(number int, call string, r *http.Request) (status int, body []byte, code string) {
	key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	raw := []byte(nil)
	if call != "PUT /data" { // which looks at its headers before it takes anything
		raw, _ = io.ReadAll(io.LimitReader(r.Body, 64<<10))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if number < 1 || number > len(s.openings) {
		return 401, nil, "bad_key"
	}
	o := s.openings[number-1]
	if call == "POST /begin" {
		return s.begin(number, o, key, raw)
	}
	if o.own == "" || hash([]byte(key)) != o.own || o.done != "" && (call != "POST /done" || string(raw) != o.done) {
		return 401, nil, "bad_key"
	}
	if o.done != "" {
		return 204, nil, ""
	}
	switch call {
	case "GET /data":
		switch {
		case o.save > 0:
			return 409, nil, "saved_already"
		case o.from == 0:
			return 404, nil, "no_data"
		}
		return 200, s.versions[o.from-1].Package, ""
	case "PUT /data":
		return s.put(number, o, r)
	case "POST /apps":
		var said struct {
			Refused map[string]string `json:"not_installed"`
		}
		if json.Unmarshal(raw, &said) != nil || said.Refused == nil {
			return 400, nil, "invalid_body"
		}
		if number < len(s.openings) {
			return 409, nil, "not_newest"
		}
		s.refused = said.Refused
		return 204, nil, ""
	case "POST /done":
		var said struct {
			Last *int   `json:"last_save"`
			Why  string `json:"why"`
			Apps map[string]string
		}
		if json.Unmarshal(raw, &said) != nil || said.Last == nil || !slices.Contains(reasons, said.Why) {
			return 400, nil, "invalid_body"
		}
		if number < len(s.openings) {
			return 409, nil, "not_newest"
		}
		o.done = string(raw)
		return 204, nil, ""
	}
	return 404, nil, "not_found"
}

func (s *Service) begin(number int, o *opening, key string, raw []byte) (status int, body []byte, code string) {
	var said struct {
		Sum string `json:"key_sha256"`
	}
	switch {
	case key != o.key || o.done != "":
		return 401, nil, "bad_key"
	case json.Unmarshal(raw, &said) != nil || !digits.MatchString(said.Sum):
		return 400, nil, "invalid_body"
	case o.own != "" && o.own != said.Sum:
		return 409, nil, "key_spent"
	}
	o.own = said.Sum
	answer := map[string]any{"opening": number, "data": nil, "save_every_seconds": s.Every, "end_within_seconds": s.Ends, "most_bytes": s.Most}
	if o.from > 0 {
		v := s.versions[o.from-1]
		answer["data"] = map[string]any{"version": o.from, "recipe": v.Recipe, "platform_version": v.System, "size": len(v.Package),
			"sha256": hash(v.Package), "saved_at": v.at.UTC().Format(time.RFC3339)}
	}
	body, _ = json.Marshal(answer)
	return 200, body, ""
}

func (s *Service) put(number int, o *opening, r *http.Request) (status int, body []byte, code string) {
	save, err := strconv.Atoi(r.Header.Get("X-Iogrid-Save"))
	v := Version{Recipe: r.Header.Get("X-Iogrid-Recipe"), System: r.Header.Get("X-Iogrid-Platform-Version"), at: time.Now()}
	sum := r.Header.Get("X-Iogrid-Sha256")
	switch {
	case r.ContentLength <= 0:
		return 411, nil, "length_required"
	case err != nil || save < 1 || !recipe.MatchString(v.Recipe) || !system.MatchString(v.System) || !digits.MatchString(sum):
		return 400, nil, "invalid_header"
	case r.ContentLength > s.Most:
		return 413, nil, "too_large"
	case number < len(s.openings):
		return 409, nil, "not_newest"
	case save < o.save || save == o.save && sum != o.sum:
		return 409, nil, "old_save"
	}
	s.mu.Unlock() // a slow one holds up nobody
	v.Package, err = io.ReadAll(r.Body)
	s.mu.Lock()
	switch {
	case err != nil || int64(len(v.Package)) != r.ContentLength:
		return 400, nil, "transfer_broke_off"
	case hash(v.Package) != sum:
		return 400, nil, "checksum_mismatch"
	case number < len(s.openings):
		return 409, nil, "not_newest"
	case save < o.save:
		return 409, nil, "old_save"
	case save > o.save:
		s.versions = append(s.versions, v)
		o.save, o.sum, o.made = save, sum, len(s.versions)
	}
	return 200, fmt.Appendf(nil, `{"version":%d}`, o.made), ""
}
