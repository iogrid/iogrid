package computer

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// gate finds out whether this network lets the computer out at all. One as in a hotel answers in the place of every
// website until the person has signed in on its page. macOS finds that out in the same way, with the same page.
type gate struct {
	page string
	web  *http.Client
}

// namer is a system that knows which name servers the network has given for a card. Where it does not, the router is
// asked, and in most networks that is the one.
type namer interface{ nameServers(card) []netip.Addr }

const (
	applePage  = "http://captive.apple.com/hotspot-detect.html"
	appleTitle = "<title>success</title>"
)

// newGate asks over the connections that dial makes: they go past the tunnel.
func newGate(s system, dial func(ctx context.Context, network, address string) (net.Conn, error)) *gate {
	names := func(ctx context.Context, host string) (string, error) {
		if _, err := netip.ParseAddr(host); err == nil {
			return host, nil
		}
		c, err := s.card()
		if err != nil {
			return "", err
		}
		var servers []netip.Addr
		if n, ok := s.(namer); ok {
			servers = n.nameServers(c)
		}
		if c.router.IsValid() {
			servers = append(servers, c.router)
		}
		err = errors.New("the network has no name server")
		for _, server := range servers {
			// The system's own are in the tunnel while the VPN is on, and nobody answers there.
			r := net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return dial(ctx, network, net.JoinHostPort(server.String(), "53"))
			}}
			short, cancel := context.WithTimeout(ctx, 2*time.Second)
			var found []netip.Addr
			found, err = r.LookupNetIP(short, "ip4", host)
			cancel()
			if err == nil && len(found) > 0 {
				return found[0].Unmap().String(), nil
			}
		}
		return "", err
	}
	return &gate{page: applePage, web: &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			if host, err = names(ctx, host); err != nil {
				return nil, err
			}
			return dial(ctx, network, net.JoinHostPort(host, port))
		}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// isShut: somebody else has answered in the place of the page. No answer at all says nothing about that.
func (g *gate) isShut(ctx context.Context) bool {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, g.page, nil)
	if err != nil {
		return false
	}
	r.Header.Set("User-Agent", "Mozilla/5.0") // some networks send only a browser to their page
	answer, err := g.web.Do(r)
	if err != nil {
		return false
	}
	defer func() { _ = answer.Body.Close() }()
	said, _ := io.ReadAll(io.LimitReader(answer.Body, 64<<10))
	switch {
	case answer.StatusCode == http.StatusOK:
		return !strings.Contains(strings.ToLower(string(said)), appleTitle)
	case answer.StatusCode == http.StatusNetworkAuthenticationRequired:
		return true
	}
	return answer.StatusCode < 500 // a server on the way that is broken is no page
}

// ask does so while the engine seeks. What comes back ends a moment after the page is known to be shut: a person in a hotel
// does not wait until every try to reach our server has ended.
func (g *gate) ask(ctx context.Context) (asking context.Context, isShut func() bool) {
	asking, stop := context.WithCancel(ctx)
	answer := make(chan bool, 1)
	go func() {
		defer stop()
		is := g.isShut(ctx)
		answer <- is
		if is {
			select {
			case <-time.After(3 * time.Second):
				return
			case <-ctx.Done():
			}
		}
		<-ctx.Done()
	}()
	return asking, func() bool { return <-answer }
}

// waits: the computer is on its own connection, and the time for the next try has not come. In another network it has, and
// so it has when nobody answers in the place of the page any more. The page alone proves nothing: some networks always
// answer there, and the tunnel works all the same.
func (e *Engine) waits(ctx context.Context, w wish) bool {
	if e.way != nil {
		return false
	}
	c, err := e.sys.card()
	if c != e.card {
		e.card, e.pause, e.next = c, 0, time.Time{}
	}
	if !w.isKept {
		return false
	}
	if err != nil {
		e.letGo(w, Offline)
		return true
	}
	if e.isStuck {
		e.down()
	}
	return wall().Before(e.next) && !(e.isAtPage && !e.gate.isShut(ctx))
}

// letGo gives the person their own internet for as long as the VPN cannot be had: nobody could open the page of a hotel
// without it. It says so first. The wish stays, and the tries go on.
func (e *Engine) letGo(w wish, why Problem) {
	if time.Now().Before(e.shutUntil) {
		// It was on a moment ago, under another version: that is no reason to open everything.
		e.next = wall().Add(2 * time.Second)
		e.say(w, func(s *Status) { s.Reason = why })
		return
	}
	if e.isAtPage = why == SignIn; e.isAtPage {
		e.pause, e.next = 0, wall().Add(30*time.Second)
	} else {
		e.later(2 * time.Minute)
	}
	e.mu.Lock()
	if e.wish.n != w.n {
		e.mu.Unlock()
		return
	}
	isNew := e.status.Since != "" || e.status.Reason != why
	e.status.State, e.status.Since, e.status.Reason, e.wish.isKept = Connecting, "", why, true
	e.mu.Unlock()
	if isNew {
		e.log.Print("no VPN for now: ", string(why))
	}
	e.down()
}

// isNetwork: nobody has answered. It may be the network.
func isNetwork(why Problem) bool { return why == Offline || why == ServiceDown || why == NoAnswer }
