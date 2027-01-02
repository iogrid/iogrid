package computer

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// server is ours. A computer asks it the same as an iPhone does (mobile/iphone/Shared/Coordinator.swift).
type server struct {
	base string
	web  *http.Client
	dial func(ctx context.Context, network, address string) (net.Conn, error)
	// isOut: the other end may be there. Only a test has it in the same computer.
	isOut func(netip.Addr) bool

	mu sync.Mutex
	// known are its addresses by name. While nobody is at the other end of the tunnel no name server answers.
	known map[string][]string
}

// session is the way through one computer of the network.
type session struct {
	place     string
	peer      []byte // its public key
	at        netip.AddrPort
	own       netip.Addr // of this computer in the tunnel
	secondKey string     // the answer; "" where the other end has none
	// These are only in the answer to the key of an account, the second one also in a refusal.
	id      string
	balance *purse
}

// An answer of our server is short. What is longer is not from it.
const mostAnswer = 256 << 10

// placeName is what a place is called between programs: "de-frankfurt". Nothing else ever gets further.
var placeName = regexp.MustCompile(`^[a-z]{2}(-[a-z0-9]{1,20}){0,4}$`)

// newServer asks over the connections that dial makes: they go past the tunnel.
func newServer(base string, dial func(ctx context.Context, network, address string) (net.Conn, error)) *server {
	s := &server{base: strings.TrimSuffix(base, "/"), dial: dial, known: map[string][]string{}, isOut: isOut}
	s.web = &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{DialContext: s.reach, ForceAttemptHTTP2: true, IdleConnTimeout: 30 * time.Second,
			TLSHandshakeTimeout: 8 * time.Second},
		// It sends nobody elsewhere, and the number of this computer is in what we ask.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return s
}

// reach connects to our server by an address that is known already, or else by its name.
func (s *server) reach(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	for _, ip := range s.addresses(ctx, host) {
		var c net.Conn
		short, cancel := context.WithTimeout(ctx, 4*time.Second)
		c, err = s.dial(short, network, net.JoinHostPort(ip, port))
		cancel()
		if err == nil {
			return c, nil
		}
	}
	if err == nil {
		err = errors.New("no address is known for it")
	}
	return nil, err
}

func (s *server) addresses(ctx context.Context, host string) []string {
	if _, err := netip.ParseAddr(host); err == nil {
		return []string{host}
	}
	s.mu.Lock()
	known := s.known[host]
	s.mu.Unlock()
	if len(known) > 0 {
		return known
	}
	// The name server of the system, and past the tunnel the one that the tunnel uses.
	for _, by := range []*net.Resolver{net.DefaultResolver, {PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return s.dial(ctx, network, net.JoinHostPort(nameServers[0].String(), "53"))
	}}} {
		short, cancel := context.WithTimeout(ctx, 4*time.Second)
		found, err := by.LookupHost(short, host)
		cancel()
		if err == nil && len(found) > 0 {
			// Most networks have only the older kind.
			slices.SortStableFunc(found, func(a, b string) int { return strings.Count(a, ":") - strings.Count(b, ":") })
			found = found[:min(len(found), 3)]
			s.mu.Lock()
			s.known[host] = found
			s.mu.Unlock()
			return found
		}
	}
	return nil
}

// places are all where a computer is on, with how many there are.
func (s *server) places(ctx context.Context) (map[string]int, error) {
	status, body, err := s.ask(ctx, http.MethodGet, "/v1/vpn/regions", nil, "")
	if err != nil {
		return nil, err
	}
	var all struct {
		Regions []struct {
			Region  string `json:"region"`
			Healthy int    `json:"healthy_providers"`
		} `json:"regions"`
	}
	if status != http.StatusOK || json.Unmarshal(body, &all) != nil {
		return nil, ServiceDown
	}
	there := map[string]int{}
	for _, r := range all.Regions {
		if r.Healthy > 0 && placeName.MatchString(r.Region) {
			there[r.Region] += r.Healthy
		}
	}
	return there, nil
}

// plan is what this computer has: a paid month, or a part of what is free.
type plan struct {
	PaidUntil time.Time `json:"paid_until"`
	Used      uint64    `json:"used_bytes"`
	Free      uint64    `json:"free_bytes"`
	Balance   *purse    `json:"balance"` // of an account
}

// until is the end of a month that goes on. Our server names it only as long as it does, so nothing is compared here: the
// clock of this computer may be wrong.
func (p plan) until() string {
	if p.PaidUntil.IsZero() {
		return ""
	}
	return p.PaidUntil.UTC().Format(time.RFC3339)
}

func (s *server) plan(ctx context.Context, me who) (p plan, err error) {
	status, body, err := s.ask(ctx, http.MethodGet, "/v1/vpn/customers/"+me.customer()+"/plan", nil, me.Number)
	if err == nil && me.owner != "" {
		p.Balance, _, err = ofAccount(status, body)
	}
	switch {
	case err != nil:
		return p, err
	case me.owner == "" && status == http.StatusUnauthorized && saysNo(body) == "unauthenticated": // else it is not from our server
		return plan{Free: 2 << 30}, nil // it has never connected, so our server does not know it yet
	case status != http.StatusOK:
		return p, ServiceDown
	}
	b := p.Balance // with amounts that are amounts
	err = json.Unmarshal(body, &p)
	p.Balance = b
	return p, err
}

// session asks for a way. It ends the earlier one of this computer.
func (s *server) session(ctx context.Context, me who, place, question string) (session, error) {
	body, err := json.Marshal(map[string]string{
		"api_key": me.Number, "customer_id": me.customer(), "region": place,
		"client_public_key": base64.StdEncoding.EncodeToString(me.public()), "mlkem768_key": question,
	})
	if err != nil {
		return session{}, err
	}
	status, answer, err := s.ask(ctx, http.MethodPost, "/v1/vpn/sessions/mobile", body, "")
	if err != nil {
		return session{}, err
	}
	var b *purse
	if me.owner != "" {
		if b, _, err = ofAccount(status, answer); err != nil {
			return session{balance: b}, err
		}
	}
	got, err := readSession(status, answer, place)
	if got.balance = b; me.owner == "" || !accountID.MatchString(got.id) {
		got.id = ""
	}
	if err == nil && !s.isOut(got.at.Addr()) {
		return session{}, NoAnswer // in this network nobody is asked because of an answer from outside
	}
	return got, err
}

func (s *server) ask(ctx context.Context, method, path string, body []byte, number string) (int, []byte, error) {
	r, err := http.NewRequestWithContext(ctx, method, s.base+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if number != "" {
		r.Header.Set("X-API-Key", number)
	}
	answer, err := s.web.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil, errors.Join(ServiceDown, ctx.Err())
		}
		// It may have moved, and a network with a page to sign in gives its own address for every name.
		s.mu.Lock()
		s.known = map[string][]string{}
		s.mu.Unlock()
		return 0, nil, errors.Join(ServiceDown, err)
	}
	defer func() { _ = answer.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(answer.Body, mostAnswer))
	if err != nil {
		return 0, nil, errors.Join(ServiceDown, err)
	}
	return answer.StatusCode, b, nil
}

// inTheTunnel are the addresses that our server gives (vpn-svc). Any other could be one of the network that this computer is in.
var inTheTunnel = netip.MustParsePrefix("10.66.0.0/16")

// tooManyNew is the code of our server for ManyNew.
const tooManyNew = "too_many_new"

func readSession(status int, body []byte, place string) (session, error) {
	var no struct{ Code, Error string }
	switch {
	case status >= 200 && status < 300:
	case status == http.StatusTooManyRequests:
		return session{}, ShareUsed
	case status == http.StatusForbidden:
		switch _ = json.Unmarshal(body, &no); no.Code {
		case "vpn_stopped":
			return session{}, Stopped
		case "network_stopped":
			return session{}, NetworkStopped
		}
		return session{}, ServiceDown
	case status == http.StatusServiceUnavailable:
		// Any other 503 is about our server, or comes from what stands before it.
		if _ = json.Unmarshal(body, &no); no.Code == "no_provider" || no.Error == "no_peer_available" {
			return session{}, NobodyThere
		}
		if no.Code == tooManyNew {
			return session{}, ManyNew
		}
		return session{}, ServiceDown
	default:
		return session{}, ServiceDown
	}
	var yes struct {
		ID        string `json:"session_id"`
		Peer      string `json:"peer_public_key"`
		At        string `json:"peer_endpoint"`
		Own       string `json:"customer_inner_cidr"`
		Place     string `json:"region"`
		SecondKey string `json:"mlkem768_answer"`
	}
	if json.Unmarshal(body, &yes) != nil || yes.Peer == "" || yes.At == "" {
		return session{}, NobodyThere
	}
	// These words become settings of the system, so they have to be what they say.
	peer, err := base64.StdEncoding.DecodeString(yes.Peer)
	at, errAt := netip.ParseAddrPort(yes.At)
	own, errOwn := netip.ParsePrefix(yes.Own)
	switch {
	case err != nil || errAt != nil || errOwn != nil, len(peer) != 32, at.Port() == 0, at.Addr().Zone() != "",
		!inTheTunnel.Contains(own.Addr()), !own.IsSingleIP():
		return session{}, Broken
	}
	if placeName.MatchString(yes.Place) {
		place = yes.Place
	}
	return session{id: yes.ID, place: place, peer: peer, at: netip.AddrPortFrom(at.Addr().Unmap(), at.Port()), own: own.Addr(), secondKey: yes.SecondKey}, nil
}
