// Package control asks build-gateway who has a demo, and tells it what this pod sees of it.
package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/fault"
)

// Why a demo ends, as far as this service can see it. The other reasons are build-gateway's.
const (
	EndedByVisitor = "ended_by_visitor"
	Left           = "left"
	Idle           = "idle"
	DeviceLost     = "device_lost"
)

const (
	AsViewer = "viewer"
	AsDevice = "device"
	// AsReturning is said between the pods alone: a device with the key to come back with.
	AsReturning = "device-again"
)

var (
	ErrUnknown = errors.New("no such demo, or the wrong key")
	ErrSpent   = errors.New("the demo has its device already")
	// ErrLost: another pod has the demo by now, and this one must drop it.
	ErrLost = errors.New("another pod has the demo")
	// ErrField: build-gateway is one of before (it was rolled back), and does not know a field of the call.
	ErrField = errors.New("build-gateway does not know a field of this call")
)

const errAway = fault.Away("it cannot answer just now")

// Request is demos.HoldRequest of build-gateway, where the fields are explained.
type Request struct {
	Relay     string `json:"relay"`
	Epoch     int64  `json:"epoch"`
	As        string `json:"as,omitempty"`
	KeySHA256 string `json:"key_sha256,omitempty"`
	Viewer    bool   `json:"viewer,omitempty"`
	Device    bool   `json:"device,omitempty"`
	Picture   bool   `json:"picture,omitempty"`
	End       string `json:"end,omitempty"`
	Release   bool   `json:"release,omitempty"`
	// These two only go to a build-gateway whose Answer has Returns.
	AgainSHA256 string `json:"again_sha256,omitempty"`
	Gaps        []Gap  `json:"gaps,omitempty"`
}

// Gap is demos.Gap: a time in which nobody could use the phone, because the line of its machine was broken.
type Gap struct {
	From  time.Time  `json:"from"`
	Until *time.Time `json:"until,omitempty"` // nil: it is away
}

// State is where the demo stands, as the visitor reads it.
type State struct {
	State   string `json:"state"`
	App     string `json:"app"`
	Reason  string `json:"reason,omitempty"`
	Place   int    `json:"place,omitempty"`
	Machine bool   `json:"machine,omitempty"`
	Builds  *int   `json:"builds_before,omitempty"`
	// NoneCan: no connected computer can run his phone. CouldRun says what kind of one could.
	NoneCan  bool   `json:"none_can,omitempty"`
	CouldRun string `json:"could_run,omitempty"`
	Tells    bool   `json:"tells,omitempty"` // somebody gets a mail when it begins
	Waited   int    `json:"waited_seconds"`
	UpTo     int    `json:"start_up_to_seconds,omitempty"`
	Away     int    `json:"away_seconds,omitempty"` // 0: a closed page ends nothing
	// Platform is that of the phone. An older build-gateway does not say it.
	Platform string `json:"platform,omitempty"`
	// IdleSeconds is after how long without a touch the phone ends by itself. The page tells it whom that concerns.
	IdleSeconds int `json:"idle_seconds,omitempty"`
}

// Of State.
const (
	Waiting = "waiting" // no Mac has it yet
	Running = "running" // it has shown its picture
	Ended   = "ended"
)

// Answer is demos.HoldAnswer of build-gateway.
type Answer struct {
	Mine         bool   `json:"mine"`
	Epoch        int64  `json:"epoch"`
	Holder       string `json:"holder"`
	State        State  `json:"state"`
	IdleSeconds  int    `json:"idle_seconds"` // 0: nobody has to touch it
	LeaseSeconds int    `json:"lease_seconds"`

	// About a device whose line broke. An older build-gateway says none of it, and then it cannot
	// come back.
	Returns   bool       `json:"returns"`    // it may
	Had       bool       `json:"had"`        // the demo has one, and build-gateway knows its second key
	Again     bool       `json:"again"`      // this key was that one
	Before    string     `json:"before"`     // the pod that had the demo until now
	AwaySince *time.Time `json:"away_since"` // the device is on its way to this pod since then

	// EndsInSeconds is there when build-gateway will end the phone soon, with EndsWhy as the reason.
	EndsInSeconds *int   `json:"ends_in_seconds"`
	EndsWhy       string `json:"ends_why"`

	Direct bool     `json:"direct"` // visitor and device may look for a direct way
	Stun   []string `json:"stun"`   // with these servers, host:port
}

// Hash is the form in which a key goes to build-gateway.
func Hash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// Client calls build-gateway.
type Client struct {
	url, token string
	http       *http.Client
}

// New makes a Client for the address of build-gateway inside the cluster.
func New(address, token string) (*Client, error) {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("the address of build-gateway is not one of the form http://host:port")
	}
	return &Client{url: strings.TrimSuffix(address, "/"), token: token, http: &http.Client{
		Timeout: 5 * time.Second,
		// The answer to a call with a token is never somewhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// Hold takes, renews or ends the lease of a demo.
func (c *Client) Hold(ctx context.Context, id string, req Request) (*Answer, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+"/internal/v1/demos/"+url.PathEscape(id)+"/hold", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+c.token)
	r.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(r)
	if err != nil {
		return nil, fmt.Errorf("build-gateway: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("build-gateway: %w", err)
	}
	if res.StatusCode == http.StatusOK {
		var a Answer
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("build-gateway: %w", err)
		}
		return &a, nil
	}
	var no struct{ Error, Message string } // the message has the number of its fault
	_ = json.Unmarshal(raw, &no)
	switch no.Error {
	case "not_found":
		return nil, ErrUnknown
	case "key_spent":
		return nil, ErrSpent
	case "lost":
		return nil, ErrLost
	case "invalid_body":
		return nil, ErrField
	}
	err = fmt.Errorf("build-gateway: %s %q %q", res.Status, no.Error, no.Message)
	if res.StatusCode == http.StatusServiceUnavailable {
		err = fmt.Errorf("%w: %w", errAway, err)
	}
	return nil, err
}
