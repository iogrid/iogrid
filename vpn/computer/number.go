package computer

import (
	"context"
	"time"
)

// Until version 0.1.24 a computer was only a number for our server, and a month could be paid on it. Whoever has paid on
// Windows or Linux keeps that until it is over. Then the number has had its time, as it has at once where nothing is paid,
// and the VPN asks for an account. A number and an account are never used beside each other.

// What the memory says about the number, beside the day until which it is paid.
const (
	unclear = "?"  // our server has not said yet whether anything is paid on it
	useless = "no" // nothing is, and nobody asks with it again
)

// takeOver looks once at what the version before has left here. It needs no lock: nothing runs yet.
func (e *Engine) takeOver() {
	m := e.memory
	if m.Paid != "" {
		return
	}
	if m.Paid = unclear; m.Account != nil || m.isNew && !m.isBack {
		m.Paid = useless
	}
	if m.Paid == useless {
		m.Month, m.Before, m.MonthReason = "", nil, ""
	}
	m.Left = m.Account == nil // nobody was signed out here
	e.keep()
}

// mayBePaid: this computer has no account, and there is or may be a month on its number. It needs mu.
func (e *Engine) mayBePaid() bool {
	m := e.memory
	return e.asksForAccount && m.Account == nil && m.Paid != "" && m.Paid != useless
}

// isPaid: until now there is. It needs mu.
func (e *Engine) isPaid() bool {
	until, err := time.Parse(time.RFC3339, e.memory.Paid)
	return err == nil && e.mayBePaid() && time.Now().Before(until)
}

// clearNumber asks our server before the number is used, when it is not known that a month is paid on it. It is for the
// loop, and ends when somebody wants something else.
func (e *Engine) clearNumber(ctx context.Context) error {
	e.mu.Lock()
	isClear := !e.mayBePaid() || e.isPaid()
	e.mu.Unlock()
	if isClear {
		return nil
	}
	for !e.asking.TryLock() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	defer e.asking.Unlock()
	return e.lookAtNumber(ctx)
}

// lookAtNumber asks until when the number is paid, also with the codes that somebody has entered here. It needs asking.
func (e *Engine) lookAtNumber(ctx context.Context) error {
	p, err := e.ours.plan(ctx, e.memory.who)
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.show(p)
	isPaid := e.status.PaidUntil != ""
	e.mu.Unlock()
	if !isPaid && !e.join(ctx) {
		return ServiceDown
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.mayBePaid() {
		return nil // somebody has signed in meanwhile
	}
	if until := e.status.PaidUntil; until != "" {
		if e.memory.Paid != until {
			e.memory.Paid = until
			e.keep()
		}
		return nil
	}
	// Whoever had a month hears that it has ended. Where there was none the VPN has lived from the free amount.
	why := MonthEnded
	if e.memory.Paid == unclear {
		why = SignedOut
	}
	isOn := e.wish.isOn
	e.memory.WasOn = isOn && why == SignedOut
	e.leaveNumber()
	e.keep()
	if e.over = why; !isOn && why == MonthEnded {
		e.status.State, e.status.Reason = Off, why
	}
	e.wake()
	return why
}

// leaveNumber forgets everything about it but the number itself. It needs mu.
func (e *Engine) leaveNumber() {
	m := e.memory
	if m.Paid == "" || m.Paid == useless {
		return
	}
	m.Paid, m.Month, m.Before, m.MonthReason, m.Left = useless, "", nil, "", m.Account == nil
	s := &e.status
	s.Used, s.Free, s.PaidUntil, s.Devices, s.MonthReason = 0, 0, "", 0, ""
}
