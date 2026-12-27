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
	d.goes = to
	d.mu.Unlock()
	switch to {
	case direct.Both: // the rate comes with the next call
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

// tune gives the encoder the rate for the ways that are in use: there is one stream of pictures, for whoever needs it.
func (d *demo) tune() {
	d.telling.Lock()
	defer d.telling.Unlock()
	d.mu.Lock()
	goes, carries, ways := d.goes, d.carries, d.ways
	d.mu.Unlock()
	kbps := d.pace.kbps()
	if ways != nil {
		ways.Through(kbps)
	}
	switch goes {
	case direct.Both:
		if kbps = min(kbps, carries); kbps < usualKbps {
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
	ways, goes := d.ways, d.goes
	d.mu.Unlock()
	if ways != nil && kind == wire.H264 {
		ways.Show(direct.Picture{Key: key, At: time.Now(), Data: data})
	}
	return goes != direct.Direct
}
