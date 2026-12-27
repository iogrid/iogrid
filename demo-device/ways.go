package main

import (
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/direct"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// reached is what the direct way needs of this program (direct.Phone).
type reached struct{ d *demo }

func (r reached) Do(m wire.Message) {
	r.d.mu.Lock()
	r.d.did++
	has := r.d.screen != nil
	r.d.mu.Unlock()
	if has { // nobody can touch what he does not see
		r.d.hands.put(m)
		if m.T != "still" { // who only looks changes nothing that would have to be saved
			r.d.kept.touched()
		}
	}
}

func (r reached) Say(message []byte) { r.d.out.message(message) }
func (r reached) KeyFrame()          { r.d.tell("keyframe") }

func (r reached) Rate(kbps int) {
	r.d.mu.Lock()
	r.d.carries = kbps
	r.d.mu.Unlock()
	r.d.tune()
}

func (r reached) Way(to direct.Way) {
	d := r.d
	d.mu.Lock()
	d.goes, d.alone = to, to == direct.Both && d.pace.kbps() < narrow
	alone := d.alone
	if d.trial != nil {
		d.trial.Stop()
	}
	if alone {
		d.trial = time.AfterFunc(soLong, d.notSeen)
	}
	d.mu.Unlock()
	switch to {
	case direct.Both: // the rate comes with the next call
		if alone {
			d.out.rest()
		}
		d.paint()
		d.tell("keyframe")
	case direct.Direct:
		d.out.rest()
		d.tune()
	case direct.Relay:
		d.paint()
		d.out.again()
		d.tune()
	}
}

// Below narrow, in kbit/s, a key frame takes a good part of a second, and two of them at once, one over each way, twice as long. So the relay
// gets none for soLong, and by then the visitor has seen the direct one.
const (
	narrow = 1500
	soLong = 1500 * time.Millisecond
)

// notSeen is after that time: the relay goes on.
func (d *demo) notSeen() {
	d.mu.Lock()
	still := d.goes == direct.Both && d.alone
	d.alone = false
	d.mu.Unlock()
	if still {
		d.out.again()
		d.tune()
	}
}

// tune gives the encoder the rate for the ways that are in use: there is one stream of pictures, for whoever needs it.
func (d *demo) tune() {
	d.telling.Lock()
	defer d.telling.Unlock()
	d.mu.Lock()
	goes, carries, ways, alone := d.goes, d.carries, d.ways, d.alone
	d.mu.Unlock()
	kbps := d.pace.kbps()
	if ways != nil {
		ways.Through(kbps)
	}
	switch goes {
	case direct.Both:
		if kbps = min(kbps, carries); kbps < usualKbps && !alone {
			kbps = max(leastKbps, kbps/2) // the same pictures go through one narrow line twice
		}
	case direct.Direct:
		kbps = min(d.pace.wish(), carries)
	}
	d.tell("kbps %d", kbps)
}

// paint gives it the codec that the page has asked for, and directly always H.264: a browser's connection takes no JPEG.
func (d *demo) paint() {
	d.telling.Lock()
	defer d.telling.Unlock()
	d.mu.Lock()
	codec := d.codec
	if d.goes != direct.Relay {
		codec = "h264"
	}
	d.mu.Unlock()
	d.tell("codec %s", codec)
}

// reach is for the whole demo: the direct way may outlive a connection to the relay (direct.Lost).
func (d *demo) reach() (w *direct.Ways, end func()) {
	w = direct.New(reached{d}, d.log)
	d.mu.Lock()
	d.ways = w
	d.mu.Unlock()
	return w, func() {
		w.Close()
		d.mu.Lock()
		d.ways = nil
		d.mu.Unlock()
	}
}

// shows gives a picture to those who need it.
func (d *demo) shows(kind byte, key bool, data []byte) (byRelay bool) {
	d.mu.Lock()
	ways, goes, alone := d.ways, d.goes, d.alone
	d.mu.Unlock()
	if ways != nil && kind == wire.H264 {
		ways.Show(direct.Picture{Key: key, At: time.Now(), Data: data})
	}
	return goes != direct.Direct && !alone
}
