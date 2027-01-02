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
	Do     string `json:"do"`
	Place  string `json:"place,omitempty"`
	Code   string `json:"code,omitempty"`   // of a paid month
	Device string `json:"device,omitempty"` // to take off it, or this one in an account
	// These two are of the account too.
	Customer string `json:"customer,omitempty"`
	Key      string `json:"key,omitempty"`
}

// isClear: nothing stands in it that the order does not know.
func (o order) isClear() bool {
	if o.Do == "sign-in" {
		return o.Place == "" && o.Code == "" && accountID.MatchString(o.Device) && accountID.MatchString(o.Customer) && accountKey.MatchString(o.Key)
	}
	return o.Customer == "" && o.Key == "" && (o.Place == "" || o.Do == "on" && placeName.MatchString(o.Place)) &&
		(o.Code == "" || o.Do == "month") &&
		(o.Device == "" || o.Do == "month-off" && deviceName.MatchString(o.Device))
}

// Serve answers at the socket until ctx ends.
func (e *Engine) Serve(ctx context.Context, socket string) error {
	l, err := listen(ctx, e.sys, socket)
	if err != nil {
		return err
	}
	defer context.AfterFunc(ctx, func() { _ = l.Close() })()
	here := guests{unknown: map[string]int{}, known: map[string][]guest{}}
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
			if !here.heard(who, c, false) {
				_ = c.Close()
				return
			}
			defer here.left(who, c)
			e.talk(ctx, c, func(waits bool) bool { return here.heard(who, c, waits) })
		}()
	}
}

// guests are the connections that stand, by account. Each account has places of its own, so nobody can take those of
// root or of the person at the screen.
type guests struct {
	mu      sync.Mutex
	unknown map[string]int
	known   map[string][]guest // they may ask. Whoever spoke last stands last
}

type guest struct {
	net.Conn
	waits bool // for its answer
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

// heard: c has come, or has asked something and waits, or has its answer. When there are too many, the one that has said
// nothing for the longest time gives way, or it would keep its own account from "off". There is no place only while all
// the others wait for their answers.
func (g *guests) heard(account string, c net.Conn, waits bool) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	all := slices.DeleteFunc(g.known[account], func(one guest) bool { return one.Conn == c })
	if len(all) == mostAtOnce {
		silent := slices.IndexFunc(all, func(one guest) bool { return !one.waits })
		if silent < 0 {
			return false
		}
		_ = all[silent].SetDeadline(time.Now()) // it closes itself: somebody may just be looking who is at its other end
		all = slices.Delete(all, silent, silent+1)
	}
	_ = c.SetDeadline(time.Now().Add(quiet))
	g.known[account] = append(all, guest{c, waits})
	return true
}

func (g *guests) left(account string, c net.Conn) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if all := slices.DeleteFunc(g.known[account], func(one guest) bool { return one.Conn == c }); len(all) > 0 {
		g.known[account] = all
	} else {
		delete(g.known, account)
	}
}

// Refusal is the answer to what cannot be done.
type Refusal struct {
	Why     Problem  `json:"error"`
	Devices []Device `json:"devices,omitempty"` // with MonthFull: the person chooses one to take off
}

func (r Refusal) Error() string { return r.Why.Error() }
func (r Refusal) Unwrap() error { return r.Why }

func refusal(err error) Refusal {
	var r Refusal
	if errors.As(err, &r) {
		return r
	}
	return Refusal{Why: problem(err)}
}

func refuse(c net.Conn) {
	_ = c.SetDeadline(time.Now().Add(time.Second))
	_ = json.NewEncoder(c).Encode(refusal(NotAllowed))
	_ = c.Close()
}

func (e *Engine) talk(ctx context.Context, c net.Conn, heard func(waits bool) bool) {
	defer func() { _ = c.Close() }()
	defer context.AfterFunc(ctx, func() { _ = c.Close() })()
	lines := bufio.NewReaderSize(c, mostLine)
	for {
		line, err := lines.ReadSlice('\n') // never more than its buffer
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return
		}
		if !e.sys.mayAsk(c) { // somebody else may sit at the screen by now
			refuse(c)
			return
		}
		if !heard(true) {
			return
		}
		answer := e.answer(ctx, e.sys.account(c), line)
		heard(false)
		if json.NewEncoder(c).Encode(answer) != nil || err != nil {
			return
		}
	}
}

// answer is for the account that asks.
func (e *Engine) answer(ctx context.Context, asks string, line []byte) any {
	var o order
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if d.Decode(&o) != nil || d.Decode(&struct{}{}) != io.EOF || !o.isClear() {
		return refusal(NotUnderstood)
	}
	var s Status
	err := error(NotUnderstood)
	switch o.Do {
	case "month", "month-off":
		if e.asksForAccount {
			return refusal(NotUnderstood)
		}
	case "sign-in", "sign-out":
		if !e.asksForAccount {
			return refusal(NotUnderstood)
		}
	}
	switch o.Do {
	case "status":
		return e.Status(ctx, asks)
	case "on":
		return e.on(asks, o.Place)
	case "off":
		return e.off(asks)
	case "places":
		var all Places
		if all, err = e.places(ctx); err == nil {
			return all
		}
	case "month":
		s, err = e.useMonth(ctx, o.Code)
	case "month-off":
		s, err = e.leaveMonth(ctx, o.Device)
	case "sign-in":
		s, err = e.signIn(ctx, asks, o.Device, o.Customer, o.Key)
	case "sign-out":
		s, err = e.signOut(asks)
	}
	if err != nil {
		return refusal(err)
	}
	return s
}

// Client asks the service of this computer.
type Client struct{ Socket string }

// Off and Status answer with how it is now; so does On, which goes to a place, or with "" to the last one or the nearest.
func (c Client) Off(ctx context.Context) (Status, error) {
	return ask[Status](ctx, c, order{Do: "off"})
}
func (c Client) On(ctx context.Context, place string) (Status, error) {
	return ask[Status](ctx, c, order{Do: "on", Place: place})
}
func (c Client) Status(ctx context.Context) (Status, error) {
	return ask[Status](ctx, c, order{Do: "status"})
}

// Month uses the paid month that has this code, or with "" asks once more with the one that is here. Five devices at most can: then the answer is a Refusal with all of them.
func (c Client) Month(ctx context.Context, code string) (Status, error) {
	return ask[Status](ctx, c, order{Do: "month", Code: code})
}

// MonthOff takes a device off that month, or with "" this computer.
func (c Client) MonthOff(ctx context.Context, device string) (Status, error) {
	return ask[Status](ctx, c, order{Do: "month-off", Device: device})
}

// SignIn gives the service the key that this device has got in the account of a person, SignOut takes it away from it.
func (c Client) SignIn(ctx context.Context, device, customer, key string) (Status, error) {
	return ask[Status](ctx, c, order{Do: "sign-in", Device: device, Customer: customer, Key: key})
}
func (c Client) SignOut(ctx context.Context) (Status, error) {
	return ask[Status](ctx, c, order{Do: "sign-out"})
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

// Say hands one line on as it is, and gives back the answer as it is: for a program whose page knows the contract itself.
func (c Client) Say(ctx context.Context, line []byte) (answer []byte, err error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	s, err := dial(ctx, c.Socket)
	if errors.Is(err, os.ErrPermission) { // on a Mac the file belongs to whoever sits there: the same answer, without the service
		return json.Marshal(refusal(NotAllowed))
	}
	if err != nil && ctx.Err() != nil { // so many wait already that it never was our turn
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
	var no Refusal
	if json.Unmarshal(line, &no) == nil && no.Why != "" {
		return answer, no
	}
	return answer, json.Unmarshal(line, &answer)
}
