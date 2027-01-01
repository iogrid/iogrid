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

// Socket is where the service listens. docs/contracts/vpn-computer-v1.md says what is spoken there.
const Socket = "/var/run/iogrid-vpn.sock"

const (
	mostLine   = 256              // bytes that somebody may say at once
	mostAtOnce = 16               // connections
	quiet      = 30 * time.Second // after that it ends
)

// order is all that can be said to the service. What is not in it is not understood.
type order struct {
	Do     string `json:"do"`
	Place  string `json:"place,omitempty"`
	Code   string `json:"code,omitempty"`   // of a paid month
	Device string `json:"device,omitempty"` // to take off it
}

// isClear: nothing stands in it that the order does not know.
func (o order) isClear() bool {
	return (o.Place == "" || o.Do == "on" && placeName.MatchString(o.Place)) &&
		(o.Code == "" || o.Do == "month") &&
		(o.Device == "" || o.Do == "month-off" && deviceName.MatchString(o.Device))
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
	// Who may order is asked of the system below, for each line. The rights of the file only keep the crowd away.
	if d, ok := e.sys.(doorkeeper); ok {
		err = errors.Join(os.Chmod(socket, 0o600), d.opens(socket))
		go func() {
			look := time.NewTicker(time.Second)
			defer look.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-look.C:
					_ = d.opens(socket) // somebody else may have sat down
				}
			}
		}()
	} else {
		err = os.Chmod(socket, 0o666)
	}
	if err != nil {
		return errors.Join(err, l.Close())
	}
	defer context.AfterFunc(ctx, func() { _ = l.Close() })()
	var here callers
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
		who := c.(*net.UnixConn)
		if !e.sys.mayAsk(who) {
			refuse(c)
			continue
		}
		if one := here.come(who); one != nil {
			go func() {
				defer here.goes(one)
				e.talk(ctx, one)
			}()
		}
	}
}

// callers are those who are connected. When there is no room, whoever has said nothing for the longest time gives way: a
// program that only holds its connections must keep nobody from switching the VPN off.
type callers struct {
	mu  sync.Mutex
	all []*caller // whoever spoke last stands last
}

type caller struct {
	*net.UnixConn
	here      *callers
	isWaiting bool // for its answer
}

// come answers with nil where there is no room.
func (h *callers) come(c *net.UnixConn) *caller {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.all) == mostAtOnce {
		silent := slices.IndexFunc(h.all, func(one *caller) bool { return !one.isWaiting })
		if silent < 0 {
			_ = c.Close()
			return nil
		}
		_ = h.all[silent].Close()
		h.all = slices.Delete(h.all, silent, silent+1)
	}
	one := &caller{UnixConn: c, here: h}
	h.all = append(h.all, one)
	return one
}

func (h *callers) goes(one *caller) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.all = slices.DeleteFunc(h.all, func(c *caller) bool { return c == one })
}

// waits says whether it does so for an answer, and hears whether it still has its place.
func (c *caller) waits(isWaiting bool) bool {
	c.here.mu.Lock()
	defer c.here.mu.Unlock()
	i := slices.Index(c.here.all, c)
	if i < 0 {
		return false
	}
	c.isWaiting = isWaiting
	c.here.all = append(slices.Delete(c.here.all, i, i+1), c)
	return true
}

// Refusal is the answer to what cannot be done.
type Refusal struct {
	Why     Problem  `json:"error"`
	Devices []Device `json:"devices,omitempty"` // with MonthFull: the person chooses one to take off
}

func (r Refusal) Error() string { return r.Why.Error() }
func (r Refusal) Unwrap() error { return r.Why }

func refused(err error) Refusal {
	var r Refusal
	if errors.As(err, &r) {
		return r
	}
	return Refusal{Why: problem(err)}
}

func refuse(c net.Conn) {
	_ = c.SetDeadline(time.Now().Add(time.Second))
	_ = json.NewEncoder(c).Encode(refused(NotAllowed))
	_ = c.Close()
}

func (e *Engine) talk(ctx context.Context, c *caller) {
	defer func() { _ = c.Close() }()
	defer context.AfterFunc(ctx, func() { _ = c.Close() })()
	lines := bufio.NewReaderSize(c, mostLine)
	for {
		_ = c.SetDeadline(time.Now().Add(quiet))
		line, err := lines.ReadSlice('\n') // never more than its buffer
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return
		}
		if !c.waits(true) {
			return
		}
		if !e.sys.mayAsk(c.UnixConn) { // somebody else may sit at the screen by now
			refuse(c)
			return
		}
		answer := e.answer(ctx, line)
		_ = c.SetDeadline(time.Now().Add(quiet)) // our server may have taken the time of before
		if json.NewEncoder(c).Encode(answer) != nil || err != nil || !c.waits(false) {
			return
		}
	}
}

func (e *Engine) answer(ctx context.Context, line []byte) any {
	var o order
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if d.Decode(&o) != nil || d.Decode(&struct{}{}) != io.EOF || !o.isClear() {
		return refused(NotUnderstood)
	}
	var s Status
	err := error(NotUnderstood)
	switch o.Do {
	case "status":
		return e.Status(ctx)
	case "on":
		return e.on(o.Place)
	case "off":
		return e.off()
	case "places":
		var all Places
		if all, err = e.places(ctx); err == nil {
			return all
		}
	case "month":
		s, err = e.useMonth(ctx, o.Code)
	case "month-off":
		s, err = e.leaveMonth(ctx, o.Device)
	}
	if err != nil {
		return refused(err)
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

// Places are where a computer is on now.
func (c Client) Places(ctx context.Context) (Places, error) {
	return ask[Places](ctx, c, order{Do: "places"})
}

// ErrNoService: nothing listens at the socket.
var ErrNoService = errors.New("the VPN is not installed on this computer, or it is just starting")

func ask[T any](ctx context.Context, c Client, o order) (answer T, err error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	s, err := new(net.Dialer).DialContext(ctx, "unix", c.Socket)
	if errors.Is(err, os.ErrPermission) {
		return answer, Refusal{Why: NotAllowed}
	}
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
	var no Refusal
	if json.Unmarshal(line, &no) == nil && no.Why != "" {
		return answer, no
	}
	return answer, json.Unmarshal(line, &answer)
}
