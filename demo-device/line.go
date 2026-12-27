package main

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/demo-device/internal/direct"
	"github.com/iogrid/iogrid/demo-device/internal/line"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// connection holds the socket to the relay until the demo is over. A line that breaks ends nothing (internal/line).
func (d *demo) connection(ctx context.Context) error {
	ways, end := d.reach()
	defer end()
	for {
		conn, err := d.connect(ctx)
		if errors.Is(err, line.ErrOver) {
			return nil
		}
		if err != nil {
			return err
		}
		d.log("connected")
		err = d.serve(ctx, conn, ways)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if again, err := line.Again(err); !again {
			return err
		}
		d.log("the connection is lost, another try")
		d.line.Pause(ctx)
	}
}

func (d *demo) connect(ctx context.Context) (*websocket.Conn, error) {
	return d.line.Connect(ctx, d.answers)
}

// serve sends and reads until one of the two ends.
func (d *demo) serve(ctx context.Context, conn *websocket.Conn, ways *direct.Ways) error {
	defer func() { _ = conn.CloseNow() }()
	d.heard.Store(time.Now().UnixNano())
	d.mu.Lock()
	d.out.restart(wire.FirstHello(d.form, d.device, d.line.Next()), wire.State(d.state))
	d.mu.Unlock()
	ways.Back()

	// This program ends, and says so. Else the relay would wait for it to come back.
	defer context.AfterFunc(ctx, func() { _ = conn.Close(websocket.StatusNormalClosure, "") })()
	reads, lost := context.WithCancel(context.WithoutCancel(ctx))
	defer lost()
	sends, stop := context.WithCancel(ctx)
	defer stop()
	sending := make(chan struct{})
	go func() {
		defer close(sending)
		for {
			p, err := d.out.take(sends)
			if err != nil {
				return
			}
			kind := websocket.MessageText
			if p.picture || p.still {
				kind = websocket.MessageBinary
			}
			if err := d.send(context.WithoutCancel(ctx), conn, kind, p.data); err != nil {
				lost()
				return
			}
			d.line.Greeted() // the first one is our hello
		}
	}()
	d.asked.Store(false)
	go func() {
		tick := time.NewTicker(d.silence / 40)
		defer tick.Stop()
		for {
			select {
			case <-sends.Done():
				return
			case <-tick.C:
			}
			silence := d.silence
			if d.asked.Load() {
				silence /= 4
			}
			if time.Since(time.Unix(0, d.heard.Load())) > silence {
				d.log("the relay is silent")
				lost()
				return
			}
		}
	}()
	err := d.read(reads, conn, ways)
	stop()
	_ = conn.CloseNow()
	<-sending
	d.out.lost()
	ways.Lost()
	return err
}

// pictureTime is for one message. A relay that takes a picture so slowly shows the visitor nothing any more.
var pictureTime = 20 * time.Second // another one in tests

// send gives the relay one message, a picture in parts: then a short word of the library gets in between.
func (d *demo) send(ctx context.Context, conn *websocket.Conn, kind websocket.MessageType, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, pictureTime)
	defer cancel()
	d.sent.Store(math.MaxInt64)
	defer func() { d.sent.Store(time.Now().UnixNano()) }()
	w, err := conn.Writer(ctx, kind)
	if err != nil {
		return err
	}
	for part := range slices.Chunk(data, 16<<10) {
		if _, err := w.Write(part); err != nil {
			return err
		}
	}
	return w.Close()
}

// answers says whether the relay gets an answer to its ping. The library ends the connection when the answer is not on its
// way within 5 s, and on a slow line that is full of pictures it may not be. But for the relay a device that sends is there
// (contract, "silence"). So as long as something goes out, that is the answer.
func (d *demo) answers(context.Context, []byte) bool {
	d.heard.Store(time.Now().UnixNano())
	d.mu.Lock()
	ways := d.ways
	d.mu.Unlock()
	if ways != nil {
		ways.Heard()
	}
	return time.Now().UnixNano()-d.sent.Load() > int64(5*time.Second)
}

func (d *demo) read(ctx context.Context, conn *websocket.Conn, ways *direct.Ways) error {
	for {
		kind, raw, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		d.heard.Store(time.Now().UnixNano())
		d.line.Heard()
		m, err := wire.Read(raw)
		if err != nil || kind != websocket.MessageText {
			d.log("a message that is none")
			continue
		}
		if ways.Relayed(m) { // all that he does with the phone, and what is about the direct way
			continue
		}
		switch m.T {
		case "kept":
			d.line.Kept()
		case "clock":
			d.asked.Store(true)
			d.out.message(wire.Clock)
		case "keyframe":
			d.tell("keyframe")
		case "zone":
			d.zoned(m.Name)
		case "quality":
			d.mu.Lock()
			d.did++
			d.mu.Unlock()
			d.pace.ask(m.Kbps, time.Now())
			d.tune()
		case "codec":
			if m.Want == "h264" || m.Want == "jpeg" {
				d.mu.Lock()
				d.did++
				d.codec = m.Want
				d.mu.Unlock()
				d.paint()
			}
		default:
			d.log("a message that is none")
		}
	}
}
