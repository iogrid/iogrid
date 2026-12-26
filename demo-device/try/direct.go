package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	browser "github.com/iogrid/iogrid/demo-device/internal/visitor"
)

// The direct way of the real program, with the pictures of the real encoder. Both ends are on this Mac, so it says
// what our programs need for it, and nothing about a line between two homes. But whether the machine learns its outer
// address is seen here: without one nobody outside can reach it.

// servers are those that build-gateway names when nobody has set others.
var servers = []string{"stun.cloudflare.com:3478", "stun.l.google.com:19302"} // none in a test

// direct: the same touches through the relay and directly, how the pictures come, and the way back when he is silent.
func (v *visitor) direct() (any, error) {
	answer := map[string]any{}
	const tries = 20
	byRelay, err := v.answers(tries, func(at time.Time) time.Time {
		if p := v.first(at, func(picture) bool { return true }); p != nil {
			return p.at
		}
		return time.Time{}
	})
	answer["touch_to_picture_through_the_relay_ms"] = of(byRelay)
	if err != nil {
		return answer, err
	}

	from := time.Now()
	him, err := browser.Meet(1, servers, func(m []byte) { v.send("%s", m) })
	if err != nil {
		return answer, err
	}
	defer him.Close()
	over := make(chan struct{})
	defer close(over)
	wrong := make(chan error, 1)
	go v.hands(him, from, over, wrong)
	var first browser.Picture
	select {
	case first = <-him.Pictures:
	case err := <-wrong:
		return answer, err
	case <-time.After(15 * time.Second):
		if n, _ := v.outer(from); n > 0 {
			answer["not_tried"] = browser.NotHere
			return answer, nil
		}
		return answer, errors.New("no picture comes directly within 15 s")
	}
	answer["until_the_first_picture_ms"] = ms(first.At.Sub(from))
	him.Sees()
	v.him = him
	defer func() { v.him = nil }()
	kind := profile(first.Data)
	answer["profile"] = fmt.Sprintf("%x", kind)
	film, err := os.Create(filepath.Join(v.folder, "direct.h264"))
	if err != nil {
		return answer, err
	}
	defer func() { _ = film.Close() }()
	_, _ = film.Write(first.Data)

	// The latest one, for the touches. All go into the film, from the key frame on.
	next := func(most time.Duration) (p browser.Picture, ok bool) {
		select {
		case p = <-him.Pictures:
			_, _ = film.Write(p.Data)
			return p, true
		case <-time.After(most):
			return p, false
		}
	}
	time.Sleep(500 * time.Millisecond) // the relay's last ones
	since := time.Now()
	var directly []float64
	for i := range tries {
		for ok := true; ok; {
			_, ok = next(900 * time.Millisecond)
			if time.Since(since) > time.Minute {
				return answer, errors.New("the page is never still")
			}
		}
		time.Sleep(time.Duration(i*7%33) * time.Millisecond)
		x, y := spot(i)
		at := v.touch("down", 0, x, y)
		p, ok := next(3 * time.Second)
		v.touch("up", 0, x, y)
		if ok {
			directly = append(directly, ms(p.At.Sub(at)))
		}
	}
	answer["touch_to_picture_ms"] = of(directly)

	if err := v.scroll(); err != nil {
		return answer, err
	}
	for end := time.Now().Add(time.Second); time.Now().Before(end); {
		next(time.Until(end))
	}
	const long = 10
	n, size := 0, 0
	var gaps []float64
	last := time.Time{}
	for end := time.Now().Add(long * time.Second); time.Now().Before(end); {
		p, ok := next(time.Until(end))
		if !ok {
			continue
		}
		if n++; !last.IsZero() {
			gaps = append(gaps, ms(p.At.Sub(last)))
		}
		size += len(p.Data)
		last = p.At
	}
	aSecond := math.Round(float64(n)/long*10) / 10
	answer["a_second"], answer["kbit_a_second"], answer["gap_ms"] = aSecond, size*8/1000/long, of(gaps)
	v.mu.Lock()
	late := v.first(since, func(picture) bool { return true })
	v.mu.Unlock()

	outer, after := v.outer(from)
	answer["outer_addresses"], answer["until_the_first_one_ms"] = outer, after

	// He is silent, as when his line is cut. The page still moves.
	at := time.Now()
	him.Quiet()
	var back *picture
	v.until(5*time.Second, func() bool { back = v.first(at, func(picture) bool { return true }); return back != nil })
	if back != nil {
		answer["back_on_the_relay_ms"], answer["from_a_key_frame"] = ms(back.at.Sub(at)), back.key
	}
	switch s := of(directly); {
	case len(kind) != 3 || kind[0] != 0x42 || kind[1]&0x40 == 0:
		return answer, fmt.Errorf("the encoder makes %x and not Constrained Baseline", kind)
	case outer == 0 && len(servers) > 0:
		return answer, errors.New("no STUN server has told the machine its outer address")
	case s.N < tries:
		return answer, fmt.Errorf("%d of %d touches changed nothing", tries-s.N, tries)
	case s.P50 > 150 || s.P95 > 300:
		return answer, errors.New("slower than 150 ms in the middle or 300 ms at 95 of 100")
	case aSecond < 28:
		return answer, fmt.Errorf("only %.1f pictures a second", aSecond)
	case late != nil:
		return answer, errors.New("the relay still got pictures")
	case back == nil || !back.key || back.at.Sub(at) > 2*time.Second:
		return answer, errors.New("no way back to the relay within 2 s, from a key frame on")
	}
	return answer, nil
}

// outer is how many addresses of the open internet the machine has named, and how long the first one took. It writes none down.
func (v *visitor) outer(from time.Time) (n int, after float64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, s := range v.messages {
		text, _ := s.m["ip"].(string)
		ip, err := netip.ParseAddr(text)
		if s.m["t"] != "candidate" || s.at.Before(from) || err != nil || !ip.IsGlobalUnicast() || ip.IsPrivate() {
			continue
		}
		if n++; n == 1 {
			after = ms(s.at.Sub(from))
		}
	}
	return n, after
}

// hands gives him what the machine says for him, as the relay does.
func (v *visitor) hands(him *browser.Visitor, from time.Time, over <-chan struct{}, wrong chan<- error) {
	done := 0
	for {
		select {
		case <-over:
			return
		case <-time.After(2 * time.Millisecond):
		}
		v.mu.Lock()
		all := v.messages[done:]
		v.mu.Unlock()
		for _, s := range all {
			done++
			if s.at.Before(from) {
				continue
			}
			raw, _ := json.Marshal(s.m)
			if err := him.Take(raw); err != nil {
				wrong <- err
				return
			}
		}
	}
}

// answers measures from touches to the pictures that answer them. seen is called with the lock.
func (v *visitor) answers(tries int, seen func(after time.Time) time.Time) (all []float64, err error) {
	for i := range tries {
		if !v.still() {
			return all, errors.New("the page is never still")
		}
		time.Sleep(time.Duration(i*7%33) * time.Millisecond) // not in step with the screen
		x, y := spot(i)
		at := v.touch("down", 0, x, y)
		var came time.Time
		if v.until(3*time.Second, func() bool { came = seen(at); return !came.IsZero() }) {
			all = append(all, ms(came.Sub(at)))
		}
		v.touch("up", 0, x, y)
	}
	if len(all) < tries {
		return all, fmt.Errorf("%d of %d touches changed nothing", tries-len(all), tries)
	}
	return all, nil
}

// spot is a place on the pad of the probe.
func spot(i int) (x, y float64) { return 0.2 + 0.6*float64(i%5)/4, 0.35 + 0.5*float64(i%7)/6 }

// profile is what stands in the first parameter set: 42e028 and the like.
func profile(data []byte) []byte {
	_, rest, _ := bytes.Cut(data, []byte{0, 0, 1})
	if len(rest) < 4 || rest[0]&31 != 7 {
		return nil
	}
	return rest[1:4]
}
