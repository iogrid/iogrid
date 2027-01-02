package direct

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// How an end looks from outside (contract, section 3). Without a word it is usual.
const (
	usual = "usual"
	hard  = "hard"
	none  = "none"
)

// network is one end of a way.
type network struct {
	Reach string `json:"reach"`
	V6    bool   `json:"v6"`
}

// The ways between two ends.
type how int

const (
	not  how = iota
	over     // over a computer that passes on
	straight
)

// between is the table of section 3. A word that nobody knows counts as not to be reached.
func between(door, computer network) how {
	known := func(n network) bool { return n.Reach == "" || n.Reach == usual || n.Reach == hard }
	switch {
	case door.V6 && computer.V6:
		return straight
	case !known(door) || !known(computer):
		return not
	case door.Reach == hard && computer.Reach == hard:
		return over
	}
	return straight
}

// Here is a computer that vpn-svc can introduce somebody to now.
type Here struct {
	ID  string `json:"id"`
	Key string `json:"key"` // of WireGuard
	network
	Customers bool `json:"customers"` // its owner lets doors in
}

// Ways says who is there.
type Ways interface {
	// Computers are those of ids that are there.
	Computers(ctx context.Context, ids []string) ([]Here, error)
	// Carriers is how many computers could pass on for one more pair.
	Carriers(ctx context.Context) (int, error)
}

// VPN asks vpn-svc.
type VPN struct {
	base string
	http *http.Client
}

// NewVPN returns it. transport shows vpn-svc who calls.
func NewVPN(baseURL string, transport http.RoundTripper) (*VPN, error) {
	if u, err := url.Parse(baseURL); err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("direct: %q is no address of vpn-svc", baseURL)
	}
	return &VPN{strings.TrimRight(baseURL, "/"), &http.Client{Transport: transport, Timeout: 3 * time.Second}}, nil
}

func (v *VPN) Computers(ctx context.Context, ids []string) ([]Here, error) {
	var out struct {
		Computers []Here `json:"computers"`
	}
	err := v.get(ctx, "computers?"+url.Values{"id": ids}.Encode(), &out)
	return out.Computers, err
}

func (v *VPN) Carriers(ctx context.Context) (int, error) {
	var out struct {
		Free int `json:"free"`
	}
	err := v.get(ctx, "carriers", &out)
	return out.Free, err
}

func (v *VPN) get(ctx context.Context, what string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.base+"/internal/v1/vpn/way/"+what, nil)
	if err != nil {
		return fmt.Errorf("vpn-svc: %w", err)
	}
	resp, err := v.http.Do(req)
	if err != nil {
		return fmt.Errorf("vpn-svc: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("vpn-svc answers %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out); err != nil {
		return fmt.Errorf("vpn-svc: %w", err)
	}
	return nil
}

// key32 reads a key as the contract writes it.
func key32(s string) (key [32]byte, ok bool) {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil || len(raw) != len(key) || strings.ContainsAny(s, "\r\n") {
		return key, false
	}
	return [32]byte(raw), true
}

// version is that of a door, "1.0" or "1.0.2".
type version [3]int

func readVersion(s string) (v version, ok bool) {
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > len(v) {
		return v, false
	}
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 16)
		if err != nil {
			return v, false
		}
		v[i] = int(n)
	}
	return v, true
}
