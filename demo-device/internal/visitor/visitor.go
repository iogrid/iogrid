// Package visitor stands in for the visitor's browser on the direct way, in tests and in a trial. The kit has nothing of it.
//
// It takes what the relay would hand on from the machine, and says what the page would say. The connection is a
// real one, with the feedback about the pictures that a browser gives.
package visitor

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/logging"
	"github.com/pion/rtcp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/stdnet"
	"github.com/pion/webrtc/v4"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// Network is that of this machine. A test puts a made-up one here.
var Network transport.Net

// Picture is one that has arrived as a whole.
type Picture struct {
	Key   bool
	At    time.Time // when its last packet came
	Stamp uint32    // of RTP: 90 a millisecond of the clock of the machine
	Data  []byte    // Annex B
}

// Visitor is his end of one try.
type Visitor struct {
	Pictures chan Picture // those that nobody takes are dropped
	Texts    chan string  // what comes over the channel, but for `alive`, which goes back by itself
	Open     chan struct{}
	Over     chan struct{} // closed when the machine goes back to the relay

	try   int
	say   func(message []byte)
	peer  *webrtc.PeerConnection
	hands *webrtc.DataChannel
	print string
	cut   atomic.Bool // his line

	mu       sync.Mutex
	ssrc     uint32
	answered bool
	early    []webrtc.ICECandidateInit
	mine     []map[string]any // his own candidates that were found before his answer
	done     bool
}

// NotHere is why a trial with both ends in the machine of an order says nothing of the direct way: each end offers only the outer address of
// the home, and the provider program lets no machine go there (daemon/crates/workload-ios, mac.rs).
const NotHere = "The machine knows its outer address. That of its own home it may not reach, and the visitor is in it, too"

// Meet begins one try. say gets each message for the machine, `direct` first. Then Take has to get what the machine says.
func Meet(try int, stun []string, say func(message []byte)) (*Visitor, error) {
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
	v := &Visitor{Pictures: make(chan Picture, 1000), Texts: make(chan string, 100), Open: make(chan struct{}), Over: make(chan struct{}),
		try: try, say: say, print: prints[0].Value}

	m, all := &webrtc.MediaEngine{}, &interceptor.Registry{}
	if err := errors.Join(
		m.RegisterCodec(webrtc.RTPCodecParameters{PayloadType: 102, RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
			RTCPFeedback: []webrtc.RTCPFeedback{{Type: "nack"}, {Type: "nack", Parameter: "pli"}},
		}}, webrtc.RTPCodecTypeVideo),
		webrtc.ConfigureNack(m, all),
		webrtc.ConfigureTWCCSender(m, all),
	); err != nil {
		return nil, err
	}
	log := logging.NewDefaultLoggerFactory()
	log.Writer = nowhere{}
	s := webrtc.SettingEngine{LoggerFactory: log}
	own := Network
	if own == nil {
		if own, err = stdnet.NewNet(); err != nil {
			return nil, err
		}
	}
	s.SetNet(cable{own, &v.cut})
	s.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	s.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	s.SetIncludeLoopbackCandidate(wire.InnerToo)
	var servers []webrtc.ICEServer
	for _, at := range stun {
		servers = append(servers, webrtc.ICEServer{URLs: []string{"stun:" + at}})
	}
	if v.peer, err = webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(all), webrtc.WithSettingEngine(s)).
		NewPeerConnection(webrtc.Configuration{ICEServers: servers, Certificates: []webrtc.Certificate{*certificate}}); err != nil {
		return nil, err
	}
	yes, no, id, again := true, false, uint16(wire.ChannelID), uint16(0)
	if v.hands, err = v.peer.CreateDataChannel(wire.Channel, &webrtc.DataChannelInit{Negotiated: &yes, ID: &id, Ordered: &no, MaxRetransmits: &again}); err != nil {
		return nil, errors.Join(err, v.peer.Close())
	}
	v.hands.OnOpen(func() { close(v.Open) })
	v.hands.OnMessage(v.message)
	v.peer.OnTrack(func(t *webrtc.TrackRemote, _ *webrtc.RTPReceiver) { v.watch(t) })
	v.peer.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		if ip, err := netip.ParseAddr(c.Address); err == nil && wire.Outside(ip) {
			m := map[string]any{"t": "candidate", "ip": ip.Unmap().String(), "port": c.Port}
			v.mu.Lock()
			if !v.answered {
				v.mine = append(v.mine, m)
				m = nil
			}
			v.mu.Unlock()
			if m != nil {
				v.says(m)
			}
		}
	})
	v.says(map[string]any{"t": "direct", "stun": stun})
	return v, nil
}

// Again is for a visitor who comes back over another way, with the connection that he has. goesOn is the try that has made it.
func (v *Visitor) Again(try, goesOn int, stun []string) {
	v.mu.Lock()
	v.try, v.answered, v.early, v.mine, v.done = try, false, nil, nil, false
	v.Over = make(chan struct{})
	v.mu.Unlock()
	v.cut.Store(false)
	v.says(map[string]any{"t": "direct", "stun": stun, "goes_on": goesOn})
}

func (v *Visitor) says(m map[string]any) {
	v.mu.Lock()
	m["try"] = v.try
	v.mu.Unlock()
	raw, _ := json.Marshal(m)
	v.say(raw)
}

// Take is for each message of the machine. It returns the first thing that goes wrong.
func (v *Visitor) Take(raw []byte) error {
	var m struct {
		T, Way, IP              string
		Try, Port               int
		Ufrag, Pwd, Fingerprint string
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	v.mu.Lock()
	try := v.try
	v.mu.Unlock()
	if m.Try != try {
		return nil
	}
	switch m.T {
	case "way":
		v.mu.Lock()
		defer v.mu.Unlock()
		if !v.done {
			v.done = true
			close(v.Over)
		}
	case "offer":
		sdp := wire.OfferSDP(wire.End{Ufrag: m.Ufrag, Pwd: m.Pwd, Fingerprint: m.Fingerprint})
		// Hand can send more than the machine takes.
		sdp = strings.Replace(sdp, "a=max-message-size:"+strconv.Itoa(wire.MaxMessage), "a=max-message-size:65536", 1)
		if err := v.peer.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: sdp}); err != nil {
			return err
		}
		answer, err := v.peer.CreateAnswer(nil)
		if err != nil {
			return err
		}
		is := wire.EndOf(answer.SDP, v.print)
		v.says(map[string]any{"t": "answer", "ufrag": is.Ufrag, "pwd": is.Pwd, "fingerprint": is.Fingerprint})
		if err := v.peer.SetLocalDescription(answer); err != nil {
			return err
		}
		v.mu.Lock()
		early, mine := v.early, v.mine
		v.answered, v.early, v.mine = true, nil, nil
		v.mu.Unlock()
		for _, m := range mine {
			v.says(m)
		}
		for _, c := range early {
			if err := v.peer.AddICECandidate(c); err != nil {
				return err
			}
		}
	case "candidate":
		first := "0"
		c := webrtc.ICECandidateInit{Candidate: wire.CandidateLine(wire.Message{IP: m.IP, Port: m.Port}), SDPMid: &first}
		v.mu.Lock()
		answered := v.answered
		if !answered {
			v.early = append(v.early, c)
		}
		v.mu.Unlock()
		if answered {
			return v.peer.AddICECandidate(c)
		}
	}
	return nil
}

func (v *Visitor) message(x webrtc.DataChannelMessage) {
	var m struct{ T string }
	if json.Unmarshal(x.Data, &m) == nil && m.T == "alive" {
		_ = v.hands.SendText(string(x.Data))
		return
	}
	select {
	case v.Texts <- string(x.Data):
	default:
	}
}

// watch puts the packets together. A picture of which one is missing goes, and all others up to the next key frame.
func (v *Visitor) watch(t *webrtc.TrackRemote) {
	v.mu.Lock()
	v.ssrc = uint32(t.SSRC())
	v.mu.Unlock()
	var (
		parts   codecs.H264Packet
		p       Picture
		broken  = true
		started bool
		next    uint16
	)
	for {
		x, _, err := t.ReadRTP()
		if err != nil {
			return
		}
		if started && x.SequenceNumber != next {
			broken = true
			v.Plead()
		}
		started, next = true, x.SequenceNumber+1
		if len(x.Payload) == 0 {
			continue
		}
		data, err := parts.Unmarshal(x.Payload)
		if err != nil {
			broken = true
			continue
		}
		p.Data = append(p.Data, data...)
		if kind := x.Payload[0] & 31; kind == 24 || kind == 7 || kind == 5 || kind == 28 && x.Payload[1]&31 == 5 {
			p.Key = true
		}
		if !x.Marker {
			continue
		}
		p.At, p.Stamp = time.Now(), x.Timestamp
		if p.Key {
			broken = false
		}
		if !broken {
			select {
			case v.Pictures <- p:
			default:
			}
		}
		p = Picture{}
	}
}

// Sees tells the machine that he sees the picture of the direct way.
func (v *Visitor) Sees() { v.says(map[string]any{"t": "way", "way": "direct"}) }

// GivesUp tells it that he wants the relay again.
func (v *Visitor) GivesUp() { v.says(map[string]any{"t": "way", "way": "relay"}) }

// Hand sends a message over the channel, whatever it says.
func (v *Visitor) Hand(message string) error { return v.hands.SendText(message) }

// Plead asks for a key frame, as a browser does that cannot show what it has.
func (v *Visitor) Plead() {
	v.mu.Lock()
	ssrc := v.ssrc
	v.mu.Unlock()
	_ = v.peer.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: ssrc}})
}

// Quiet cuts his line. That his page says no `alive` any more is not enough: his browser speaks of the packets of the picture by itself,
// and for the machine that is a word, too.
func (v *Visitor) Quiet() { v.cut.Store(true) }

// Peer is the connection itself, for what a page would not do.
func (v *Visitor) Peer() *webrtc.PeerConnection { return v.peer }

// Close closes the connection, and tells nobody.
func (v *Visitor) Close() { _ = v.peer.GracefulClose() }

type nowhere struct{}

func (nowhere) Write(b []byte) (int, error) { return len(b), nil }
