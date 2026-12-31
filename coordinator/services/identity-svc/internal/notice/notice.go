// Package notice hands mails to the notification service of the platform that this
// installation runs on: a sign-in code, and what a person needs to know (package
// mails). This service holds no login for a mail server then: it shows the token that
// Kubernetes signs for its own pod.
package notice

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/mail"
)

// Caller is our name in the mails of the service.
const Caller = "ioGrid"

// The notice that carries a sign-in code. An older service has one of its own for everybody. A newer one gives
// a caller of our kind only what this caller has registered, and refuses the name of its own.
const (
	theirCode = "sign-in-code"
	ourCode   = "code"
)

//go:embed code.json
var codeType []byte

const (
	// again is how long a call without an answer waits for its second try: the
	// network of a pod that has just started refuses everything for a moment.
	again = 2 * time.Second
	// readyIn limits the question whether the service is there, both tries of it.
	readyIn = 7 * time.Second
	// oneCall limits a try, and wait is how long the service may take in it to say
	// what became of the mail.
	oneCall = 12 * time.Second
	wait    = 10
)

var (
	tokenChars = regexp.MustCompile(`^[\w.-]+$`)
	wordChars  = regexp.MustCompile(`^[\w-]+$`)
)

// Client is one notification service.
type Client struct {
	address string // of its routes, ending with /
	token   string // the path of the file
	http    *http.Client
	again   time.Duration
	ours    atomic.Bool // the last code went with our own type
}

// New makes a client for the service at this address. tokenPath is where
// Kubernetes puts the token of the pod, for the audience of that service.
func New(address, tokenPath string) (*Client, error) {
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("notice: the address of the notification service must be http(s)://<host>, with nothing behind it")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxResponseHeaderBytes = 64 << 10
	return &Client{
		address: strings.TrimRight(u.String(), "/") + "/v1/", token: tokenPath, again: again,
		http: &http.Client{Transport: transport, Timeout: oneCall,
			// The token goes to this address and to no other.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

// Ready says whether the service is there and knows us, without a mail: it is asked
// for a notice that nobody has made.
func (c *Client) Ready(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, readyIn)
	defer cancel()
	got, err := c.twice(ctx, http.MethodGet, "notices/"+strings.Repeat("0", 26), "", nil)
	if err != nil {
		return err
	}
	if got.status != http.StatusNotFound || got.Error != "not-found" {
		return got.unexpected()
	}
	return nil
}

// SendCode has the code mailed. The mail says for how long it is good. No error has
// the code or the address in it.
func (c *Client) SendCode(ctx context.Context, to, code string, goodFor time.Duration) error {
	_, to = mail.Forms(to) // the service takes no letters outside ASCII, and a domain has a form without
	name := theirCode
	if c.ours.Load() {
		name = ourCode
	}
	got, err := c.sendCode(ctx, name, to, code, goodFor)
	if err == nil && got.status == http.StatusUnprocessableEntity && got.Error == "unknown-notice" {
		// It is newer than it was, older again, or it has lost our type.
		name = ourCode
		if err := c.registerCode(ctx); errors.Is(err, ErrNoTypes) {
			name = theirCode
		} else if err != nil {
			return err
		}
		c.ours.Store(name == ourCode)
		got, err = c.sendCode(ctx, name, to, code, goodFor)
	}
	switch {
	case err != nil:
		return err
	case got.status != http.StatusAccepted && got.status != http.StatusOK:
		return got.unexpected()
	case got.State == "failed":
		return fmt.Errorf("notice: the mail %s was not sent: %s", word(got.ID), word(got.Reason))
	case got.State == "queued":
		return fmt.Errorf("notice: the mail %s still waits at the notification service", word(got.ID))
	}
	return nil
}

func (c *Client) registerCode(ctx context.Context) error {
	if err := c.Call(ctx, Caller); err != nil {
		return err
	}
	return c.register(ctx, "notice-types/"+ourCode, json.RawMessage(codeType))
}

func (c *Client) sendCode(ctx context.Context, name, to, code string, goodFor time.Duration) (answer, error) {
	now := time.Now()
	body, err := json.Marshal(map[string]any{
		"notice":    name,
		"to":        map[string]string{"mail": to},
		"language":  "en",
		"values":    map[string]any{"code": code, "validMinutes": int(goodFor.Minutes())},
		"expiresAt": now.Add(goodFor).UTC().Format(time.RFC3339),
	})
	if err != nil {
		return answer{}, err
	}
	// One name for both tries, so the service sends one mail.
	return c.twice(ctx, http.MethodPost, "notices", newID(now), body)
}

// answer is what the service says; no field has something of the request in it.
type answer struct {
	status  int
	Error   string `json:"error"`
	Message string `json:"message"`
	ID      string `json:"id"`
	State   string `json:"state"`
	Reason  string `json:"reason"`
}

func (a answer) unexpected() error {
	return fmt.Errorf("notice: the notification service answers %d %s", a.status, word(a.Error))
}

// twice makes a call, and once more when there was no answer.
func (c *Client) twice(ctx context.Context, method, path, key string, body []byte) (answer, error) {
	got, err := c.once(ctx, method, path, key, body)
	if err == nil && got.status < 500 {
		return got, nil
	}
	select {
	case <-ctx.Done():
		return got, err
	case <-time.After(c.again):
	}
	return c.once(ctx, method, path, key, body)
}

func (c *Client) once(ctx context.Context, method, path, key string, body []byte) (got answer, err error) {
	token, err := c.readToken()
	if err != nil {
		return got, fmt.Errorf("%w: %w", ErrNotAsked, err)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.address+path, bytes.NewReader(body))
	if err != nil {
		return got, fmt.Errorf("%w: %w", ErrNotAsked, err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method == http.MethodPost {
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("Prefer", fmt.Sprintf("wait=%d", wait))
	}
	res, err := c.http.Do(req)
	if err != nil {
		err = fmt.Errorf("notice: no answer: %w", err)
		var broke *net.OpError
		if errors.As(err, &broke) && broke.Op == "dial" { // there was no connection yet
			err = fmt.Errorf("%w: %w", ErrNotAsked, err)
		}
		return got, err
	}
	defer func() { _ = res.Body.Close() }()
	got.status = res.StatusCode
	text, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return got, fmt.Errorf("notice: the answer breaks off: %w", err)
	}
	_ = json.Unmarshal(text, &got) // what is no answer of this service has no word in it
	return got, nil
}

// readToken reads the file for every call, because Kubernetes replaces it.
func (c *Client) readToken() (string, error) {
	text, err := os.ReadFile(c.token)
	if err != nil {
		return "", fmt.Errorf("notice: the token of this pod: %w", err)
	}
	token := strings.TrimSpace(string(text))
	if !tokenChars.MatchString(token) {
		return "", errors.New("notice: the token of this pod: the file has no token in it") // without its content
	}
	return token, nil
}

// word makes a word of the service fit for the log.
func word(s string) string {
	if len(s) <= 64 && wordChars.MatchString(s) {
		return s
	}
	return "(no word)"
}

// newID makes a ULID: ten characters for the time in milliseconds, 16 at random.
func newID(at time.Time) string {
	id := make([]byte, 10, 26)
	for i, ms := len(id)-1, at.UnixMilli(); i >= 0; i, ms = i-1, ms>>5 {
		id[i] = letters[ms&31]
	}
	random := make([]byte, 10)
	_, _ = rand.Read(random) // it never fails
	return string(base32.NewEncoding(letters).AppendEncode(id, random))
}
