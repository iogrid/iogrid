// Package standin stands in for the notification service of the platform in the tests. It keeps to the
// checks and to the answers of core/services/notification at commit
// 0787841c2460bfc6e0dd3bb046497086cc3d8eb6 (2026-12-31), for a caller that is the program of an
// Organization: a notice is only one that this caller has registered itself. Not here: the quotas,
// the vault, and that a mail needs time.
package standin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	netmail "net/mail"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// Token is what the service takes. It stands in TokenFile.
const Token = "the-token.of-this-pod"

// Mail is one that has arrived.
type Mail struct{ To, Type, Key, Caller, Subject, Text string }

// Service is one notification service.
type Service struct {
	URL, TokenFile string

	mu      sync.Mutex
	how     How
	types   map[string]*Type
	caller  string
	notices map[string]*kept // by key
	mails   []Mail
	calls   []string
}

// How is what goes wrong, or nothing.
type How struct {
	// Old: a service without types of its callers. It has the notice sign-in-code only.
	Old bool
	// Status refuses each call with it, before anything else. 1 breaks the connection.
	Status int
	// Puts are the refusals of the next calls that register something, one each. 0 is none.
	Puts []int
	// Silent takes a notice and breaks the connection instead of an answer.
	Silent bool
	// State and Reason are what a new notice becomes; empty: sent.
	State, Reason string
}

type kept struct {
	id, state, reason string
	request           request
	mail              Mail
}

type request struct {
	Notice string `json:"notice"`
	To     struct {
		Mail  string `json:"mail,omitempty"`
		Phone string `json:"phone,omitempty"`
	} `json:"to"`
	Language  string                     `json:"language,omitempty"`
	Values    map[string]json.RawMessage `json:"values"`
	ExpiresAt *time.Time                 `json:"expiresAt,omitempty"`
}

// New starts one that lives as long as the test.
func New(t testing.TB) *Service {
	t.Helper()
	s := &Service{TokenFile: filepath.Join(t.TempDir(), "token"), types: map[string]*Type{}, notices: map[string]*kept{}}
	if err := os.WriteFile(s.TokenFile, []byte(Token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/notices", s.post)
	mux.HandleFunc("GET /v1/notices/{id}", s.get)
	mux.HandleFunc("PUT /v1/notice-types/{name}", s.putType)
	mux.HandleFunc("PUT /v1/caller", s.rename)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.calls = append(s.calls, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/v1/"))
		switch {
		case s.how.Status == 1:
			panic(http.ErrAbortHandler)
		case s.how.Status != 0:
			w.Header().Set("Retry-After", "1")
			refuse(w, s.how.Status, words[s.how.Status], "")
		case r.Method == http.MethodPut && s.refuses(w):
		case s.how.Old && r.Method == http.MethodPut:
			http.NotFound(w, r)
		case r.Header.Get("Authorization") != "Bearer "+Token:
			refuse(w, 401, "unauthenticated", "The bearer token is missing or not accepted.")
		default:
			mux.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(server.Close)
	s.URL = server.URL
	return s
}

var words = map[int]string{401: "unauthenticated", 403: "caller-suspended", 422: "invalid-registration", 429: "quota-exceeded", 503: "unavailable"}

func (s *Service) refuses(w http.ResponseWriter) bool {
	if len(s.how.Puts) == 0 {
		return false
	}
	status := s.how.Puts[0]
	s.how.Puts = s.how.Puts[1:]
	if status != 0 {
		refuse(w, status, words[status], "")
	}
	return status != 0
}

// Set changes what goes wrong from now on.
func (s *Service) Set(h How) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.how = h
}

// Mails are those that have arrived.
func (s *Service) Mails() []Mail {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Mail(nil), s.mails...)
}

// Calls are all calls until now, as "POST notices".
func (s *Service) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

// Settle ends the notices that wait.
func (s *Service) Settle(state, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range s.notices {
		if n.state == "queued" {
			s.settle(n, state, reason)
		}
	}
}

// ForgetKeys lets the day pass for which the service knows a key.
func (s *Service) ForgetKeys() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.notices)
}

// ForgetTypes is a service that has lost what was registered.
func (s *Service) ForgetTypes() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.types)
}

func (s *Service) settle(n *kept, state, reason string) {
	n.state, n.reason = state, reason
	if state == "sent" || state == "delivered" {
		s.mails = append(s.mails, n.mail)
	}
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func refuse(w http.ResponseWriter, status int, code, message string) {
	answer(w, status, map[string]string{"error": code, "message": message})
}

func (s *Service) get(w http.ResponseWriter, _ *http.Request) {
	refuse(w, 404, "not-found", "There is no such notice.")
}

// one reads one JSON value with no field that the service does not know.
func one(w http.ResponseWriter, r *http.Request, into any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return errors.New("more than one")
	}
	return nil
}

func (s *Service) putType(w http.ResponseWriter, r *http.Request) {
	var d definition
	name := r.PathValue("name")
	if one(w, r, &d) != nil {
		refuse(w, 422, "invalid-registration", "The body is not a registration.")
		return
	}
	if name == "sign-in-code" {
		refuse(w, 422, "invalid-registration", "The platform has a notice type of this name.")
		return
	}
	raw, _ := json.Marshal(d)
	t, err := NewType(name, raw)
	if err != nil {
		refuse(w, 422, "invalid-registration", err.Error())
		return
	}
	if len(s.types) >= 50 && s.types[name] == nil {
		refuse(w, 409, "too-many-registrations", "")
		return
	}
	s.types[name] = t
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) rename(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DisplayName string `json:"displayName"`
	}
	if one(w, r, &body) != nil || body.DisplayName == "" || len(body.DisplayName) > 200 || strings.ContainsAny(body.DisplayName, "@<>\r\n") {
		refuse(w, 422, "invalid-registration", "displayName must be one line of at most 200 bytes without @, < or >.")
		return
	}
	s.caller = body.DisplayName
	w.WriteHeader(http.StatusNoContent)
}

func ulid(s string) bool {
	return len(s) == 26 && s[0] >= '0' && s[0] <= '7' && strings.Trim(strings.ToUpper(s), "0123456789ABCDEFGHJKMNPQRSTVWXYZ") == ""
}

// signInCode is the one notice that an older service has for everybody.
var signInCode = []byte(`{"credential":true,"defaultLanguage":"en",
	"values":{"code":{"type":"string","pattern":"[0-9]{6}"},"validMinutes":{"type":"integer","minimum":1,"maximum":15}},
	"texts":{"en":{"subject":"Your sign-in code","text":"Your sign-in code: {{code}}\\n\\nThe code expires in {{validMinutes}} minutes."}}}`)

// The order of the checks is the service's: a repeat comes first, so that it neither costs anything nor
// fails on the clock.
func (s *Service) post(w http.ResponseWriter, r *http.Request) {
	key := strings.ToUpper(r.Header.Get("Idempotency-Key"))
	if !ulid(key) {
		refuse(w, 422, "invalid-values", "The header Idempotency-Key must be a ULID.")
		return
	}
	var req request
	if one(w, r, &req) != nil {
		refuse(w, 422, "invalid-values", "The body is not a notice.")
		return
	}
	if req.ExpiresAt != nil {
		at := req.ExpiresAt.UTC()
		req.ExpiresAt = &at
	}
	n := s.notices[key]
	if n != nil && !same(n.request, req) {
		refuse(w, 409, "idempotency-conflict", "The Idempotency-Key was used for another request.")
		return
	}
	if n == nil {
		t := s.types[req.Notice]
		if s.how.Old {
			t = nil
			if req.Notice == "sign-in-code" {
				t, _ = NewType(req.Notice, signInCode)
			}
		}
		if t == nil {
			refuse(w, 422, "unknown-notice", "The catalogue does not hold this notice.")
			return
		}
		subject, words, err := t.Render(s.caller, req.Values)
		if err != nil {
			refuse(w, 422, "invalid-values", err.Error())
			return
		}
		if to, err := netmail.ParseAddress(req.To.Mail); err != nil || to.Name != "" || to.Address != req.To.Mail || len(req.To.Mail) > 254 ||
			strings.ContainsFunc(req.To.Mail, func(c rune) bool { return c <= ' ' || c > '~' }) {
			refuse(w, 422, "invalid-recipient", "The recipient needs a mail address or a phone number in its plain form.")
			return
		}
		limit := 7 * 24 * time.Hour
		if t.d.Credential {
			limit = 15 * time.Minute
		}
		if now := time.Now(); req.ExpiresAt == nil && t.d.Credential ||
			req.ExpiresAt != nil && (!req.ExpiresAt.After(now) || req.ExpiresAt.After(now.Add(limit))) {
			refuse(w, 422, "invalid-values", fmt.Sprintf("expiresAt must be in the future and at most %d minutes away.", int(limit.Minutes())))
			return
		}
		n = &kept{id: fmt.Sprintf("%026d", len(s.notices)+1), request: req,
			mail: Mail{To: req.To.Mail, Type: req.Notice, Key: key, Caller: s.caller, Subject: subject, Text: words}}
		s.notices[key] = n
		state := s.how.State
		if state == "" {
			state = "sent"
		}
		s.settle(n, state, s.how.Reason)
	}
	if s.how.Silent {
		panic(http.ErrAbortHandler)
	}
	body := map[string]any{"id": n.id, "state": n.state, "updatedAt": time.Now().UTC()}
	if n.reason != "" {
		body["reason"] = n.reason
	}
	answer(w, 202, body)
}

func same(a, b request) bool {
	one, _ := json.Marshal(a)
	two, _ := json.Marshal(b)
	return bytes.Equal(one, two) || reflect.DeepEqual(a, b)
}
