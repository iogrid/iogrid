package builds

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

// A phone in the browser has no time limit, so nobody can hold its whole price ahead. Its hold
// grows instead while it runs, slice by slice: prepaid credit with a quota that is renewed, the
// pattern of RFC 8506. The credit that is left goes down with each slice, and the minutes that
// were used are charged once, at the end.
//
// billing-svc takes each slice once, by its number, and the number is stored here only after its
// answer. So a question may be repeated after a lost answer or a restart.
const (
	// sliceMinutes is how far ahead a phone is paid at most. Nobody sees this figure.
	sliceMinutes = 10
	// renewAhead is how much of that must be left; the next slice is asked for below it.
	renewAhead = 5 * time.Minute
	// moreAfter is how long a phone without credit waits before it asks again: somebody may
	// have paid in the meantime.
	moreAfter = 30 * time.Second
	// billingRetry is that time after a question without an answer.
	billingRetry = 10 * time.Second
	// billingGrace is how long a phone goes on when billing-svc does not answer, counted from
	// the end of what is paid. It is longer than a release of billing-svc with its way back or
	// a change of its database takes. The minutes are booked by the next slice that it answers,
	// so they cost us something only when it stays away: 15 minutes for each phone.
	billingGrace = 15 * time.Minute
)

// Quota says how long a phone may go on.
type Quota struct {
	// Until is when it ends, if its owner gets no more credit. Nil while there is enough.
	Until *time.Time
	// Over: it must end now. NoAnswer says that billing-svc is the reason, and not the credit.
	Over, NoAnswer bool
	// Away is how long nobody could use it until now. That time costs nothing, so every end that is
	// counted in minutes comes so much later.
	Away time.Duration
}

func (b *Build) endless() bool { return b.TimeoutSecs == NoTimeLimit }

// awayFor is how long nobody could use the phone b until now, or until it ended. In whole seconds, as
// billing-svc is told it, and a begun one counts for the customer.
func (s *Service) awayFor(ctx context.Context, b *Build, now time.Time) (time.Duration, error) {
	if b.Hold != nil && b.Hold.AwaySeconds != nil {
		return time.Duration(*b.Hold.AwaySeconds) * time.Second, nil
	}
	if s.noLine == nil || !b.endless() || b.StartedAt == nil {
		return 0, nil
	}
	if b.FinishedAt != nil {
		now = *b.FinishedAt
	}
	ran := now.Sub(*b.StartedAt)
	if ran <= 0 {
		return 0, nil
	}
	away, err := s.noLine(ctx, b.ID, *b.StartedAt, now)
	if err != nil {
		return 0, fmt.Errorf("the time without a line: %w", err)
	}
	return min((away + time.Second - 1).Truncate(time.Second), ran.Truncate(time.Second)), nil
}

func startedMinutes(d time.Duration) int { return max(1, int((d+time.Minute-1)/time.Minute)) }

// Renew takes the next slice for a running phone when it needs one. It is called every few
// seconds. An order from before there was credit is never over.
func (s *Service) Renew(ctx context.Context, b *Build) (Quota, error) {
	if !b.endless() || b.StartedAt == nil || b.Status.Terminal() {
		return Quota{}, nil
	}
	now := s.now()
	away, err := s.awayFor(ctx, b, now)
	if err != nil || !b.HoldsCredit() {
		return Quota{Away: away}, err
	}
	h := b.Hold
	if due := b.paidUntil(away).Sub(now) < renewAhead; due && !now.Before(h.askAgainAt()) {
		if h, err = s.nextSlice(ctx, b, now, away); err != nil {
			return Quota{}, err
		}
		b.Hold = h
	}
	until := b.paidUntil(away)
	switch {
	case h.Refused == credit.Insufficient:
		return Quota{Until: &until, Over: !now.Before(until), Away: away}, nil
	case h.Refused != "":
		// The workspace is frozen, its key withdrawn, or the hold is gone.
		return Quota{Over: true, Away: away}, nil
	case h.NoAnswerSince != nil:
		if until.Before(*h.NoAnswerSince) {
			until = *h.NoAnswerSince
		}
		over := !now.Before(until.Add(billingGrace))
		return Quota{Over: over, NoAnswer: over, Away: away}, nil
	}
	return Quota{Away: away}, nil
}

func (b *Build) paidUntil(away time.Duration) time.Time {
	return b.StartedAt.Add(time.Duration(b.Hold.ReservedMinutes)*time.Minute + away)
}

func (h *Hold) askAgainAt() time.Time {
	switch {
	case h.NoAnswerSince != nil:
		return h.AskedAt.Add(billingRetry)
	case h.Refused != "":
		return h.AskedAt.Add(moreAfter)
	}
	return time.Time{}
}

// nextSlice asks for the next slice and stores the answer, also that there was none. It returns
// the hold as it is then.
func (s *Service) nextSlice(ctx context.Context, b *Build, now time.Time, away time.Duration) (*Hold, error) {
	slice := b.Hold.Slice + 1
	ask, cancel := context.WithTimeout(ctx, billingWait)
	got, err := s.credit.Extend(ask, b.ID, b.WorkspaceID, slice, startedMinutes(now.Sub(*b.StartedAt)-away)+sliceMinutes)
	cancel()
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err() // we stop; that says nothing about billing-svc
	}
	refused, answered := refusedBy(err)
	if err != nil && !answered {
		s.logger.WarnContext(ctx, "no answer about the credit of a running phone", "build_id", b.ID, "err", err)
	}
	stored, err := s.store.Update(ctx, b.ID, func(curr *Build) error {
		if !curr.HoldsCredit() || curr.Hold.Slice >= slice {
			return nil // it has ended, or another process has asked too and was first
		}
		curr.Hold.AskedAt = now
		switch {
		case !answered:
			if curr.Hold.NoAnswerSince == nil {
				curr.Hold.NoAnswerSince = &now
			}
			return nil
		case refused != "":
			curr.Hold.Refused = refused
		default:
			curr.Hold.Hold, curr.Hold.Slice, curr.Hold.Refused = *got, slice, ""
		}
		curr.Hold.NoAnswerSince = nil
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("store a slice: %w", err)
	}
	return stored.Hold, nil
}

// refusedBy splits the outcome of a question to billing-svc: the code of its "no", and whether it
// has answered at all. "Later" is no answer.
func refusedBy(err error) (code string, answered bool) {
	if err == nil {
		return "", true
	}
	if no := (*credit.Refusal)(nil); errors.As(err, &no) && no.Code != credit.TryLater {
		return no.Code, true
	}
	return "", false
}

// lastSlice lets the hold of a phone that has ended cover the minutes that it ran, because a
// charge is never more than the hold. They are fewer when billing-svc did not answer in the last
// minutes. What there is no credit for is not charged.
func (s *Service) lastSlice(ctx context.Context, b *Build, minutes int) error {
	if !b.HoldsCredit() || !b.endless() {
		return nil
	}
	have := b.Hold.ReservedMinutes
	// Two, because the answer to the first one may have been lost before: then its number is
	// used up, and stands for fewer minutes.
	for slice := b.Hold.Slice + 1; have < minutes && slice <= b.Hold.Slice+2; slice++ {
		ask, cancel := context.WithTimeout(ctx, billingWait)
		got, err := s.credit.Extend(ask, b.ID, b.WorkspaceID, slice, minutes)
		cancel()
		if refused, answered := refusedBy(err); !answered {
			return fmt.Errorf("hold the last minutes: %w", err)
		} else if refused != "" {
			return nil
		}
		have = got.ReservedMinutes
	}
	return nil
}
