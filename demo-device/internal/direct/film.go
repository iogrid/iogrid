package direct

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/pion/interceptor/pkg/rtpfb"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
	"golang.org/x/time/rate"
)

const (
	clock = 90000 // ticks a second in RTP
	// packet is the largest one, with the header of RTP and without what SRTP, UDP and IP put around it: they stay below the
	// 1280 bytes that every line carries.
	packet = 1200
	// A key frame is many times as large as the pictures after it. All of it at once would not get through the queue of a
	// home's router, so it goes out at faster times the rate, and only a few packets go without a pause.
	faster  = 2.5
	atOnce  = 10 * packet
	tooLate = 300 * time.Millisecond // a picture that has waited longer than this shows the past
	// A browser asks for a key frame when no picture came for 3 s, and does it again and again.
	resting = 2500 * time.Millisecond
	// keeps is how many packets can be sent again, for 3 s at the usual rate.
	keeps = 1024
	// blind is how many go out without a word from the browser about them.
	blind = 2000
)

var errBlind = errors.New("the browser says nothing about the pictures")

// film is the row of the pictures on their way to the visitor.
type film struct {
	wants chan struct{} // somebody needs a key frame

	limit  *rate.Limiter // bytes a second
	second *rate.Limiter // of what is sent again: the browser says what, and how often
	more   chan struct{}

	mu      sync.Mutex
	rate    int // kbit/s
	waiting []waits
	needKey bool // the next picture must be one that can be shown without others
	key     time.Time
	last    sending
	kept    [keeps]*rtp.Packet // by their number
	unsaid  int                // packets since the browser has said something
	count   int
	bytes   int
}

type waits struct {
	Picture
	since time.Time
}

// sending is the picture that went out last.
type sending struct {
	key   bool
	at    time.Time
	first uint16 // the number of its first packet
	came  []bool // which of its packets the browser has
	open  int    // how many of them it does not have
}

func newFilm() *film {
	f := &film{wants: make(chan struct{}, 1), more: make(chan struct{}, 1), needKey: true,
		limit: rate.NewLimiter(0, atOnce), second: rate.NewLimiter(0, 5*atOnce)}
	f.pace(usualKbps)
	return f
}

// pace is for a new rate.
func (f *film) pace(kbps int) {
	f.mu.Lock()
	f.rate = kbps
	f.mu.Unlock()
	f.limit.SetLimit(rate.Limit(float64(kbps) * 1000 / 8 * faster))
	f.second.SetLimit(rate.Limit(float64(kbps) * 1000 / 8))
}

func (f *film) kbps() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rate
}

func (f *film) want() {
	select {
	case f.wants <- struct{}{}:
	default:
	}
}

// put never waits. When the pictures come faster than they go out, those that wait are dropped, and with them all others up
// to the next key frame: each builds on the one before. A key frame that waits stays, or nothing would ever go out.
func (f *film) put(p Picture) {
	now := time.Now()
	f.mu.Lock()
	switch {
	case p.Key:
		f.waiting = f.waiting[:0]
		f.needKey, f.key = false, now
	case !f.needKey && len(f.waiting) > 0 && now.Sub(f.waiting[0].since) > tooLate:
		if f.waiting[0].Key {
			f.waiting = f.waiting[:1]
		} else {
			f.waiting = f.waiting[:0]
		}
		f.needKey = true
	}
	drop := f.needKey
	if !drop {
		f.waiting = append(f.waiting, waits{p, now})
	}
	f.mu.Unlock()
	if drop {
		f.want()
		return
	}
	select {
	case f.more <- struct{}{}:
	default:
	}
}

func (f *film) next(ctx context.Context) (Picture, error) {
	for {
		f.mu.Lock()
		if len(f.waiting) > 0 {
			p := f.waiting[0].Picture
			f.waiting = append(f.waiting[:0], f.waiting[1:]...)
			f.mu.Unlock()
			return p, nil
		}
		f.mu.Unlock()
		select {
		case <-f.more:
		case <-ctx.Done():
			return Picture{}, ctx.Err()
		}
	}
}

// play sends the pictures until ctx is over; then it returns nil. Its errors name no address, but for those of WriteRTP.
func (f *film) play(ctx context.Context, track *webrtc.TrackLocalStaticRTP) error {
	pack := rtp.NewPacketizer(packet, payloadType, 0, &codecs.H264Payloader{}, rtp.NewRandomSequencer(), clock)
	var before uint32
	for {
		p, err := f.next(ctx)
		if err != nil {
			return nil
		}
		packets := pack.Packetize(p.Data, 0)
		if len(packets) == 0 {
			continue
		}
		at := uint32(p.At.UnixMicro() * (clock / 1000) / 1000)
		if at == before {
			at++ // two pictures with one time would be one
		}
		before = at
		f.sends(p.Key, packets)
		for _, x := range packets {
			x.Timestamp = at
			// Show it at once: between the smallest and the largest delay of 0 there is nothing to wait for.
			if err := x.SetExtension(delayID, []byte{0, 0, 0}); err != nil {
				return err
			}
			size := x.MarshalSize()
			if f.limit.WaitN(ctx, size) != nil {
				return nil
			}
			if err := track.WriteRTP(x); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
			if f.went(x, size) > blind {
				return errBlind
			}
		}
	}
}

// again sends packets that the browser has not got. They get new numbers of transport on their way out, so what is said
// about them counts like all else. When it asks for too much it goes without, until the next key frame.
func (f *film) again(track *webrtc.TrackLocalStaticRTP, missing *rtcp.TransportLayerNack) {
	for _, pair := range missing.Nacks {
		for _, n := range pair.PacketList() {
			f.mu.Lock()
			x := f.kept[n%keeps]
			f.mu.Unlock()
			if x == nil || x.SequenceNumber != n {
				continue
			}
			if !f.second.AllowN(time.Now(), x.MarshalSize()) || track.WriteRTP(x) != nil {
				return
			}
		}
	}
}

func (f *film) sends(key bool, packets []*rtp.Packet) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last = sending{key: key, at: time.Now(), first: packets[0].SequenceNumber, came: make([]bool, len(packets)), open: len(packets)}
}

func (f *film) went(x *rtp.Packet, size int) (unsaid int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kept[x.SequenceNumber%keeps] = x
	f.bytes += size
	f.unsaid++
	if x.Marker { // the last one of its picture
		f.count++
	}
	return f.unsaid
}

func (f *film) counts() (pictures, bytes int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.count, f.bytes
}

func (f *film) newestKey() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.key
}

// arrived notes which packets the browser has.
func (f *film) arrived(all []rtpfb.PacketReport) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range all {
		f.unsaid = 0
		if i := int(p.RTPSequenceNumber - f.last.first); p.Arrived && i < len(f.last.came) && !f.last.came[i] {
			f.last.came[i] = true
			f.last.open--
		}
	}
}

// still says that the browser asks for a key frame only because nothing moves: the last picture was one, it has all of it,
// and that was a while ago. Another one would be the same again, and would make it ask again.
func (f *film) still(now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last.key && f.last.open == 0 && len(f.waiting) == 0 && now.Sub(f.last.at) > resting
}
