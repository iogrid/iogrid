// Package credit talks to the ledger of billing-svc: it holds the price of a build on the
// customer's balance, asks whether a hold is still good, and closes it (ADR 0004).
//
// Every call may be repeated: the ledger does each of them once per build. An answer is
// either the hold, a *Refusal, which is final, or any other error: then nobody knows what the
// ledger did, and the same call has to come again.
package credit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// What the ledger refuses, by its code.
const (
	Insufficient = "insufficient_credit"
	Frozen       = "account_frozen"
	DailyLimit   = "daily_limit_reached"
	TryLater     = "try_again_later"
	KeyRevoked   = "key_revoked"
	Closed       = "hold_closed"
	OtherContent = "other_content"
	UnknownBuild = "unknown_build"
)

// refusals are the codes that say no for good. Any other answer, also a 409 from something in
// between, says nothing about the ledger.
var refusals = map[string]int{
	Insufficient: http.StatusPaymentRequired,
	Frozen:       http.StatusForbidden,
	DailyLimit:   http.StatusForbidden,
	TryLater:     http.StatusTooManyRequests,
	KeyRevoked:   http.StatusForbidden,
	Closed:       http.StatusConflict,
	OtherContent: http.StatusConflict,
	UnknownBuild: http.StatusNotFound,
}

// Refusal is the ledger's "no".
type Refusal struct {
	Code    string
	Message string
	// Reason says with TryLater what is used up: credit, minutes, open_builds or submissions.
	Reason string
	// Needed and Available are set with Insufficient.
	Needed, Available Amount
	// RetryAfter is set with TryLater.
	RetryAfter time.Duration
}

func (r *Refusal) Error() string { return "billing refuses: " + r.Code + ": " + r.Message }

// Amount is credit in whole numbers of 0.000000001 GRID.
type Amount int64

// Grid is 1 GRID.
const Grid Amount = 1_000_000_000

// String is the amount as a person reads it, for example "0.5 GRID".
func (a Amount) String() string {
	sign, n := "", int64(a)
	if n < 0 {
		sign, n = "-", -n
	}
	s := fmt.Sprintf("%s%d.%09d", sign, n/int64(Grid), n%int64(Grid))
	return strings.TrimSuffix(strings.TrimRight(s, "0"), ".") + " GRID"
}

// Order is what a build asks credit for.
type Order struct {
	BuildID     string
	WorkspaceID string
	// APIKey is the id of the key, or its name in the settings. Never the key.
	APIKey      string
	TimeoutSecs int
	Platform    string
	// Renewable: it runs without a time limit. TimeoutSecs is its first slice, Extend asks for
	// the next ones.
	Renewable bool
}

// Hold is what the ledger holds for a build, or took for it.
type Hold struct {
	Price           Amount `json:"price_per_minute,string"`
	Reserved        Amount `json:"reserved,string"`
	ReservedMinutes int    `json:"reserved_minutes"`
	Charged         Amount `json:"charged,string"`
	ChargedMinutes  int    `json:"charged_minutes"`
	// EarnedMinutes are charged already while the hold is open: by the slices of a phone.
	EarnedMinutes int `json:"earned_minutes,omitempty"`
	// RefundedAmount is what the customer got back of Charged.
	RefundedAmount Amount `json:"refunded_amount,string,omitempty"`
}

// Use is what a phone has used until now. With its slice that is charged, and earned by the owner
// of the Mac.
type Use struct {
	// Minutes are the started ones since its begin, never those of one slice: so a slice that
	// comes twice or never makes no difference to the sum.
	Minutes                        int
	ProviderID, OwnerID, OrderedBy string
}

// Run is the time a build is charged for, and the Mac that ran it. Both times come from
// workloads-svc.
type Run struct {
	Started, Finished time.Time
	// IdleSeconds of that time are not charged: nobody could use what ran.
	IdleSeconds int
	ProviderID  string
	// OwnerID is the user whose Mac it is, OrderedBy the one who ordered: the first earns from
	// the charge, unless both are the same. Either is empty while nobody knows it.
	OwnerID, OrderedBy string
}

// Client calls billing-svc.
type Client struct {
	base string
	http *http.Client
}

// New returns a client. transport shows billing-svc who calls; nil means the default one.
func New(baseURL string, transport http.RoundTripper) (*Client, error) {
	if u, err := url.Parse(baseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("credit: BILLING_SVC_URL is not set, or no http address")
	}
	return &Client{base: strings.TrimRight(baseURL, "/"), http: &http.Client{Transport: transport, Timeout: longest}}, nil
}

// longest is for a call whose caller sets no time of his own.
const longest = 10 * time.Second

// Workspace says whether the ledger can have an account for this workspace.
func Workspace(id string) error {
	if !isUUID(id) {
		return fmt.Errorf("credit: workspace %q has no account: its id is no UUID", id)
	}
	return nil
}

func isUUID(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u != uuid.Nil
}

// Reserve holds the price of a build at its longest.
func (c *Client) Reserve(ctx context.Context, o Order) (*Hold, error) {
	if err := Workspace(o.WorkspaceID); err != nil {
		return nil, err
	}
	in := map[string]any{
		"workspace_id": o.WorkspaceID, "api_key": o.APIKey, "timeout_secs": o.TimeoutSecs, "platform": o.Platform,
	}
	if o.Renewable {
		in["renewable"] = true
	}
	var h Hold
	return &h, c.call(ctx, http.MethodPost, "/v1/credit/holds/"+o.BuildID, in, &h)
}

// Extend lets the hold of a build without a time limit cover so many minutes in all, or as many
// of them as there is credit for. slice counts from 1. The number of one that was taken gets the
// hold as it stands, so a call may be repeated. Without a use that names all three, the slice only
// holds: what was used is charged by the next one, or by Close.
func (c *Client) Extend(ctx context.Context, buildID, workspaceID string, slice, minutes int, use *Use) (*Hold, error) {
	path := "/v1/credit/holds/" + buildID + "/extend"
	in := map[string]any{"workspace_id": workspaceID, "slice": slice, "minutes": minutes}
	var h Hold
	if use != nil && isUUID(use.ProviderID) && isUUID(use.OwnerID) && isUUID(use.OrderedBy) {
		with := maps.Clone(in)
		with["used_minutes"], with["provider_id"] = use.Minutes, use.ProviderID
		with["owner_user_id"], with["ordered_by"] = use.OwnerID, use.OrderedBy
		// A billing-svc that does not know these four refuses the whole request, and has done
		// nothing. No phone may end because of that.
		if err := c.call(ctx, http.MethodPost, path, with, &h); !errors.Is(err, errBadRequest) {
			return &h, err
		}
	}
	return &h, c.call(ctx, http.MethodPost, path, in, &h)
}

// Good returns "" when the build may be handed to a Mac, else what stands against it:
// "hold_closed", "account_frozen", "key_revoked" or "unknown_build".
func (c *Client) Good(ctx context.Context, buildID string) (string, error) {
	var out struct {
		Good   *bool  `json:"good"`
		Reason string `json:"reason"`
	}
	if err := c.call(ctx, http.MethodGet, "/v1/credit/holds/"+buildID, nil, &out); err != nil {
		return "", err
	}
	switch {
	case out.Good == nil:
		return "", errors.New("credit: billing-svc does not say whether the hold is good")
	case *out.Good:
		return "", nil
	case out.Reason == "":
		return "not_good", nil
	}
	return out.Reason, nil
}

// Close ends the hold of a build. Without a run nothing is charged. The same call again changes
// nothing, but for the owner or the orderer that was not known before.
func (c *Client) Close(ctx context.Context, buildID, workspaceID string, run *Run) (*Hold, error) {
	in := map[string]any{"workspace_id": workspaceID}
	if run != nil {
		in["started_at"], in["finished_at"], in["provider_id"] = run.Started, run.Finished, run.ProviderID
		if run.IdleSeconds != 0 {
			in["idle_seconds"] = run.IdleSeconds
		}
		for name, id := range map[string]string{"owner_user_id": run.OwnerID, "ordered_by": run.OrderedBy} {
			// A user of the settings has no UUID, and so no earnings and no name in the ledger.
			if isUUID(id) {
				in[name] = id
			}
		}
	}
	var h Hold
	return &h, c.call(ctx, http.MethodPost, "/v1/credit/holds/"+buildID+"/close", in, &h)
}

// Account is the credit of one workspace.
type Account struct {
	Available Amount `json:"available,string"`
	// Reserved is kept back for the builds that wait or run.
	Reserved Amount `json:"reserved,string"`
	Frozen   bool   `json:"frozen"`
	Prices   Prices `json:"prices_per_minute"`
}

// Prices are what a started minute costs, by the platform. 0: billing-svc does not say it.
type Prices struct {
	IOS     Amount `json:"ios,omitempty,string"`
	Android Amount `json:"android,omitempty,string"`
}

// Account returns the credit of a workspace, zero for one that never had any.
func (c *Client) Account(ctx context.Context, workspaceID string) (Account, error) {
	if err := Workspace(workspaceID); err != nil {
		return Account{}, err
	}
	var a Account
	err := c.call(ctx, http.MethodGet, "/v1/credit/accounts/"+workspaceID, nil, &a)
	return a, err
}

// Alarm tells the operators, by mail. The same kind and reference is one alarm.
func (c *Client) Alarm(ctx context.Context, kind, reference, text string) error {
	return c.call(ctx, http.MethodPost, "/v1/alarms", map[string]any{"kind": kind, "reference": reference, "text": text}, nil)
}

// maxAnswer is far more than any answer has.
const maxAnswer = 64 << 10

// errBadRequest: billing-svc does not understand the request, so it has done nothing.
var errBadRequest = errors.New("credit: billing-svc answers 400")

func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("credit: %w", err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return fmt.Errorf("credit: %w", err)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("credit: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return fmt.Errorf("credit: the answer of billing-svc broke off: %w", err)
	}
	if resp.StatusCode == http.StatusOK {
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("credit: the answer of billing-svc cannot be read: %w", err)
		}
		return nil
	}
	var no struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		Reason    string `json:"reason"`
		Needed    Amount `json:"needed,string"`
		Available Amount `json:"available,string"`
	}
	if json.Unmarshal(raw, &no) == nil && no.Code != "" && refusals[no.Code] == resp.StatusCode {
		r := &Refusal{Code: no.Code, Message: no.Message, Reason: no.Reason, Needed: no.Needed, Available: no.Available}
		if no.Code == TryLater {
			r.RetryAfter = time.Minute
			if n, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && n > 0 {
				r.RetryAfter = time.Duration(n) * time.Second
			}
		}
		return r
	}
	if resp.StatusCode == http.StatusBadRequest {
		return fmt.Errorf("%w %s: %s", errBadRequest, no.Code, no.Message)
	}
	return fmt.Errorf("credit: billing-svc answers %d %s", resp.StatusCode, no.Code)
}
