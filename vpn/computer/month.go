package computer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

// A paid month of another device, by its code (docs/contracts/vpn-month-v1.md). The service keeps the code, because the
// month belongs to the number of this computer. Nobody gets it back from here, neither over the socket nor in the log.

// Device is one of those that use the month.
type Device struct {
	ID   string `json:"device"` // only for taking it off
	Kind string `json:"kind"`   // "iphone", "mac"; empty from an old app
	This bool   `json:"this"`
}

var deviceName = regexp.MustCompile(`^[0-9a-f]{8,64}$`)

// monthCode reads what a person types, or what the square code says.
func monthCode(typed string) (code string, ok bool) {
	code = strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(typed)), "IOGRID-MONTH:")
	code = strings.NewReplacer(" ", "", "-", "", "O", "0", "I", "1", "L", "1").Replace(code)
	return code, len(code) == 20 && strings.Trim(code, "0123456789ABCDEFGHJKMNPQRSTVWXYZ") == ""
}

func fingerprint(what, x string) string {
	sum := sha256.Sum256([]byte("ioGrid VPN month, " + what + "\n" + x))
	return hex.EncodeToString(sum[:])
}

// kind is what the other devices of the month read about this one.
var kind = strings.Replace(runtime.GOOS, "darwin", "mac", 1)

// month is what our server answers to a code.
type month struct {
	plan
	// Complete: nothing more is paid with this code. False while our server could not find that out.
	Complete bool     `json:"complete"`
	Devices  []Device `json:"devices"`
}

// reason is why it does not count here. To a month that is over our server does not say no: nobody is on it, and no day
// is paid. A day can also be paid by another code.
func (m month) reason() Problem {
	if len(m.Devices) == 0 && m.until() == "" {
		return MonthOver
	}
	return ""
}

// isUnclear: it has ended, and our server could not find out whether the next one is paid.
func (m month) isUnclear() bool { return len(m.Devices) == 0 && !m.Complete }

// month gives this computer a place on a paid month, and on those that follow. The same question again changes nothing.
// back: a person has entered the code, so the computer comes back if it was taken off.
func (s *server) month(ctx context.Context, me who, code string, back bool) (m month, err error) {
	status, answer, err := s.askMonth(ctx, "", map[string]any{"api_key": me.Number, "secret": fingerprint("code", code), "kind": kind, "back": back})
	if err != nil {
		return m, err
	}
	if json.Unmarshal(answer, &m) != nil {
		return month{}, ServiceDown // not from our server: a 404 of something before it says nothing about the code
	}
	switch no := saysNo(answer); {
	case status == http.StatusOK:
		return m, nil
	case status == http.StatusConflict && (no == TakenOff || no == MonthFull || no == MonthWornOut):
		return m, no
	case isNotThere(status, answer), status == http.StatusConflict && no != "": // or somebody has used it alone
		return m, NoMonth
	case status == http.StatusServiceUnavailable && no == tooManyNew:
		return m, ManyNew
	}
	return m, ServiceDown
}

// saysNo is the code with which our server says no, or "". Its answer is always {"code", "message"}.
func saysNo(answer []byte) Problem {
	var no struct{ Code Problem }
	_ = json.Unmarshal(answer, &no)
	return no.Code
}

func isNotThere(status int, answer []byte) bool {
	return status == http.StatusNotFound && saysNo(answer) == "not_found"
}

// takeOff takes a device off the month; without a device this computer.
func (s *server) takeOff(ctx context.Context, me who, code, device string) error {
	in := map[string]any{"api_key": me.Number, "secret": fingerprint("code", code)}
	if device != "" {
		in["device"] = device
	}
	status, answer, err := s.askMonth(ctx, "/take-off", in)
	if err != nil {
		return err
	}
	if status == http.StatusNoContent || isNotThere(status, answer) {
		return nil // or it was not on it
	}
	return ServiceDown
}

func (s *server) askMonth(ctx context.Context, path string, in map[string]any) (int, []byte, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return 0, nil, err
	}
	status, answer, err := s.ask(ctx, http.MethodPost, "/v1/vpn/months"+path, body, "")
	return status, bytes.TrimSpace(answer), err
}

// useMonth takes the code that a person has entered, or without one asks again with the one that is here. The one before
// stays until our server has said that nothing more is paid with it, and nothing is thrown away as long as the answer is
// not clear. A code whose month is over is kept too, because the next month can be paid with it, but it takes the place
// of none that is paid.
func (e *Engine) useMonth(ctx context.Context, typed string) (Status, error) {
	e.asking.Lock()
	defer e.asking.Unlock()
	code, ok := monthCode(typed)
	if typed == "" {
		code = e.codes()[0]
		ok = code != ""
	}
	if !ok {
		return Status{}, NoMonth
	}
	m, err := e.ours.month(ctx, e.memory.who, code, true)
	if problem(err) == MonthFull {
		for _, d := range m.Devices {
			e.shown[d.ID] = code // the person chooses one to take off
		}
		return Status{}, Refusal{MonthFull, m.Devices}
	}
	if err != nil {
		return Status{}, err
	}
	if m.isUnclear() {
		return Status{}, ServiceDown
	}
	isOver := len(m.Devices) == 0
	if isOver && m.until() != "" {
		return Status{}, MonthOver
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	was, before := e.memory.Month, e.memory.Before
	e.memory.Month = code
	e.memory.Before = slices.DeleteFunc(append(slices.Clone(before), was), func(c string) bool { return c == code || c == "" })
	if err := e.memory.save(); err != nil {
		e.memory.Month, e.memory.Before = was, before
		return Status{}, err
	}
	e.show(m.plan)
	e.stands(len(m.Devices), m.reason())
	if isOver {
		return Status{}, MonthOver
	}
	return e.status, nil
}

// leaveMonth takes a device off the month, without a name this computer: then it has its free amount again.
func (e *Engine) leaveMonth(ctx context.Context, device string) (Status, error) {
	e.asking.Lock()
	defer e.asking.Unlock()
	if device != "" {
		code := e.shown[device]
		if code == "" {
			return Status{}, NotUnderstood
		}
		err := e.ours.takeOff(ctx, e.memory.who, code, device)
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.status, err
	}
	for _, code := range e.codes() {
		if code == "" {
			continue
		}
		if err := e.ours.takeOff(ctx, e.memory.who, code, ""); err != nil {
			return Status{}, err
		}
		e.forget(code)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stands(0, "")
	e.status.PaidUntil, e.asked = "", time.Time{}
	return e.status, nil
}

// codes are the one in use, or "", and then those before it.
func (e *Engine) codes() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string{e.memory.Month}, e.memory.Before...)
}

func (e *Engine) forget(code string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.memory.Before = slices.DeleteFunc(slices.Clone(e.memory.Before), func(c string) bool { return c == code })
	if e.memory.Month == code {
		e.memory.Month, e.status.Devices = "", 0
	}
	e.keep()
}

// stands says how it is with the month in use. It needs mu.
func (e *Engine) stands(devices int, why Problem) {
	e.status.Devices = devices
	if e.status.MonthReason != why {
		e.status.MonthReason, e.memory.MonthReason = why, why
		e.keep()
	}
}

// look asks our server what this computer has. With the codes it asks now and then: a month that another device has
// paid since counts for this one only after that.
func (e *Engine) look(ctx context.Context) {
	e.asking.Lock()
	defer e.asking.Unlock()
	if e.asksForAccount {
		e.mu.Lock()
		// A number that is put aside is asked about once after each start, and then hardly ever: it is money.
		isNumber := e.mayBePaid() || e.isPast() && time.Since(e.joined) > time.Hour
		e.mu.Unlock()
		if isNumber {
			_ = e.lookAtNumber(ctx)
		} else {
			e.lookAtPurse(ctx)
		}
		return
	}
	p, err := e.ours.plan(ctx, e.memory.who)
	if err != nil {
		return
	}
	e.mu.Lock()
	hasEnded := e.status.PaidUntil != "" && p.until() == ""
	e.show(p)
	e.mu.Unlock()
	if hasEnded {
		e.joined = time.Time{}
	}
	if time.Since(e.joined) > time.Hour {
		e.join(ctx)
	}
}

// join asks with every code, and says whether all answers were clear. It needs asking.
func (e *Engine) join(ctx context.Context) (isClear bool) {
	isClear = true
	for i, code := range e.codes() {
		if code == "" {
			continue
		}
		m, err := e.ours.month(ctx, e.memory.who, code, false)
		if err == nil && m.isUnclear() {
			isClear = false // everything stays, and it asks again
			continue
		}
		why := problem(err)
		switch {
		case err == nil, why == TakenOff, why == MonthFull, why == MonthWornOut, why == NoMonth:
		default:
			return false // everything stays, and it asks again
		}
		// The one in use is kept for ever, unless somebody has taken this computer off.
		if why == TakenOff || i > 0 && (why == NoMonth || m.Complete) {
			e.forget(code)
		}
		e.mu.Lock()
		if err == nil {
			e.show(m.plan)
		}
		switch {
		case i > 0:
		case err == nil:
			e.stands(len(m.Devices), m.reason())
		case why != NoMonth:
			e.stands(0, why)
		}
		e.mu.Unlock()
	}
	if isClear {
		e.joined = time.Now()
	}
	return isClear
}

// isPaidAfterAll asks with the codes when the free amount is used up. Whoever asks already may take long, and the loop
// that calls this does not wait for it: the person may want it off.
func (e *Engine) isPaidAfterAll(ctx context.Context) bool {
	if !e.asking.TryLock() {
		return false
	}
	defer e.asking.Unlock()
	if time.Since(e.joined) > time.Minute {
		e.join(ctx)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.status.PaidUntil != ""
}

// show needs mu.
func (e *Engine) show(p plan) {
	if e.memory.Account != nil {
		return // the question was from before the person has signed in
	}
	e.status.Used, e.status.Free, e.status.PaidUntil = p.Used, p.Free, p.until()
	if e.status.PaidUntil == "" || !e.status.Reason.endsWithAMonth() {
		return
	}
	if e.wish.isOn && e.status.Since == "" {
		e.want(true, e.wish.place) // it waited for that on its own connection, and says so until it is on
		return
	}
	if e.status.Reason = ""; e.status.State == Failed {
		e.status.State = Off
	}
}
