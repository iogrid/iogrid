package direct

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync/atomic"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/rtpfb"
	"github.com/pion/interceptor/pkg/twcc"
	"github.com/pion/logging"
	"github.com/pion/transport/v5"
	"github.com/pion/webrtc/v4"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// What the two descriptions of the contract say (wire.AnswerSDP).
const (
	payloadType = 102
	twccHeader  = "http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01" // 1
	delayHeader = "http://www.webrtc.org/experiments/rtp-hdrext/playout-delay"                // 2
	delayID     = 2
)

// checks is how many packets a pair of addresses gets before it is given up: 5 s of them. pion gives up after seven and
// never comes back to the pair, and a phone on a slow line can take longer until it answers.
const checks = 25

// senders is how many places this machine knocks at in one try: those that the visitor has named, and those from which a
// packet with the password came. He can write any sender on such a packet, so without a limit he could make it knock everywhere.
const senders = 4 * wire.Candidates

// Network is that of this machine. Only a test puts another one here.
var Network transport.Net

// connection is what pion has of one try.
type connection struct {
	peer   *webrtc.PeerConnection
	hands  *webrtc.DataChannel
	track  *webrtc.TrackLocalStaticRTP
	sender *webrtc.RTPSender
	end    wire.End
}

// connect prepares our end, with a certificate and a password that are new each time. Nothing goes out before begin.
func connect(stun []string) (*connection, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	certificate, err := webrtc.GenerateCertificate(key)
	if err != nil {
		return nil, err
	}
	prints, err := certificate.GetFingerprints()
	if err != nil {
		return nil, err
	}
	c := &connection{end: wire.End{Ufrag: rand.Text()[:8], Pwd: rand.Text(), Fingerprint: prints[0].Value}}
	api, err := api(c.end)
	if err != nil {
		return nil, err
	}
	servers := make([]webrtc.ICEServer, 0, len(stun))
	for _, s := range stun {
		servers = append(servers, webrtc.ICEServer{URLs: []string{"stun:" + s}})
	}
	if c.peer, err = api.NewPeerConnection(webrtc.Configuration{ICEServers: servers, Certificates: []webrtc.Certificate{*certificate},
		BundlePolicy: webrtc.BundlePolicyMaxBundle}); err != nil {
		return nil, err
	}
	if err := c.fill(); err != nil {
		return nil, errors.Join(err, c.peer.Close())
	}
	return c, nil
}

// fill puts the one track and the one channel in.
func (c *connection) fill() (err error) {
	if c.track, err = webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: clock}, "screen", "demo"); err != nil {
		return err
	}
	both, err := c.peer.AddTransceiverFromTrack(c.track, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
	if err != nil {
		return err
	}
	c.sender = both.Sender()
	yes, no, id, again := true, false, uint16(wire.ChannelID), uint16(0)
	c.hands, err = c.peer.CreateDataChannel(wire.Channel, &webrtc.DataChannelInit{Negotiated: &yes, ID: &id, Ordered: &no, MaxRetransmits: &again})
	return err
}

func api(end wire.End) (*webrtc.API, error) {
	m := &webrtc.MediaEngine{}
	if err := errors.Join(
		m.RegisterCodec(webrtc.RTPCodecParameters{PayloadType: payloadType, RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType: webrtc.MimeTypeH264, ClockRate: clock, SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
			RTCPFeedback: []webrtc.RTCPFeedback{{Type: "transport-cc"}, {Type: "nack"}, {Type: "nack", Parameter: "pli"}},
		}}, webrtc.RTPCodecTypeVideo),
		m.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: twccHeader}, webrtc.RTPCodecTypeVideo),
		m.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: delayHeader}, webrtc.RTPCodecTypeVideo),
	); err != nil {
		return nil, err
	}

	// A packet goes through them from the last one to the first: it gets its number, and that is written down with the time.
	// pion's own answer to a packet that did not arrive has no limit; film.again has one.
	times, err := rtpfb.NewInterceptor(rtpfb.WithLoggerFactory(mute{}))
	if err != nil {
		return nil, err
	}
	numbers, err := twcc.NewHeaderExtensionInterceptor()
	if err != nil {
		return nil, err
	}
	all := &interceptor.Registry{}
	all.Add(times)
	all.Add(numbers)

	s := webrtc.SettingEngine{LoggerFactory: mute{}}
	s.SetNet(Network)
	s.SetICECredentials(end.Ufrag, end.Pwd)
	s.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	s.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	s.DisableActiveTCP(true)
	s.SetIncludeLoopbackCandidate(wire.InnerToo)
	ours, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	near := neighbours(ours)
	var places atomic.Int32
	s.SetRemoteIPFilter(func(ip net.IP) bool { // is asked once about each
		at, ok := netip.AddrFromSlice(ip)
		return ok && wire.Outside(at) && (wire.InnerToo || !within(near, at)) && places.Add(1) <= senders
	})
	// The first way that works is the right one: a better one than the direct way does not exist, and pion would wait up to
	// a second for it.
	s.SetSrflxAcceptanceMinWait(0)
	s.SetPrflxAcceptanceMinWait(0)
	s.SetICEMaxBindingRequests(checks)
	s.SetDTLSInsecureSkipHelloVerify(true) // that is a round trip to learn what ICE knows already: he is where he says
	s.SetSCTPMaxMessageSize(wire.MaxMessage)
	return webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(all), webrtc.WithSettingEngine(s)), nil
}

// neighbours are the networks in which this machine has an address. With IPv6 the devices of a home have addresses of the open
// internet, so wire.Outside lets them through. Whoever visits from the same network goes through the relay.
func neighbours(ours []net.Addr) (near []netip.Prefix) {
	for _, a := range ours {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			near = append(near, netip.PrefixFrom(p.Addr(), min(p.Bits(), 64)).Masked()) // with DHCPv6 it is a /128 in the /64 of the home
		}
	}
	return near
}

func within(near []netip.Prefix, at netip.Addr) bool {
	return slices.ContainsFunc(near, func(p netip.Prefix) bool { return p.Contains(at.Unmap()) })
}

// begin looks for the addresses of this machine.
func (c *connection) begin() error {
	offer, err := c.peer.CreateOffer(nil)
	if err != nil {
		return err
	}
	return c.peer.SetLocalDescription(offer)
}

func (c *connection) answer(his wire.End) error {
	return c.peer.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: wire.AnswerSDP(his)})
}

// reach tries an address of the visitor. One that cannot be tried is no reason to give up the others.
func (c *connection) reach(m wire.Message) {
	first := "0"
	_ = c.peer.AddICECandidate(webrtc.ICECandidateInit{Candidate: wire.CandidateLine(m), SDPMid: &first})
}

// outer is the address of a candidate of ours, when others can reach it.
func outer(found *webrtc.ICECandidate) (at netip.AddrPort, ok bool) {
	if found == nil || found.Protocol != webrtc.ICEProtocolUDP {
		return at, false
	}
	ip, err := netip.ParseAddr(found.Address)
	return netip.AddrPortFrom(ip.Unmap(), found.Port), err == nil && wire.Outside(ip) && found.Port >= 1024
}

// mute is the log of pion. It names addresses, and the maker of the app reads what this program writes.
type mute struct{}

func (mute) NewLogger(string) logging.LeveledLogger { return mute{} }
func (mute) Trace(string)                           {}
func (mute) Tracef(string, ...any)                  {}
func (mute) Debug(string)                           {}
func (mute) Debugf(string, ...any)                  {}
func (mute) Info(string)                            {}
func (mute) Infof(string, ...any)                   {}
func (mute) Warn(string)                            {}
func (mute) Warnf(string, ...any)                   {}
func (mute) Error(string)                           {}
func (mute) Errorf(string, ...any)                  {}
