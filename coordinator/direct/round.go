package direct

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/stun/v4"
)

const (
	// checkEvery is how often each pair of addresses is tried. Both ends begin within one round trip of each
	// other, and the first packets of one end only open its own router for those of the other.
	checkEvery = 100 * time.Millisecond
	// roundWithin is how long one try may take before it has failed.
	roundWithin = 10 * time.Second
	// keepEvery keeps the routers on the way open: none forgets a port of UDP before 30 s (RFC 4787, REQ-5).
	keepEvery = 2 * time.Second
	// silentFor is how long the other end may leave checks without an answer.
	silentFor = 5 * time.Second
)

// round is one try to find a direct way: ICE (RFC 8445), with this end in control. Each round has its own
// credentials, so nothing of an old one can disturb a new one.
type round struct {
	n     uint32
	agent *ice.Agent
	ctx   context.Context
	stop  context.CancelFunc
	tell  chan<- event
	tried int // addresses of the home
}

// event is what a round has to say.
type event struct {
	round uint32
	// at is where the home answers now; nil: it does not, or not any more.
	at   *net.UDPAddr
	kind string
}

func (e *End) newRound(ctx context.Context, n uint32, say func(Message), tell chan<- event) (*round, error) {
	urls := make([]*stun.URI, 0, maxStun)
	for _, server := range e.stunServers() {
		if url, err := stun.ParseURI("stun:" + server); err == nil {
			urls = append(urls, url)
		}
	}
	options := []ice.AgentOption{
		ice.WithUDPMux(e.socket.checks), ice.WithUDPMuxSrflx(e.socket.checks), ice.WithUrls(urls),
		ice.WithNetworkTypes([]ice.NetworkType{ice.NetworkTypeUDP6, ice.NetworkTypeUDP4}),
		ice.WithCandidateTypes([]ice.CandidateType{ice.CandidateTypeHost, ice.CandidateTypeServerReflexive}),
		ice.WithMulticastDNSMode(ice.MulticastDNSModeDisabled),
		ice.WithInterfaceFilter(func(name string) bool { return !leadsNowhere(name) }),
		ice.WithCheckInterval(checkEvery), ice.WithMaxBindingRequests(uint16(roundWithin / checkEvery)),
		// An address in the same home, or of IPv6, may answer a little later than one through the router.
		ice.WithSrflxAcceptanceMinWait(100 * time.Millisecond), ice.WithPrflxAcceptanceMinWait(200 * time.Millisecond),
		ice.WithKeepaliveInterval(keepEvery), ice.WithDisconnectedTimeout(silentFor), ice.WithFailedTimeout(silentFor),
		ice.WithLoggerFactory(quiet),
	}
	if e.config.Net != nil {
		options = append(options, ice.WithNet(e.config.Net))
	}
	agent, err := ice.NewAgentWithOptions(options...)
	if err != nil {
		return nil, err
	}
	r := &round{n: n, agent: agent, tell: tell}
	r.ctx, r.stop = context.WithCancel(ctx)
	user, password, err := agent.GetLocalUserCredentials()
	err = errors.Join(err,
		agent.OnCandidate(func(c ice.Candidate) {
			if c != nil {
				say(Message{Kind: At, Round: n, Candidate: "candidate:" + c.Marshal()})
			}
		}),
		agent.OnSelectedCandidatePairChange(func(_, home ice.Candidate) {
			if at, err := netip.ParseAddr(home.Address()); err == nil {
				to := net.UDPAddrFromAddrPort(netip.AddrPortFrom(at, uint16(home.Port()))) //nolint:gosec // a port
				r.say(event{round: n, at: to, kind: home.Type().String()})
			}
		}),
		agent.OnConnectionStateChange(func(state ice.ConnectionState) {
			if state == ice.ConnectionStateDisconnected || state == ice.ConnectionStateFailed {
				r.say(event{round: n})
			}
		}))
	if err == nil {
		say(Message{Kind: Try, Round: n, User: user, Password: password})
		err = agent.GatherCandidates()
	}
	if err != nil {
		r.close()
		return nil, err
	}
	return r, nil
}

// say never waits for somebody who has gone away.
func (r *round) say(e event) {
	select {
	case r.tell <- e:
	case <-r.ctx.Done():
	}
}

// hear takes what the home says about this round.
func (r *round) hear(m Message) {
	switch m.Kind {
	case Try:
		go func() {
			ctx, stop := context.WithTimeout(r.ctx, roundWithin)
			defer stop()
			if _, err := r.agent.Dial(ctx, m.User, m.Password); err != nil {
				r.say(event{round: r.n})
			}
		}()
	case At:
		c, err := ice.UnmarshalCandidate(m.Candidate)
		if err == nil && !c.NetworkType().IsTCP() && r.tried < MostAddresses {
			r.tried++
			_ = r.agent.AddRemoteCandidate(c)
		}
	}
}

func (r *round) close() {
	r.stop()
	go func() { _ = r.agent.Close() }() // it waits for its callbacks
}
