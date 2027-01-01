package computer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"slices"
	"sync"
	"time"
)

const (
	mostLine   = 256              // bytes that somebody may say at once
	mostAtOnce = 16               // connections
	quiet      = 30 * time.Second // after that it ends
)

// order is all that can be said to the service. What is not in it is not understood.
type order struct {
	Do    string `json:"do"`
	Place string `json:"place,omitempty"`
}

// Serve answers at the socket until ctx ends.
func (e *Engine) Serve(ctx context.Context, socket string) error {
	l, err := listen(socket)
	if err != nil {
		return err
	}
	defer context.AfterFunc(ctx, func() { _ = l.Close() })()
	var here guests
	for {
		c, err := l.Accept()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			e.log.Print("the socket: ", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		if !e.sys.mayAsk(c) {
			refuse(c)
			continue
		}
		here.heard(c)
		go func() {
			defer here.left(c)
			e.talk(ctx, c, &here)
		}()
	}
}

// guests are the connections that stand, and first the one that has said nothing for the longest time. It has to go when there
// are too many: whoever only keeps the places busy would keep the person from "off".
type guests struct {
	mu  sync.Mutex
	all []net.Conn
}

func (g *guests) heard(c net.Conn) {
	g.left(c)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.all = append(g.all, c); len(g.all) > mostAtOnce {
		_ = g.all[0].SetDeadline(time.Now()) // it closes itself: somebody may just be looking who is at its other end
		g.all = g.all[1:]
	}
}

func (g *guests) left(c net.Conn) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.all = slices.DeleteFunc(g.all, func(other net.Conn) bool { return other == c })
}

type refusal struct {
	Error Problem `json:"error"`
}

func refuse(c net.Conn) {
	_ = c.SetDeadline(time.Now().Add(time.Second))
	_ = json.NewEncoder(c).Encode(refusal{NotAllowed})
	_ = c.Close()
}

func (e *Engine) talk(ctx context.Context, c net.Conn, here *guests) {
	defer func() { _ = c.Close() }()
	defer context.AfterFunc(ctx, func() { _ = c.Close() })()
	lines := bufio.NewReaderSize(c, mostLine)
	for {
		_ = c.SetDeadline(time.Now().Add(quiet))
		line, err := lines.ReadSlice('\n') // never more than its buffer
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return
		}
		if !e.sys.mayAsk(c) { // somebody else may sit at the screen by now
			refuse(c)
			return
		}
		here.heard(c)
		if json.NewEncoder(c).Encode(e.answer(ctx, line)) != nil || err != nil {
			return
		}
	}
}

func (e *Engine) answer(ctx context.Context, line []byte) any {
	var o order
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if d.Decode(&o) != nil || d.Decode(&struct{}{}) != io.EOF || o.Place != "" && (o.Do != "on" || !placeName.MatchString(o.Place)) {
		return refusal{NotUnderstood}
	}
	switch o.Do {
	case "status":
		return e.Status(ctx)
	case "on":
		return e.on(o.Place)
	case "off":
		return e.off()
	case "places":
		all, err := e.places(ctx)
		if err != nil {
			return refusal{problem(err)}
		}
		return all
	}
	return refusal{NotUnderstood}
}

// Client asks the service of this computer.
type Client struct{ Socket string }

// Off and Status answer with how it is now; so does On, which goes to a place, or with "" to the last one or the nearest.
func (c Client) Off(ctx context.Context) (Status, error) {
	return ask[Status](ctx, c, order{Do: "off"})
}
func (c Client) On(ctx context.Context, place string) (Status, error) {
	return ask[Status](ctx, c, order{"on", place})
}
func (c Client) Status(ctx context.Context) (Status, error) {
	return ask[Status](ctx, c, order{Do: "status"})
}

// Places are where a computer is on now.
func (c Client) Places(ctx context.Context) (Places, error) {
	return ask[Places](ctx, c, order{Do: "places"})
}

// ErrNoService: nothing listens at the socket.
var ErrNoService = errors.New("the VPN is not installed on this computer, or it is just starting")

func ask[T any](ctx context.Context, c Client, o order) (answer T, err error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	s, err := dial(ctx, c.Socket)
	if err != nil {
		return answer, ErrNoService
	}
	defer func() { _ = s.Close() }()
	defer context.AfterFunc(ctx, func() { _ = s.Close() })()
	_ = json.NewEncoder(s).Encode(o) // whoever may not ask hears so, also when the other side has closed already
	line, err := bufio.NewReader(io.LimitReader(s, mostAnswer)).ReadBytes('\n')
	if err != nil {
		return answer, ErrNoService
	}
	var no refusal
	if json.Unmarshal(line, &no) == nil && no.Error != "" {
		return answer, no.Error
	}
	return answer, json.Unmarshal(line, &answer)
}
