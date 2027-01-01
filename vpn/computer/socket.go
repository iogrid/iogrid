package computer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"slices"
	"sync"
	"syscall"
	"time"
)

const (
	mostLine    = 256              // bytes that somebody may say at once
	mostAtOnce  = 16               // connections of one account
	mostUnknown = 8                // those of them for which the system still looks whether the account may ask
	quiet       = 30 * time.Second // after that it ends
)

// order is all that can be said to the service. What is not in it is not understood.
type order struct {
	Do    string `json:"do"`
	Place string `json:"place,omitempty"`
}

// Serve answers at the socket until ctx ends.
func (e *Engine) Serve(ctx context.Context, socket string) error {
	// What an earlier run has left. Only the system can write in this folder.
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	// Everybody may knock. Who it is decides, and that the system says.
	if err := os.Chmod(socket, 0o666); err != nil {
		return errors.Join(err, l.Close())
	}
	defer context.AfterFunc(ctx, func() { _ = l.Close() })()
	here := guests{unknown: map[string]int{}, known: map[string][]net.Conn{}}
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
		// Nobody may keep this loop busy for the others, so whatever takes time comes after it.
		who := e.sys.account(c)
		if !here.comes(who) {
			_ = c.Close()
			continue
		}
		go func() {
			may := e.sys.mayAsk(c)
			here.isKnown(who)
			if !may {
				refuse(c)
				return
			}
			here.heard(who, c)
			defer here.left(who, c)
			e.talk(ctx, c, func() { here.heard(who, c) })
		}()
	}
}

// guests are the connections that stand, by account. Each account has places of its own, so nobody can take those of
// root or of the person at the screen.
type guests struct {
	mu      sync.Mutex
	unknown map[string]int
	// known may ask. First the one that has said nothing for the longest time: it has to go when there are too many, or
	// it would keep its own account from "off".
	known map[string][]net.Conn
}

// comes: there is a place for one more that nobody knows yet.
func (g *guests) comes(account string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if account == "" || g.unknown[account] == mostUnknown {
		return false
	}
	g.unknown[account]++
	return true
}

func (g *guests) isKnown(account string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.unknown[account]--; g.unknown[account] == 0 {
		delete(g.unknown, account)
	}
}

func (g *guests) heard(account string, c net.Conn) {
	g.left(account, c)
	g.mu.Lock()
	defer g.mu.Unlock()
	all := append(g.known[account], c)
	if len(all) > mostAtOnce {
		_ = all[0].SetDeadline(time.Now()) // it closes itself: somebody may just be looking who is at its other end
		all = all[1:]
	}
	g.known[account] = all
}

func (g *guests) left(account string, c net.Conn) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if all := slices.DeleteFunc(g.known[account], func(other net.Conn) bool { return other == c }); len(all) > 0 {
		g.known[account] = all
	} else {
		delete(g.known, account)
	}
}

type refusal struct {
	Error Problem `json:"error"`
}

func refuse(c net.Conn) {
	_ = c.SetDeadline(time.Now().Add(time.Second))
	_ = json.NewEncoder(c).Encode(refusal{NotAllowed})
	_ = c.Close()
}

func (e *Engine) talk(ctx context.Context, c net.Conn, heard func()) {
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
		heard()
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

var (
	// ErrNoService: nothing listens at the socket.
	ErrNoService = errors.New("the VPN is not installed on this computer, or it is just starting")
	// ErrNoAnswer: something does, and does not say a word.
	ErrNoAnswer = errors.New("the VPN is installed on this computer but does not answer; try again in a moment")
)

// dial waits while so many knock that the system has no place for one more.
func dial(ctx context.Context, socket string) (net.Conn, error) {
	for {
		c, err := new(net.Dialer).DialContext(ctx, "unix", socket)
		if !errors.Is(err, syscall.EAGAIN) {
			return c, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// Say hands one line on as it is, and gives back the answer as it is: for a program whose page knows the contract itself.
func (c Client) Say(ctx context.Context, line []byte) (answer []byte, err error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	s, err := dial(ctx, c.Socket)
	if errors.Is(err, syscall.EAGAIN) {
		return nil, ErrNoAnswer
	}
	if err != nil {
		return nil, ErrNoService
	}
	defer func() { _ = s.Close() }()
	defer context.AfterFunc(ctx, func() { _ = s.Close() })()
	_ = json.NewEncoder(s).Encode(json.RawMessage(line)) // whoever may not ask hears so, also when the other side has closed already
	answer, err = bufio.NewReader(io.LimitReader(s, mostAnswer)).ReadBytes('\n')
	if err != nil {
		return nil, ErrNoAnswer
	}
	return answer, nil
}

func ask[T any](ctx context.Context, c Client, o order) (answer T, err error) {
	line, err := json.Marshal(o)
	if err != nil {
		return answer, err
	}
	if line, err = c.Say(ctx, line); err != nil {
		return answer, err
	}
	var no refusal
	if json.Unmarshal(line, &no) == nil && no.Error != "" {
		return answer, no.Error
	}
	return answer, json.Unmarshal(line, &answer)
}
