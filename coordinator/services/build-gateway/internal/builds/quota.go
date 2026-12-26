package builds

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

// A phone in the browser has no time limit, so nobody can hold its whole price ahead. Its hold
// grows instead while it runs, slice by slice: prepaid credit with a quota that is renewed, the
// pattern of RFC 8506. The credit that is left goes down with each slice.
//
// A slice also says what was used until then, and by whose Mac: billing-svc charges that and the
// owner earns it while the phone still runs. The end charges the rest. The figure counts from the
// begin of the phone, so nothing is charged twice, and what a slice could not say, the next one
// does: as long as the owner is not known, for example. It counts full minutes, for only the end
// knows whether the last one was begun: the phone may have stopped a moment ago. A phone on somebody's own Mac costs him
// nothing, so it gives its hold back and takes no slices.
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
	// the end of what is paid. Only its owner or an empty balance ends a phone, and a fault of
	// ours is neither. The minutes are booked by the next slice that billing-svc answers, or at
	// the end, so we lose only what there is no credit for then: at most a day for each phone.
	billingGrace = 24 * time.Hour
	// freeAway is how long a phone may be without a line and cost nothing, all its gaps together. On
	// top comes a twentieth of the time that it runs (freeShare). A Mac that has really lost its line
	// gives the order back after 15 to 20 minutes. So behind a longer gap is a Mac that is well, and
	// then the app itself may have silenced our program in the machine, to have the Mac for nothing.
	freeAway  = 20 * time.Minute
	freeShare = 20
	// freeAwayDay is how much all phones of a workspace may have free in a day: whoever opens a phone
	// again and again would else get freeAway each time.
	freeAwayDay = time.Hour
)

// Quota says how long a phone may go on.
type Quota struct {
	// Until is when it ends, if its owner gets no more credit. Nil while there is enough.
	Until *time.Time
	// Over: it must end now. NoAnswer says that billing-svc is the reason, and not the credit.
	Over, NoAnswer bool
	// Away is the time without a line until now that costs nothing (awayFor). Every end that is
	// counted in minutes comes so much later.
	Away time.Duration
}

func (b *Build) endless() bool { return b.TimeoutSecs == NoTimeLimit }

// awayFor is how long nobody could use the phone b until now, or until it ended, as far as that is
// free: what is longer is charged like any other time, and ends nothing by itself. In whole seconds,
// as billing-svc is told it, and a begun one counts for the customer.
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
	if away == 0 {
		return 0, nil
	}
	// Only those that had ended when this one was ordered: what is free for a phone must not become less while it runs.
	before, err := s.store.AwayBefore(ctx, b.WorkspaceID, b.SubmittedAt.Add(-24*time.Hour), b.SubmittedAt)
	if err != nil {
		return 0, err
	}
	free := min(freeAway, max(0, freeAwayDay-before)) + ran/freeShare
	away = (away + time.Second - 1).Truncate(time.Second)
	return min(away, free.Truncate(time.Second), ran.Truncate(time.Second)), nil
}

func startedMinutes(d time.Duration) int { return max(1, int((d+time.Minute-1)/time.Minute)) }

func fullMinutes(d time.Duration) int { return max(0, int(d/time.Minute)) }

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
	case b.onOwnMac():
		return Quota{Away: away}, nil // it costs nothing, also while its hold could not be closed yet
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
	slice, ran := b.Hold.Slice+1, now.Sub(*b.StartedAt)-away
	owner, err := s.ownerOf(ctx, b)
	if err != nil {
		s.logger.WarnContext(ctx, "a slice of a phone that nobody earns yet", "build_id", b.ID, "err", err)
	}
	if b.orderedBy(owner) {
		return s.giveBack(ctx, b, owner, now)
	}
	ask, cancel := context.WithTimeout(ctx, billingWait)
	got, err := s.credit.Extend(ask, b.ID, b.WorkspaceID, slice, startedMinutes(ran)+sliceMinutes, b.use(owner, fullMinutes(ran)))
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
		curr.Hold.Owner = cmp.Or(curr.Hold.Owner, owner)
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

// giveBack ends the hold of a phone on somebody's own Mac: he pays nothing for it, so it must not
// run out of credit. The owner is stored first, so that billing-svc is told the same each time.
// Without an answer it is asked again.
func (s *Service) giveBack(ctx context.Context, b *Build, owner string, now time.Time) (*Hold, error) {
	b, err := s.store.Update(ctx, b.ID, func(curr *Build) error {
		curr.Hold.Owner, curr.Hold.AskedAt = cmp.Or(curr.Hold.Owner, owner), now
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("store whose Mac it is: %w", err)
	}
	if !b.HoldsCredit() || !b.onOwnMac() || b.Status.Terminal() {
		return b.Hold, nil // another process was first, or it has ended, and its end closes the hold
	}
	closed, err := s.closeHold(ctx, b)
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err() // we stop; that says nothing about billing-svc
	}
	if err != nil {
		s.logger.WarnContext(ctx, "the hold of a phone on its owner's Mac is still open", "build_id", b.ID, "err", err)
	}
	stored, err := s.store.Update(ctx, b.ID, func(curr *Build) error {
		switch {
		case !curr.HoldsCredit():
		case closed != nil:
			curr.Hold.Hold, curr.Hold.Open, curr.Hold.Refused, curr.Hold.NoAnswerSince = *closed, false, "", nil
		case curr.Hold.NoAnswerSince == nil:
			curr.Hold.NoAnswerSince = &now
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("store that the hold is closed: %w", err)
	}
	return stored.Hold, nil
}

// use is what the next slice charges: nothing as long as the owner is not known.
func (b *Build) use(owner string, minutes int) *credit.Use {
	if owner == "" || owner == NoOwner {
		return nil
	}
	return &credit.Use{Minutes: minutes, ProviderID: b.ProviderID, OwnerID: owner, OrderedBy: b.SubmittedByUserID}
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
		got, err := s.credit.Extend(ask, b.ID, b.WorkspaceID, slice, minutes, nil) // Close says whose Mac it was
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
