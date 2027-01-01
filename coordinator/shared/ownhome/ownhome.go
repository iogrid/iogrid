// Package ownhome says whether the devices of a person may go into the internet through a computer: only through one
// that is their own, and not in a country where we do not offer it. Both ways of the VPN ask it, the one through our
// server (docs/adr/0020) and the direct one (docs/adr/0024).
package ownhome

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// NotOffered are the countries in which we offer no VPN, neither to a person there nor for a computer there,
// because reports of the last years say that the law forbids it or wants a permit. No lawyer has read this
// list. The setting VPN_NOT_OFFERED_IN takes its place without a new version.
var NotOffered = []string{
	"AE", // United Arab Emirates
	"BY", // Belarus
	"CN", // China
	"IQ", // Iraq
	"IR", // Iran
	"KP", // North Korea
	"MM", // Myanmar
	"OM", // Oman
	"RU", // Russia
	"TM", // Turkmenistan
}

var country = regexp.MustCompile(`^[A-Z]{2}$`)

// Countries reads VPN_NOT_OFFERED_IN: codes of two letters with commas. Empty: NotOffered.
func Countries(setting string) ([]string, error) {
	if strings.TrimSpace(setting) == "" {
		return NotOffered, nil
	}
	var all []string
	for code := range strings.SplitSeq(setting, ",") {
		code = strings.ToUpper(strings.TrimSpace(code))
		if !country.MatchString(code) {
			return nil, fmt.Errorf("vpn: %q is no country code of two letters", code)
		}
		all = append(all, code)
	}
	return all, nil
}

// Computer is what providers-svc knows of one.
type Computer struct {
	// Owner is empty when it is nobody's any more.
	Owner string
	// Country is where its address is, two capital letters, or empty if nobody knows.
	Country string
}

// Why a computer does not take a device out, whatever it says itself.
var (
	ErrNotTheirs  = errors.New("the computer is not in the account of this person")
	ErrNotOffered = errors.New("we do not offer it in the country of the computer")
)

// MayUse says whether the devices of a person may go out through it. A country that nobody knows counts as one
// where it is not allowed.
func (c Computer) MayUse(owner string, notOfferedIn []string) error {
	switch {
	case owner == "" || c.Owner != owner:
		return ErrNotTheirs
	case !country.MatchString(c.Country) || slices.Contains(notOfferedIn, c.Country):
		return ErrNotOffered
	}
	return nil
}

// counts is how long the answer of providers-svc counts without being asked for again.
const counts = time.Minute

// Computers asks providers-svc whose a computer is and where it stands. Nobody else says that. One that was taken
// out of its account is nobody's.
func Computers(providersURL, serviceToken string) func(ctx context.Context, id string) (Computer, error) {
	type entry struct {
		is    Computer
		until time.Time
	}
	var (
		mu     sync.Mutex
		known  = map[string]entry{}
		client = &http.Client{Timeout: 2 * time.Second, Transport: svcauth.Transport(serviceToken, nil)}
	)
	return func(ctx context.Context, id string) (is Computer, err error) {
		mu.Lock()
		e, ok := known[id]
		mu.Unlock()
		if ok && time.Now().Before(e.until) {
			return e.is, nil
		}
		if is, err = ask(ctx, client, providersURL, id); err != nil {
			return is, err
		}
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		for id, e := range known {
			if now.After(e.until) {
				delete(known, id)
			}
		}
		known[id] = entry{is: is, until: now.Add(counts)}
		return is, nil
	}
}

func ask(ctx context.Context, client *http.Client, providersURL, id string) (is Computer, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(providersURL, "/")+"/internal/v1/providers/"+url.PathEscape(id)+"/build-trust", nil)
	if err != nil {
		return is, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return is, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusConflict: // stopped, or paired away
		return is, nil
	default:
		return is, fault.Away("providers-svc answered " + resp.Status)
	}
	var says struct {
		Owner   string `json:"owner_user_id"`
		Removed bool   `json:"removed"`
		Country string `json:"country"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&says); err != nil {
		return is, err
	}
	if !says.Removed {
		is = Computer{Owner: says.Owner, Country: says.Country}
	}
	return is, nil
}
