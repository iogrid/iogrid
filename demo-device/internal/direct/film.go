package direct

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/pion/interceptor/pkg/rtpfb"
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
	// home's router, so it goes out at faster times the rate, and only a few packets go without a pause. When it is known what the line
	// carries, it goes just as fast as that, and nothing waits anywhere but here.
	faster  = 2.5
	atOnce  = 10 * packet
	atLeast = 5 * packet             // that many say how wide the line is (line.arrivals)
	tooLate = 300 * time.Millisecond // a picture that has waited longer than this shows the past
	// A browser asks for a key frame when no picture came for 3 s, and does it again and again.
	resting = 2500 * time.Millisecond
	// keeps is how many packets can be sent again, for 3 s at the usual rate.
	keeps = 1024
	// What is asked for goes out twice, a little apart: whoever has lost it once would see the picture stand still for a tenth of a second
	// and more if the second one was lost too.
	apart = 6 * time.Millisecond
	// A browser learns that a packet is missing from the one after it, and behind the last one of a picture comes nothing for a while: for
	// ever when nothing moves any more. So the last one goes out again, until the browser has said that it is there (the idea of the tail
	// loss probe, RFC 8985). On a line that loses some it goes before the next picture, else only when there is none.
	tailLossy = 12 * time.Millisecond
	tail      = 45 * time.Millisecond
	tails     = 3
	lossy     = 10 * time.Second // after a loss the line counts as one that loses some
	// shortest is the least time between two words about one packet: they are one question.
	shortest = 8 * time.Millisecond
	// When more is missing than the line brings again in this time, or something for longer than stuck and two round trips, the picture would
	// stand still until it is all there. A key frame needs none of it, and is there sooner.
	hopeless = 200 * time.Millisecond
	stuck    = 300 * time.Millisecond
	// asksAgain is after how long at the latest a browser asks a second time, and a round trip.
	asksAgain = 100 * time.Millisecond
	// says is about how often a browser says what has arrived.
	says = 120 * time.Millisecond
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
	soon   chan struct{} // there is something in later

	mu      sync.Mutex
	rate    int // kbit/s
	waiting []waits
	needKey bool // the next picture must be one that can be shown without others
	key     time.Time
	last    sending
	kept    [keeps]held // by their number
	newest  uint16      // of them
	later   []copied    // what goes out again without a word of the browser
	lost    time.Time   // the last time that something did not arrive
	round   time.Duration
	full    bool // a queue stands, and copies would make it longer
	queue   time.Duration
	drained time.Time // until then the line has something else to do than to bring a key frame
	era     int       // goes up when what has gone out is of no use any more
	on      int       // the era of the picture that goes out now
	unsaid  int       // packets since the browser has said something
	count   int
	bytes   int
}

type waits struct {
	Picture
	since time.Time
}

// held is a packet that has gone out.
type held struct {
	x     *rtp.Packet
	size  int
	sent  time.Time
	said  bool // the browser has spoken of it
	has   bool // and has it
	past  bool // nobody needs it any more
	again time.Time
	asked time.Time // the browser has asked for it
}

// missing says whether the browser still waits for it. Once it has gone out again only his own word counts: when the one about its arrival
// is lost, a later copy looks like one that is lost for ever.
func (h *held) missing(now time.Time, round time.Duration) bool {
	return h.x != nil && h.said && !h.has && !h.past && (h.again.IsZero() || now.Sub(h.asked) < asksAgain+round)
}

// word is what the browser says about a packet. again: about one that has gone out before.
type word struct {
	rtpfb.PacketReport
	again bool
}

// copied is a packet that is to go out again at a time, unless the browser has it by then.
type copied struct {
	n    uint16
	at   time.Time
	tail int // counts the copies of the last packet, 0: it was asked for
}

// sending is the picture that went out last.
type sending struct {
	key   bool
	at    time.Time
	first uint16 // the number of its first packet
	came  []bool // which of its packets the browser has
	open  int    // how many of them it does not have
}

func newFilm(kbps int) *film {
	f := &film{wants: make(chan struct{}, 1), more: make(chan struct{}, 1), soon: make(chan struct{}, 1), needKey: true,
		limit: rate.NewLimiter(0, atOnce), second: rate.NewLimiter(0, 5*atOnce)}
	f.pace(kbps, 0)
	return f
}

// anew is for a try that goes on over another way: nothing of what was before is of use there, and nothing of it is sent again.
func (f *film) anew(kbps int) {
	f.mu.Lock()
	f.waiting, f.needKey, f.later, f.unsaid = nil, true, nil, 0
	f.lost, f.round, f.full, f.queue, f.drained = time.Time{}, 0, false, 0, time.Time{}
	clear(f.kept[:])
	f.mu.Unlock()
	f.pace(kbps, 0)
}

// pace is for a new rate. carries is what the line is known to carry, or 0.
func (f *film) pace(kbps int, carries float64) {
	f.mu.Lock()
	f.rate = kbps
	f.mu.Unlock()
	fast := float64(kbps) * faster
	if carries > 0 {
		fast = min(fast, max(carries*1.05, float64(kbps)*1.2))
	}
	f.limit.SetLimit(rate.Limit(fast * 1000 / 8))
	f.limit.SetBurst(int(min(atOnce, max(atLeast, fast*1000/8*0.03))))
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
	drop, ask := f.needKey, !now.Before(f.drained)
	if !drop {
		f.waiting = append(f.waiting, waits{p, now})
	}
	f.mu.Unlock()
	if drop {
		if ask {
			f.want()
		}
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
			f.on = f.era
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
			if !f.of() {
				break // nobody can show the rest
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
		f.ends(packets[len(packets)-1].SequenceNumber)
	}
}

// of says whether the picture that goes out is still of use.
func (f *film) of() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.on == f.era
}

// again sends packets that the browser has not got. They get new numbers of transport on their way out. When it asks for too much it goes
// without, until the next key frame.
func (f *film) again(track *webrtc.TrackLocalStaticRTP, missing []uint16, asked bool) {
	for _, n := range missing {
		x, second := f.due(n, time.Now(), asked)
		if x == nil {
			continue
		}
		if !f.second.AllowN(time.Now(), x.MarshalSize()) || track.WriteRTP(x) != nil {
			return
		}
		if second {
			f.copy(copied{n: n, at: time.Now().Add(apart)})
		}
	}
}

// due gives packet n when it is time to send it again. The browser asks for it, and what it says about each packet shows it too: only the
// first word counts, until it can have the answer and, when it did not ask, has had the time to say so. second: once is not enough.
func (f *film) due(n uint16, now time.Time, asked bool) (x *rtp.Packet, second bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	wait := max(shortest, f.round*3/4)
	if !asked {
		wait = f.round + says
	}
	h := &f.kept[n%keeps]
	if h.x == nil || h.x.SequenceNumber != n || h.has || h.past {
		return nil, false
	}
	if asked {
		h.asked = now
	}
	if now.Sub(h.again) < wait {
		return nil, false
	}
	h.again, f.lost = now, now
	return copyOf(h.x), !f.full
}

// copyOf: whoever sends a packet writes its number of transport into the header.
func copyOf(x *rtp.Packet) *rtp.Packet {
	c := *x
	c.Extensions = slices.Clone(x.Extensions)
	return &c
}

func (f *film) copy(c copied) {
	f.mu.Lock()
	f.later = append(f.later, c)
	f.mu.Unlock()
	select {
	case f.soon <- struct{}{}:
	default:
	}
}

// ends is after the last packet of a picture.
func (f *film) ends(n uint16) {
	f.mu.Lock()
	wait := tail
	if !f.full && time.Since(f.lost) < lossy {
		wait = tailLossy
	}
	f.mu.Unlock()
	f.copy(copied{n: n, at: time.Now().Add(wait), tail: 1})
}

// ripe takes the copies out that are to go now, and says when the next one is.
func (f *film) ripe(now time.Time) (out []*rtp.Packet, next time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	next = time.Hour
	kept := f.later[:0]
	for _, c := range f.later {
		h := &f.kept[c.n%keeps]
		if h.x == nil || h.x.SequenceNumber != c.n || h.has || h.past || c.tail > 0 && f.newest != c.n {
			continue
		}
		if wait := c.at.Sub(now); wait > 0 {
			kept, next = append(kept, c), min(next, wait)
			continue
		}
		out = append(out, copyOf(h.x))
		if c.tail > 0 && c.tail < tails {
			wait := time.Duration(c.tail) * (tail + f.round)
			kept, next = append(kept, copied{c.n, now.Add(wait), c.tail + 1}), min(next, wait)
		}
	}
	f.later = kept
	return out, next
}

// repeat sends the copies, until ctx is over. They do not wait behind the pictures.
func (f *film) repeat(ctx context.Context, track *webrtc.TrackLocalStaticRTP) {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		now, next := f.ripe(time.Now())
		for _, x := range now {
			if f.second.AllowN(time.Now(), x.MarshalSize()) && track.WriteRTP(x) != nil {
				return // and play says so
			}
		}
		timer.Reset(next)
		select {
		case <-timer.C:
		case <-f.soon:
		case <-ctx.Done():
			return
		}
	}
}

func (f *film) sends(key bool, packets []*rtp.Packet) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if key {
		f.passes()
	}
	f.last = sending{key: key, at: time.Now(), first: packets[0].SequenceNumber, came: make([]bool, len(packets)), open: len(packets)}
}

// passes is for the time from which on nobody needs what has gone out.
func (f *film) passes() {
	for i := range f.kept {
		f.kept[i].past = true
	}
	f.later = nil
}

// stands says whether the picture stands still for longer until all is there that is missing than until a key frame is.
func (f *film) stands(now time.Time) bool {
	bytes, oldest := 0, now
	for i := range f.kept {
		if h := &f.kept[i]; h.missing(now, f.round) {
			if bytes += h.size; h.sent.Before(oldest) {
				oldest = h.sent
			}
		}
	}
	return time.Duration(bytes)*8*time.Millisecond/time.Duration(max(f.rate, 1)) > hopeless || now.Sub(oldest) > stuck+2*f.round
}

func (f *film) went(x *rtp.Packet, size int) (unsaid int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kept[x.SequenceNumber%keeps], f.newest = held{x: x, size: size, sent: time.Now()}, x.SequenceNumber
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

// arrived notes which packets the browser has. all is what that says about the line, and missing are the numbers of all that have to go out
// again: the browser asks for them itself, and that word can be lost.
//
// A copy of something that the browser has is thrown away before it counts, so it looks like one that is lost, and says nothing.
func (f *film) arrived(seen rtpfb.Report) (all []word, missing []uint16) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if seen.RTT > 0 {
		f.round = seen.RTT
	}
	for _, p := range seen.PacketReports {
		f.unsaid = 0
		if h := &f.kept[p.RTPSequenceNumber%keeps]; h.x != nil && h.x.SequenceNumber == p.RTPSequenceNumber {
			if !h.said || p.Arrived {
				all = append(all, word{p, h.said})
			}
			h.said = true
			if h.has = h.has || p.Arrived; !h.has && !h.past {
				missing = append(missing, p.RTPSequenceNumber)
			}
		}
		if i := int(p.RTPSequenceNumber - f.last.first); p.Arrived && i < len(f.last.came) && !f.last.came[i] {
			f.last.came[i] = true
			f.last.open--
		}
	}
	if !f.stands(time.Now()) {
		return all, missing
	}
	f.passes()
	f.era++
	if len(f.waiting) == 0 || !f.waiting[0].Key {
		// What stands in the queue of a router is of no use any more, and gets through all the same.
		f.waiting, f.needKey, f.drained = nil, true, time.Now().Add(f.queue)
		time.AfterFunc(f.queue, f.want)
	}
	return all, nil
}

// fills says how long the queue is.
func (f *film) fills(queue time.Duration) {
	f.mu.Lock()
	f.full, f.queue = queue > standing, queue
	f.mu.Unlock()
}

// still says that the browser asks for a key frame only because nothing moves: the last picture was one, it has all of it,
// and that was a while ago. Another one would be the same again, and would make it ask again.
func (f *film) still(now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last.key && f.last.open == 0 && len(f.waiting) == 0 && now.Sub(f.last.at) > resting
}
