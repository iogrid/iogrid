package builds

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

// The customer pays from their prepaid balance (ADR 0004). A build and its credit are in two
// databases, so this is a saga that build-gateway leads: each step is stored here, is asked
// from billing-svc by the id of the build until there is an answer, and does nothing the
// second time.
//
//	awaiting_credit   billing-svc is asked to reserve (takeCredit)
//	queued ...        and before each hand-over whether that credit is still good (mayStart)
//	while a phone     its hold is renewed, slice by slice, and each slice charges what was used
//	runs              until then (quota.go)
//	a final status    SettleDue is the outbox: the build is charged, or its credit given back
//	                  (settle), repeated by finishEnded
//
// Without an answer from there no build begins, and none that runs is stopped.

// Credit is the ledger of billing-svc, see internal/credit.
type Credit interface {
	Reserve(ctx context.Context, o credit.Order) (*credit.Hold, error)
	Good(ctx context.Context, buildID string) (string, error)
	Extend(ctx context.Context, buildID, workspaceID string, slice, minutes int, use *credit.Use) (*credit.Hold, error)
	Close(ctx context.Context, buildID, workspaceID string, run *credit.Run) (*credit.Hold, error)
	Alarm(ctx context.Context, kind, reference, text string) error
	Account(ctx context.Context, workspaceID string) (credit.Account, error)
}

const (
	// billingWait bounds one request to billing-svc.
	billingWait = 3 * time.Second
	// creditWait is how long a build waits for somebody to send its order again, when nobody
	// knows whether its credit is reserved.
	creditWait = 10 * time.Minute
	// alarmAfter is how long after its end a build may stay without its charge until a person
	// has to look.
	alarmAfter = time.Hour
	// ownerWait is how long a build that has ended waits for the name of its Mac's owner. Then
	// the customer gets the rest of his credit back, and the owner is named afterwards.
	ownerWait = 10 * time.Minute
)

// ErrBillingUnavailable: nobody knows whether there is credit for the order.
var ErrBillingUnavailable = errors.New("your credit cannot be checked at the moment; nothing was charged, send the order again in a few seconds")

// takeCredit reserves what b may cost at most. With enough credit the build goes on, with too
// little it is gone. If nobody knows, an order that can be sent again waits for that, and the
// others end.
func (s *Service) takeCredit(ctx context.Context, b *Build, again bool) (*Build, error) {
	o := credit.Order{
		BuildID: b.ID, WorkspaceID: b.WorkspaceID, APIKey: b.Hold.APIKey,
		TimeoutSecs: cmp.Or(b.TimeoutSecs, DefaultTimeoutSecs), Platform: b.Platform,
	}
	if b.endless() {
		o.PhoneID = b.Hold.PhoneID
		o.TimeoutSecs, o.Renewable = sliceMinutes*60, true
	}
	ask, cancel := context.WithTimeout(ctx, billingWait)
	hold, err := s.credit.Reserve(ask, o)
	cancel()
	// From here on the answer is stored, also for a customer who has hung up.
	store, cancel := context.WithTimeout(context.WithoutCancel(ctx), rejectTimeout)
	defer cancel()
	if err == nil {
		b, first, err := s.credited(store, b.ID, hold)
		if err != nil || !first || b.Status != StatusQueued {
			return b, err
		}
		return s.dispatch(ctx, b)
	}
	var no *credit.Refusal
	if !errors.As(err, &no) {
		s.logger.Warn("submit: no answer about the credit",
			slog.String("build_id", b.ID), slog.String("error", err.Error()))
		if !again {
			if _, err := s.uncredited(store, b.ID, "its credit could not be checked; order it again"); err != nil {
				s.logger.Warn("submit: a build without credit has not ended, it will in a few minutes",
					slog.String("build_id", b.ID), slog.String("error", err.Error()))
			}
		}
		return nil, fmt.Errorf("%w: %w", ErrBillingUnavailable, err)
	}
	switch no.Code {
	case credit.Insufficient, credit.Frozen, credit.DailyLimit, credit.TryLater:
		if err := s.store.RemoveUnpaid(store, b.ID); err != nil {
			s.logger.Warn("submit: a refused build is still there, it ends in a few minutes",
				slog.String("build_id", b.ID), slog.String("error", err.Error()))
		}
		return nil, no
	}
	// Its hold is closed: the build has ended, or it will never get credit.
	s.logger.Warn("submit: no credit for this build any more",
		slog.String("build_id", b.ID), slog.String("error", err.Error()))
	return s.uncredited(store, b.ID, "the credit for it is no longer reserved; order it again")
}

// credited lets a build with credit go on. Of several requests that got the same answer only
// the first one does it.
func (s *Service) credited(ctx context.Context, id string, hold *credit.Hold) (b *Build, first bool, err error) {
	b, err = s.store.Update(ctx, id, func(curr *Build) error {
		first = curr.Status == StatusAwaitingCredit
		if !first {
			return nil // cancelled meanwhile, or another request was faster
		}
		curr.Hold.Hold = *hold
		if curr.Source == SourceUpload {
			curr.Status = StatusAwaitingSource
			return nil
		}
		now := s.now()
		curr.Status, curr.QueuedAt = StatusQueued, &now
		return nil
	})
	return b, first, err
}

// uncredited ends a build that still waits for its credit.
func (s *Service) uncredited(ctx context.Context, id, why string) (*Build, error) {
	b, err := s.applyStatus(ctx, id, statusUpdate{
		next: StatusRejected, note: why, exitCode: -1, onlyFrom: StatusAwaitingCredit, failure: FailureMachine,
	})
	if errors.Is(err, ErrInvalidTransition) {
		return s.store.GetByIDInternal(ctx, id)
	}
	return b, err
}

// expireCredit ends a build whose order nobody has sent again.
func (s *Service) expireCredit(ctx context.Context, b *Build) {
	last := b.SubmittedAt
	if b.Hold != nil {
		last = b.Hold.AskedAt
	}
	if s.now().Sub(last) < creditWait {
		return
	}
	if _, err := s.uncredited(ctx, b.ID, "its credit could not be checked within 10 minutes; order it again"); err != nil {
		s.logger.Warn("reap: build without credit not ended",
			slog.String("build_id", b.ID), slog.String("error", err.Error()))
	}
}

// notGood is what the customer reads when a build is not handed over, by the reason of
// billing-svc.
var notGood = map[string]string{
	"account_frozen": "the credit of this workspace is frozen; nothing was charged",
	"key_revoked":    "the API key that ordered it was revoked; nothing was charged",
}

// mayStart is asked before each hand-over of b to a machine. A build that must not start any
// more has ended after it.
func (s *Service) mayStart(ctx context.Context, b *Build) error {
	if b.Status == StatusAwaitingCredit {
		return ErrInvalidTransition
	}
	if b.Hold == nil || b.StartedAt != nil {
		return nil // from before orders took credit, or it runs
	}
	ask, cancel := context.WithTimeout(ctx, billingWait)
	defer cancel()
	why, err := s.credit.Good(ask, b.ID)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBillingUnavailable, err)
	}
	if why == "" {
		return nil
	}
	s.logger.Warn("job: the credit of this build is not good any more",
		slog.String("build_id", b.ID), slog.String("reason", why))
	ended, err := s.applyStatus(ctx, b.ID, statusUpdate{
		next: StatusRejected, exitCode: -1, withdraw: true, failure: FailureRefused, end: EndNotGood,
		note: cmp.Or(notGood[why], "the credit for it is no longer reserved; nothing was charged, order it again"),
	})
	if err != nil {
		return err
	}
	s.withdraw(ctx, ended)
	return ErrInvalidTransition
}

// settle does what is left to do with the money of a build that has ended: billing-svc closes its
// hold, and then counts its minutes. In this order, because the usage page has to say as many as
// were charged. SettleDue stays set until both are done, and ReapStale tries again. The second
// time neither changes anything there.
func (s *Service) settle(ctx context.Context, b *Build) {
	ctx, cancel := context.WithTimeout(ctx, settleRetry)
	defer cancel()
	b, err := s.countPhone(ctx, b)
	if err != nil {
		s.logger.Warn("build not settled yet, will be tried again", slog.String("build_id", b.ID), slog.String("error", err.Error()))
		return
	}
	var closed *credit.Hold
	if b.HoldsCredit() || b.Hold != nil && b.Hold.ownerMissing() {
		var oerr, cerr error
		if b, oerr = s.nameOwner(ctx, b); oerr != nil {
			err = errors.Join(err, oerr)
		}
		if oerr == nil || b.HoldsCredit() && s.now().Sub(*b.FinishedAt) >= ownerWait {
			closed, cerr = s.closeHold(ctx, b)
			err = errors.Join(err, cerr)
		}
	}
	if closed != nil {
		hold, ended := *b.Hold, *b
		hold.Hold, hold.Open = *closed, false
		ended.Hold = &hold
		b = &ended
	}
	if !b.HoldsCredit() && (b.Hold == nil || b.Hold.End == EndCharged || b.Hold.End == EndOwn) {
		err = errors.Join(err, s.emitMetering(ctx, b))
	}
	if err == nil || closed != nil {
		_, uerr := s.store.Update(ctx, b.ID, func(curr *Build) error {
			if closed != nil {
				curr.Hold.Hold, curr.Hold.Open = *closed, false
			}
			if err == nil {
				now := s.now()
				curr.SettleDue, curr.SettledAt = nil, &now
			}
			return nil
		})
		err = errors.Join(err, uerr)
	}
	if err != nil {
		s.logger.Warn("build not settled yet, will be tried again",
			slog.String("build_id", b.ID), slog.String("error", err.Error()))
	}
}

// countPhone takes down which time of a phone that has ended is paid, before anybody is told what
// it ran. It may be known better later, but it is not said again. One that never showed a picture is free.
func (s *Service) countPhone(ctx context.Context, b *Build) (*Build, error) {
	if b.Hold == nil || !b.endless() || b.StartedAt == nil || b.FinishedAt == nil || b.Hold.AwaySeconds != nil {
		return b, nil
	}
	c, err := s.counts(ctx, b, *b.FinishedAt)
	if err != nil {
		return b, err
	}
	stored, err := s.store.Update(ctx, b.ID, func(curr *Build) error {
		switch {
		case curr.Hold.AwaySeconds != nil: // another pod was first
		case c != nil:
			curr.Hold.CountsFrom, curr.Hold.CountsUntil, curr.Hold.AwaySeconds = &c.from, &c.until, new(int(c.away/time.Second))
		case curr.Hold.End == EndCharged || curr.Hold.End == EndOwn:
			curr.Hold.End = EndFree
		}
		return nil
	})
	if err != nil {
		return b, fmt.Errorf("the time of a phone: %w", err)
	}
	return stored, nil
}

// nameOwner finds out whose Mac ran b, because he is paid from its charge. Whoever uses his own
// Mac pays nothing and earns nothing. That is stored before billing-svc hears of it, so that it
// is told the same each time.
func (s *Service) nameOwner(ctx context.Context, b *Build) (*Build, error) {
	if b.Hold.End != EndCharged {
		return b, nil
	}
	owner, err := s.ownerOf(ctx, b)
	// A slice of a phone may have stored the owner, also at the same moment as its end.
	if err != nil || owner == b.Hold.Owner && !b.onOwnMac() {
		return b, err
	}
	named, err := s.store.Update(ctx, b.ID, func(curr *Build) error {
		if curr.Hold.End != EndCharged {
			return nil
		}
		curr.Hold.Owner = cmp.Or(curr.Hold.Owner, owner)
		if curr.Hold.Open && curr.onOwnMac() {
			curr.Hold.End = EndOwn
		}
		return nil
	})
	if err != nil {
		return b, fmt.Errorf("the owner of the Mac: %w", err)
	}
	return named, nil
}

// ownerOf returns the user whose Mac has b, NoOwner for one that nobody knows, and "" for a build
// without a Mac. Hold.Owner keeps the answer.
func (s *Service) ownerOf(ctx context.Context, b *Build) (string, error) {
	if b.Hold.Owner != "" || b.ProviderID == "" {
		return b.Hold.Owner, nil
	}
	ask, cancel := context.WithTimeout(ctx, billingWait)
	defer cancel()
	owner, err := s.owner(ask, b.ProviderID)
	if err != nil {
		return "", fmt.Errorf("the owner of the Mac: %w", err)
	}
	return cmp.Or(owner, NoOwner), nil
}

// onOwnMac reports whether the Mac belongs to whoever ordered b, as far as its owner is known.
func (b *Build) onOwnMac() bool { return b.orderedBy(b.Hold.Owner) }

func (b *Build) orderedBy(owner string) bool {
	return owner != "" && strings.EqualFold(owner, b.SubmittedByUserID)
}

// closeHold charges the time that b ran, or gives everything back; so it does for a phone that
// still runs. It returns what billing-svc has now.
func (s *Service) closeHold(ctx context.Context, b *Build) (*credit.Hold, error) {
	var run *credit.Run
	if b.Hold.End == EndCharged {
		c, err := s.counts(ctx, b, *b.FinishedAt)
		if err != nil {
			return nil, err
		}
		run = &credit.Run{Started: c.from, Finished: c.until, IdleSeconds: int(c.away / time.Second), ProviderID: b.ProviderID,
			OwnerID: b.Hold.Owner, OrderedBy: b.SubmittedByUserID}
		if err := s.lastSlice(ctx, b, c); err != nil {
			return nil, err
		}
	}
	ask, cancel := context.WithTimeout(ctx, billingWait)
	defer cancel()
	hold, err := s.credit.Close(ask, b.ID, b.WorkspaceID, run)
	if err == nil {
		return hold, nil
	}
	var no *credit.Refusal
	if errors.As(err, &no) {
		// It would answer the same each time, and has told a person if money is missing.
		s.logger.Error("billing-svc does not close the hold of a build",
			slog.String("build_id", b.ID), slog.String("error", err.Error()))
		return &b.Hold.Hold, nil
	}
	if b.FinishedAt == nil {
		return nil, fmt.Errorf("close the hold: %w", err)
	}
	if since := s.now().Sub(*b.FinishedAt); since >= alarmAfter {
		s.logger.Error("the credit of a build that has ended is still reserved",
			slog.String("build_id", b.ID), slog.Duration("since", since), slog.String("error", err.Error()))
		tell, cancel := context.WithTimeout(context.WithoutCancel(ctx), billingWait)
		defer cancel()
		if aerr := s.credit.Alarm(tell, "build_not_closed", b.ID,
			"The build ended at "+b.FinishedAt.UTC().Format(time.RFC3339)+", but its hold could not be closed since then. If it stays so, end the hold with a refund."); aerr != nil {
			err = errors.Join(err, fmt.Errorf("alarm: %w", aerr))
		}
	}
	return nil, fmt.Errorf("close the hold: %w", err)
}
