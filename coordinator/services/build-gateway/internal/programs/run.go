package programs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// A run, its place in the queue and its credit are in three databases, so this is a saga that build-gateway
// leads: each step is asked from the other service by the id of the run until there is an answer, is stored
// here, and does nothing the second time.
//
//	waiting    a program that ends holds the price of its whole time; then the run goes into the queue
//	ready      from here on it is charged, with a port from its first answer on (proof.go). One that stays holds its
//	           credit in slices, as a phone in the browser does (prepaid credit with a quota that is renewed, RFC
//	           8506): the first now, each further one five minutes before the last is used up. A slice also charges
//	           what was used, so that the owner of the computer earns while it runs
//	over       at the end, or at the last sign of life of a computer that went away. The hold is closed and the
//	           rest charged. The copy gets another computer, which is a new run
//
// Every pod of build-gateway looks for runs that are due, and has one for itself while it looks at it (claim).
const (
	sliceMinutes = 10
	renewAhead   = 5 * time.Minute
	// lookAgain is how long nobody looks at a run of which there is no news. The queue tells what changes, so
	// this is for news that were lost.
	lookAgain = 20 * time.Second
	// askAgain is that time after a question without an answer, laterAgain after a "no" that may change, and
	// manyAgain after one for too many programs in an hour.
	askAgain   = 10 * time.Second
	laterAgain = 30 * time.Second
	manyAgain  = 5 * time.Minute
	// billingGrace is how long a program goes on when billing-svc does not answer, counted from the end of
	// what is paid: a fault of ours ends no program. Its minutes are booked with the next answer.
	billingGrace = 24 * time.Hour
	billingWait  = 3 * time.Second
	// ownerWait is how long the end of a run waits for the name of the owner of its computer. Then the customer
	// gets the rest of his credit back, and the owner is named afterwards.
	ownerWait = 10 * time.Minute
	// alarmAfter is how long after its end a run may stay without its charge until a person has to look.
	alarmAfter = time.Hour
	// computers is how many different ones may try before a copy has failed: they could not run it, or one that
	// ends lost them in the middle. A run that was ready for as long as worked has shown that it can be done, and
	// what was before it counts no more. workloads-svc judges computers by the same time.
	computers = 3
	worked    = 10 * time.Minute
	// tries is how many runs a copy has in all without that. Computers go away or are taken back, which says little
	// about the program, and there may be a single one that could run it.
	tries = 10
	// longestRest is the longest pause between two of them for a program that was ready before.
	longestRest = time.Hour
	// warnAhead is how long before the end of his GRID a customer reads of it.
	warnAhead = 24 * time.Hour
	// atOnce is how many runs one pod looks at beside each other.
	atOnce = 16
)

// nobody is the owner of a computer that providers-svc does not know.
const nobody = "nobody"

// Run looks at the runs that are due until ctx ends.
func (s *Service) Run(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var last time.Time
	for {
		if n := s.Pass(ctx); n == atOnce {
			continue // there may be more
		}
		if now := time.Now(); now.Sub(last) >= time.Hour {
			if last = now; s.tidy(ctx) != nil && ctx.Err() == nil {
				s.Logger.WarnContext(ctx, "old programs not removed, it will be tried again")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.news:
		}
	}
}

func (s *Service) wake() {
	select {
	case s.news <- struct{}{}:
	default:
	}
}

// Pass looks once at the runs that are due now, and says how many there were.
func (s *Service) Pass(ctx context.Context) int { return s.pass(ctx, `true`) }

// pass is Pass for the runs that where names.
func (s *Service) pass(ctx context.Context, where string, args ...any) int {
	ids, until, err := s.claim(ctx, atOnce, where, args...)
	if err != nil {
		if ctx.Err() == nil {
			s.Logger.WarnContext(ctx, "the runs that are due are not known", "err", err)
		}
		return 0
	}
	var all sync.WaitGroup
	for _, id := range ids {
		all.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, stepWait)
			defer cancel()
			if err := s.step(ctx, id, until); err != nil && ctx.Err() == nil {
				s.Logger.WarnContext(ctx, "a run did not get on, it will be tried again", "run_id", id, "err", err)
			}
		})
	}
	all.Wait()
	return len(ids)
}

// step brings one run as far as it can get now. until is the lease of it that this pod has.
func (s *Service) step(ctx context.Context, id string, until time.Time) (err error) {
	defer func() {
		// Also when ctx has ended: else the run waits for the end of the lease.
		free, cancel := context.WithTimeout(context.WithoutCancel(ctx), billingWait)
		defer cancel()
		err = errors.Join(err, s.release(free, id, until))
	}()
	p, r, err := s.one(ctx, id)
	if err != nil {
		return err
	}
	if r.BusyUntil == nil || !r.BusyUntil.Equal(until) || r.Settled {
		return nil
	}
	now := s.now()
	r.NextAt = now.Add(askAgain)
	if r.EndedAt == nil {
		next, err := s.live(ctx, p, r, now)
		if serr := s.save(ctx, p, r, next); serr != nil || err != nil {
			return errors.Join(err, serr)
		}
		if next != nil {
			s.wake()
		}
	}
	if r.EndedAt != nil {
		err := s.settle(ctx, p, r)
		return errors.Join(err, s.save(ctx, p, r, nil))
	}
	return nil
}

// live is a step of a run that is not over. It returns the run that comes after it, if it ends here and the
// copy goes on. What it changes in r is stored also when it returns an error.
func (s *Service) live(ctx context.Context, p *program, r *run, now time.Time) (*run, error) {
	if p.StopAt != nil || r.Refused != "" && r.ReadyAt == nil {
		return s.stop(ctx, p, r, now)
	}
	if r.WorkloadID == "" {
		return s.hand(ctx, p, r, now)
	}
	st, err := s.Queue.LookupProgram(ctx, r.ID)
	if errors.Is(err, workloadclient.ErrUnknownBuild) {
		r.WorkloadID = "" // it never got there
		return s.hand(ctx, p, r, now)
	}
	if err != nil {
		return nil, err
	}
	r.NextAt = now.Add(lookAgain)
	if next, over := s.look(p, r, st, now); over {
		return next, nil
	}
	if r.State != Ready || p.Ours {
		return nil, nil
	}
	r.Refused = "" // one from before could not end it, and it is asked anew
	over, err := s.charge(ctx, p, r, st.LastSeen, now)
	if over {
		next, serr := s.stop(ctx, p, r, now)
		return next, errors.Join(err, serr)
	}
	return nil, err
}

// look takes over what the queue says about a run.
func (s *Service) look(p *program, r *run, st workloadclient.ProgramState, now time.Time) (next *run, over bool) {
	if st.ProviderID != "" || st.Status == "queued" {
		r.ProviderID = st.ProviderID
	}
	if !st.ReadyAt.IsZero() && r.ReadyAt == nil {
		at := st.ReadyAt.Truncate(time.Microsecond) // as the database keeps it: the same minutes each time
		r.ReadyAt = &at
	}
	r.Reason = ""
	switch st.Status {
	case "queued":
		r.State, r.Reason = Waiting, sentence(st.Waits)
	case "dispatched", "running":
		switch {
		case r.ReadyAt != nil:
			r.State = Ready
		case st.Stage == "starting":
			r.State = Starting
		default:
			r.State = Fetching
		}
	default:
		return s.end(p, r, st, now), true
	}
	return nil, false
}

// sentence is a word of another service as a customer reads it.
func sentence(s string) string {
	if s = strings.TrimSpace(s); s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + strings.TrimSuffix(s[1:], ".") + "."
}

// couldNot says why a computer did not do it.
var couldNot = map[string]string{
	"image":  "Its image could not be fetched.",
	"start":  "It could not be started.",
	"ready":  "It was not ready in time.",
	"memory": "It needed more memory than it had ordered.",
	"gone":   "Its computer went away.",
	// The owner wants it for himself, or it has a fault. It does not say which.
	"owner": "Its computer gave it back.",
}

// whyStopped says why there is no credit, by the word of billing-svc.
func whyStopped(refused string) string {
	switch refused {
	case "":
		return ""
	case credit.Frozen:
		return "The credit of this workspace is frozen."
	case credit.KeyRevoked:
		return "The API key that ordered it was revoked."
	case credit.Insufficient:
		return "Your GRID are used up."
	case credit.TryLater:
		return "Your other orders hold your GRID. It goes on when enough of them are back."
	case refusedMany:
		return "Too many programs of this workspace were started, or run at the same time."
	case unreached:
		return "It gave no answer to requests there."
	}
	return "The GRID for it are no longer reserved. Order it again."
}

// unreached: its computer says that it is ready, and no request gets an answer there.
const unreached = "unreached"

// goesElsewhere: with this "no" the run is over, and its copy is not.
func goesElsewhere(refused string) bool {
	return refused == credit.TryLater || refused == refusedMany || refused == unreached
}

// end is the end of a run as the queue tells it, which has it from the computer. The program is over if its
// customer has stopped it, if there is no credit, if it was to end and has, or if it could not begin because of
// itself. Everything else sends the copy to another computer. So no computer ends one that stays: once it was
// ready somewhere, what a computer says of its end is no reason to give it up. tried has the limits.
func (s *Service) end(p *program, r *run, st workloadclient.ProgramState, now time.Time) *run {
	at := cmp.Or(st.FinishedAt, now).Truncate(time.Microsecond)
	if r.ReadyAt != nil && at.Before(*r.ReadyAt) {
		at = *r.ReadyAt
	}
	r.EndedAt, r.NextAt = &at, now
	ready := r.ReadyAt != nil
	goesOn := p.Order.Stays && (ready || p.WasReady)
	byItself := st.Status == "succeeded" || st.Status == "failed" && st.Failure == "program"
	noMore := r.Refused != "" && !goesElsewhere(r.Refused)
	if byItself {
		code := int(st.ExitCode)
		r.ExitCode = &code
	}
	switch {
	case byItself && (!goesOn || p.StopAt != nil || noMore):
		r.State = Ended
		return nil
	case p.StopAt != nil:
		r.State, r.Reason = Stopped, cmp.Or(p.StopWhy, "You stopped it.")
		return nil
	case noMore:
		r.State, r.Reason = Stopped, whyStopped(r.Refused)
		return nil
	case st.Status == "timed_out" && ready && !p.Order.Stays:
		r.State, r.Reason = Stopped, "Its time was up."
		return nil
	case r.Refused != "" && !byItself:
		r.State, r.Reason, r.Retry = Gone, whyStopped(r.Refused), r.Refused == unreached
		return s.after(p, r, now)
	case byItself:
		r.Reason = fmt.Sprintf("It ended by itself with the exit code %d.", *r.ExitCode)
	case st.Status == "cancelled", st.Status == "timed_out":
		r.Reason = "Its computer stopped it."
	default:
		r.Reason = cmp.Or(couldNot[st.Failure], sentence(st.Note), couldNot["start"])
		if !goesOn && !st.Retry && st.Failure != "gone" && st.Failure != "owner" {
			r.State = Failed
			return nil
		}
	}
	r.State, r.Retry = Gone, st.Failure != "gone" && (st.Failure != "owner" || !ready)
	return s.after(p, r, now)
}

// after is the next run of the copy of r.
func (s *Service) after(p *program, r *run, now time.Time) *run {
	return &run{ID: newID(), ProgramID: p.ID, Copy: r.Copy, State: Waiting, Reason: "It looks for another computer.",
		// Later than the one before it, which the newest run of a copy is found by.
		CreatedAt: laterThan(now, r.CreatedAt), NextAt: now}
}

func laterThan(t, before time.Time) time.Time {
	if t.Sub(before) < time.Millisecond {
		return before.Add(time.Millisecond)
	}
	return t
}

// hand gives a run to the queue, once its credit is held if it is one that ends.
func (s *Service) hand(ctx context.Context, p *program, r *run, now time.Time) (*run, error) {
	if why, next, err := s.tried(ctx, p, r); err != nil {
		return nil, err
	} else if now.Before(next) {
		r.State, r.Reason, r.NextAt = Waiting, why, next
		return nil, nil
	} else if why != "" {
		r.State, r.Reason, r.EndedAt = Failed, why, &now
		return nil, nil
	}
	if !p.Ours && r.Hold == "" {
		if may, next, err := s.paysFor(ctx, p, r, now); !may || err != nil {
			return next, err
		}
	}
	id, err := s.Queue.SubmitProgram(ctx, workloadclient.ProgramRun{
		RunID: r.ID, WorkspaceID: p.WorkspaceID, UserID: p.UserID, Ours: p.Ours, Income: p.Price, Request: request(p, r),
	})
	if errors.Is(err, workloadclient.ErrRefused) {
		s.Logger.ErrorContext(ctx, "the queue refuses a run", "run_id", r.ID, "err", err)
		r.State, r.Reason, r.EndedAt = Failed, "The queue does not take it.", &now
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.WorkloadID, r.State, r.NextAt = id, Waiting, now.Add(time.Second)
	return nil, nil
}

// paysFor asks for the credit of a run before it goes into the queue. One that ends holds the price of its whole
// time. When a copy moves, other orders of its customer may hold the credit for a while: then it waits, for they give
// back what they do not use. next is the run that asks again, if billing-svc has said no to this one.
func (s *Service) paysFor(ctx context.Context, p *program, r *run, now time.Time) (may bool, next *run, err error) {
	moves := r.CreatedAt.After(p.CreatedAt)
	if !moves && p.Order.Stays {
		return true, nil, nil // the order has asked
	}
	if moves {
		// The run before it may hold the same credit still: until providers-svc says who earns from it, or billing-svc
		// answers. The customer has not used it up.
		var open bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM program_runs WHERE program_id = $1 AND copy = $2 AND id <> $3 AND hold = 'open')`,
			p.ID, r.Copy, r.ID).Scan(&open); err != nil {
			return false, nil, fmt.Errorf("programs: the hold of the run before: %w", err)
		}
		r.State, r.Reason = Waiting, "Your GRID are being checked."
		if open && !p.Order.Stays {
			return false, nil, nil
		}
		ask, cancel := context.WithTimeout(ctx, billingWait)
		a, err := s.Ledger.Account(ask, p.WorkspaceID)
		cancel()
		if err != nil {
			return false, nil, err
		}
		why := enough(a, p, p.Order.minutes())
		if why == credit.Insufficient && p.Order.Stays {
			why = enough(a, p, 1) // it takes what is left
		}
		switch {
		case why == credit.TryLater || why == credit.Insufficient && open:
			r.Reason, r.NextAt = whyStopped(credit.TryLater), now.Add(laterAgain)
			return false, nil, nil
		case why != "":
			r.State, r.Refused, r.Reason, r.EndedAt = Stopped, why, whyStopped(why), &now
			return false, nil, nil
		}
	}
	if p.Order.Stays {
		return true, nil, nil
	}
	ask, cancel := context.WithTimeout(ctx, billingWait)
	defer cancel()
	h, refused, err := s.reserve(ask, p, r, p.Order.minutes())
	switch {
	case err != nil:
		r.State, r.Reason = Waiting, "Your GRID are being checked."
		return false, nil, err
	case moves && goesElsewhere(refused):
		// It was there a moment ago. The "no" stays with this run, so another one asks again.
		r.State, r.Refused, r.Reason, r.EndedAt = Gone, refused, whyStopped(refused), &now
		next := s.after(p, r, now)
		next.Reason, next.NextAt = r.Reason, now.Add(laterAgain)
		if refused == refusedMany {
			next.NextAt = now.Add(manyAgain)
		}
		return false, next, nil
	case refused == credit.TryLater:
		refused = credit.Insufficient // for a new order: its customer can stop another one
		fallthrough
	case refused != "":
		r.State, r.Refused, r.Reason, r.EndedAt = Stopped, refused, whyStopped(refused), &now
		return false, nil, nil
	}
	r.holds(h)
	return true, nil, nil
}

// tried says why a copy gets no further computer: "" while it does. One that stays may have as many as it likes,
// as long as it works for a while on one of them now and then. If it was ready before, three computers in a row are
// no proof against it, for its registry may be away for a while: from the fourth on it gets the next one after a
// pause, which doubles each time, and next says when.
func (s *Service) tried(ctx context.Context, p *program, r *run) (why string, next time.Time, err error) {
	if strings.HasPrefix(p.Order.Image, ownAI) {
		return "", next, nil // it gives way to each build and phone on its Mac, which says nothing about it
	}
	var could, all, begun int
	var last *time.Time
	if err := s.pool.QueryRow(ctx, `
WITH had AS (SELECT * FROM program_runs WHERE program_id = $1 AND copy = $2 AND id <> $3 AND provider_id <> ''),
     since AS (SELECT * FROM had WHERE created_at > coalesce((SELECT max(created_at) FROM had WHERE ended_at - ready_at >= $4::interval), '-infinity'))
SELECT (SELECT count(DISTINCT provider_id) FROM since WHERE retry), (SELECT count(*) FROM since),
       (SELECT count(*) FROM had WHERE ready_at IS NOT NULL),
       coalesce((SELECT reason FROM had ORDER BY created_at DESC LIMIT 1), ''), (SELECT max(ended_at) FROM since)`,
		p.ID, r.Copy, r.ID, worked).Scan(&could, &all, &begun, &why, &last); err != nil {
		return "", next, fmt.Errorf("programs: the computers of a copy: %w", err)
	}
	goesOn := p.Order.Stays && p.WasReady
	switch {
	case could >= computers && !goesOn:
		return fmt.Sprintf("%d computers have tried it. %s", could, why), next, nil
	case all >= tries:
		return fmt.Sprintf("It was tried %d times. %s", all, why), next, nil
	case !p.Order.Stays && begun >= computers:
		return fmt.Sprintf("It was begun %d times and never got to its end. %s", begun, why), next, nil
	case goesOn && all > computers && last != nil:
		next = last.Add(min(time.Minute<<(all-computers-1), longestRest))
		if s.now().Before(next) {
			return "It was tried " + fmt.Sprint(all) + " times in a row, and is tried again at " + next.UTC().Format("15:04") + " UTC. " + why, next, nil
		}
	}
	return "", time.Time{}, nil
}

func request(p *program, r *run) *workloadsv1.ProgramRequest {
	o := p.Order
	in := &workloadsv1.ProgramRequest{
		ProgramId: p.ID, Copy: uint32(r.Copy), Copies: uint32(o.Copies), Image: o.Image, ImageMib: uint32(p.ImageMiB),
		Cpus: uint32(o.CPUs), MemoryMib: uint32(o.MemoryMiB), CardMemoryMib: uint32(o.CardMemoryMiB),
		Port: uint32(o.Port), Ready: o.Ready, Internet: o.Internet, Checked: o.Checked, Country: o.Country, EnvNames: o.SettingNames,
		Runs: &workloadsv1.ProgramRequest_Stays{Stays: true},
	}
	switch o.Processor {
	case "amd64":
		in.Processor = workloadsv1.Processor_PROCESSOR_AMD64
	case "arm64":
		in.Processor = workloadsv1.Processor_PROCESSOR_ARM64
	}
	if !o.Stays {
		in.Runs = &workloadsv1.ProgramRequest_EndsAfterSecs{EndsAfterSecs: uint32(o.EndsAfterSecs)}
	}
	return in
}

// stop ends a run for its customer, for want of credit, or because it is not reached. What the queue says of its end
// counts. It returns the run that comes after it, if the copy goes on.
func (s *Service) stop(ctx context.Context, p *program, r *run, now time.Time) (*run, error) {
	reason := cmp.Or(whyStopped(r.Refused), "its customer stopped it")
	// Also a run that is not known to be in the queue: the answer to its order may have been lost.
	switch err := s.Queue.Cancel(ctx, r.ID, reason); {
	case errors.Is(err, workloadclient.ErrUnknownBuild):
		return s.end(p, r, workloadclient.ProgramState{Status: "cancelled"}, now), nil
	case err != nil && !errors.Is(err, workloadclient.ErrAlreadyTerminal):
		return nil, err
	}
	st, err := s.Queue.LookupProgram(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	next, over := s.look(p, r, st, now)
	if !over {
		return nil, errors.New("programs: a run that was stopped has not ended in the queue")
	}
	return next, nil
}

func startedMinutes(d time.Duration) int { return max(1, int((d+time.Minute-1)/time.Minute)) }

func fullMinutes(d time.Duration) int { return max(0, int(d/time.Minute)) }

// refusedBy splits the outcome of a question to billing-svc: the code of its "no", and whether it has
// answered at all. "Later" is no answer.
func refusedBy(err error) (code string, answered bool) {
	if err == nil {
		return "", true
	}
	if no := (*credit.Refusal)(nil); errors.As(err, &no) && no.Code != credit.TryLater {
		return no.Code, true
	}
	return "", false
}

func (s *Service) order(p *program, r *run, minutes int) credit.Order {
	size := p.Order.priced()
	return credit.Order{BuildID: r.ID, WorkspaceID: p.WorkspaceID, APIKey: p.KeyName, TimeoutSecs: minutes * 60, Renewable: p.Order.Stays, Program: &size}
}

// refusedMany: a limit of billing-svc, which is far above those of an order.
const refusedMany = "too_many"

// reserve asks for the hold of a run. Each "no" stays: billing-svc gives the same answer for this run each time.
// With credit.TryLater others of the workspace hold the credit.
func (s *Service) reserve(ctx context.Context, p *program, r *run, minutes int) (h *credit.Hold, refused string, err error) {
	h, err = s.Ledger.Reserve(ctx, s.order(p, r, minutes))
	no := (*credit.Refusal)(nil)
	switch {
	case !errors.As(err, &no):
		return h, "", err
	case no.Code == credit.TryLater && no.Reason != "credit":
		return nil, refusedMany, nil
	}
	return nil, no.Code, nil
}

func (r *run) holds(h *credit.Hold) {
	r.Hold, r.ReservedMinutes, r.UnansweredSince, r.Refused = holdOpen, h.ReservedMinutes, nil, ""
}

// ownerOf names the owner of the computer that has the run, nobody for one that providers-svc does not know.
func (s *Service) ownerOf(ctx context.Context, r *run) error {
	if r.OwnerID != "" || r.ProviderID == "" {
		return nil
	}
	ask, cancel := context.WithTimeout(ctx, billingWait)
	defer cancel()
	owner, err := s.Owner(ask, r.ProviderID)
	if err != nil {
		return fmt.Errorf("the owner of the computer of a run: %w", err)
	}
	r.OwnerID = cmp.Or(owner, nobody)
	return nil
}

func (r *run) onOwnComputer(p *program) bool {
	return r.OwnerID != "" && strings.EqualFold(r.OwnerID, p.UserID)
}

// charge keeps the hold of a run that is ready ahead of its time. over: it must end now. seen is the last sign of
// life of its computer. Nothing after it is charged: if there is no other, the run has ended there.
func (s *Service) charge(ctx context.Context, p *program, r *run, seen, now time.Time) (over bool, err error) {
	if r.Hold == holdClosed {
		return false, nil // on his own computer, which costs nothing
	}
	if err := s.ownerOf(ctx, r); err != nil {
		s.Logger.WarnContext(ctx, "a program that nobody earns from yet", "run_id", r.ID, "err", err)
	}
	if r.onOwnComputer(p) {
		// Also when none is known here: the answer to an order for it may have been lost.
		return false, s.close(ctx, p, r, nil)
	}
	if r.unheard(p) {
		r.Refused = unreached
		return true, nil
	}
	if r.begins(p) == nil {
		r.Reason = "It has not answered a request yet. Nothing is charged until it does."
		return false, nil
	}
	if !p.Order.Stays {
		return false, nil // all of its time is held
	}
	if seen.IsZero() || seen.After(now) {
		seen = now
	}
	// Also what is held goes by the last sign of life: while nobody knows whether it runs, nothing more is needed, and
	// nobody is stopped for want of credit.
	used := r.counts(p, seen)
	left := time.Duration(r.ReservedMinutes)*time.Minute - used
	if left > renewAhead {
		r.NextAt = earlier(r.NextAt, now.Add(left-renewAhead))
		return false, nil
	}
	paid := seen.Add(left)
	ask, cancel := context.WithTimeout(ctx, billingWait)
	h, refused, err := s.slice(ask, p, r, startedMinutes(used)+sliceMinutes, r.use(p, r.counts(p, r.shown(p, seen))))
	cancel()
	if err != nil && ctx.Err() != nil {
		return false, ctx.Err() // we stop; that says nothing about billing-svc
	}
	switch {
	case err != nil:
		if r.NextAt = now.Add(askAgain); r.UnansweredSince == nil {
			r.UnansweredSince = &now
		}
		if from := later(paid, *r.UnansweredSince); now.Before(from.Add(billingGrace)) {
			return false, err
		}
		r.Refused = "no_answer"
		return true, err
	case refused == credit.Insufficient && left > 0:
		// It goes on with what is held. Somebody may add credit meanwhile.
		r.UnansweredSince, r.NextAt = nil, earlier(now.Add(laterAgain), now.Add(left))
		s.warn(ctx, p, r, now, paid)
		return false, nil
	case refused == credit.Insufficient:
		// Others of its workspace may hold some. The run that comes next finds out, once the hold of this one is closed.
		r.Refused = credit.TryLater
		return true, nil
	case refused != "":
		r.Refused = refused
		return true, nil
	}
	r.holds(h)
	s.warn(ctx, p, r, now, seen.Add(time.Duration(r.ReservedMinutes)*time.Minute-used))
	return false, nil
}

// slice asks for the next slice, or the hold itself if there is none yet.
func (s *Service) slice(ctx context.Context, p *program, r *run, minutes int, use *credit.Use) (h *credit.Hold, refused string, err error) {
	if r.Hold == "" {
		return s.reserve(ctx, p, r, minutes)
	}
	h, err = s.Ledger.Extend(ctx, r.ID, p.WorkspaceID, r.Slice+1, minutes, use)
	if refused, answered := refusedBy(err); refused != "" || !answered {
		if answered {
			err = nil
		}
		return nil, refused, err
	}
	r.Slice++
	return h, "", nil
}

func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// use is what a slice charges: full minutes, for only the end knows whether the last one was begun. Nothing
// as long as the owner is not known.
func (r *run) use(p *program, ran time.Duration) *credit.Use {
	if r.OwnerID == "" || r.OwnerID == nobody {
		return nil
	}
	return &credit.Use{Minutes: fullMinutes(ran), ProviderID: r.ProviderID, OwnerID: r.OwnerID, OrderedBy: p.UserID}
}

// warn takes down until when the credit lasts, from one day before it ends: the customer reads it wherever
// the program is shown. paid is until when this run is paid already.
func (s *Service) warn(ctx context.Context, p *program, r *run, now, paid time.Time) {
	ask, cancel := context.WithTimeout(ctx, billingWait)
	defer cancel()
	a, err := s.Ledger.Account(ask, p.WorkspaceID)
	var minute int64
	if err == nil {
		// All that stays and is charged takes from the same credit.
		err = s.pool.QueryRow(ctx, `
SELECT coalesce(sum(p.price), 0)::bigint FROM program_runs r JOIN programs p ON p.id = r.program_id
 WHERE p.workspace_id = $1 AND r.ended_at IS NULL AND r.ready_at IS NOT NULL AND r.hold = 'open' AND (p.spec->>'stays')::boolean AND r.id <> $2`,
			p.WorkspaceID, r.ID).Scan(&minute)
	}
	var until *time.Time
	if err == nil {
		// At most two days, which is far enough and fits into a Duration.
		left := time.Duration(min(max(int64(a.Available), 0)/(minute+p.Price), 2*24*60)) * time.Minute
		if at := paid.Add(left); at.Sub(now) < warnAhead {
			until = &at
		}
		_, err = s.pool.Exec(ctx, `UPDATE programs SET lasts_until = $2 WHERE id = $1 AND ended_at IS NULL`, p.ID, until)
	}
	if err != nil {
		s.Logger.WarnContext(ctx, "until when the credit of a program lasts is not known", "program_id", p.ID, "err", err)
	}
}

// close closes the hold of a run, and stores what it has cost.
func (s *Service) close(ctx context.Context, p *program, r *run, ran *credit.Run) error {
	ask, cancel := context.WithTimeout(ctx, billingWait)
	defer cancel()
	h, err := s.Ledger.Close(ask, r.ID, p.WorkspaceID, ran)
	if no := (*credit.Refusal)(nil); errors.As(err, &no) && no.Code != credit.TryLater {
		// It would answer the same each time, and has told a person if money is missing.
		s.Logger.ErrorContext(ctx, "billing-svc does not close the hold of a run", "run_id", r.ID, "err", err)
		r.Hold = holdClosed
		return nil
	}
	if err != nil {
		return fmt.Errorf("close the hold of a run: %w", err)
	}
	r.Hold, r.Charged = holdClosed, int64(h.Charged)
	return nil
}

// settle charges a run that is over and gives the rest of its credit back.
func (s *Service) settle(ctx context.Context, p *program, r *run) error {
	err := s.settled(ctx, p, r)
	if err == nil {
		return nil
	}
	now := s.now()
	if r.NextAt = now.Add(laterAgain); now.Sub(*r.EndedAt) < alarmAfter {
		return err
	}
	r.NextAt = now.Add(5 * time.Minute)
	tell, cancel := context.WithTimeout(ctx, billingWait)
	defer cancel()
	return errors.Join(err, s.Ledger.Alarm(tell, "program_not_settled", r.ID, "The run "+r.ID+" of a program ended at "+
		r.EndedAt.UTC().Format(time.RFC3339)+", and it was not charged since then, or nobody knows who earns from it. If it stays so, end its hold with a refund."))
}

func (s *Service) settled(ctx context.Context, p *program, r *run) error {
	from := r.begins(p)
	if from != nil && p.StopAt != nil && from.After(*p.StopAt) {
		from = nil // nobody wanted it any more
	}
	if p.Ours || from == nil && p.Order.Stays && r.Hold == "" {
		r.Settled = true // no credit was ever asked for
		return nil
	}
	if from == nil {
		if err := s.close(ctx, p, r, nil); err != nil {
			return err
		}
		r.Settled = true
		return nil
	}
	oerr := s.ownerOf(ctx, r)
	if oerr != nil && s.now().Sub(*r.EndedAt) < ownerWait {
		return oerr
	}
	if r.onOwnComputer(p) {
		if r.Hold != holdClosed {
			if err := s.close(ctx, p, r, nil); err != nil {
				return err
			}
		}
		r.Settled = true
		return nil
	}
	if err := s.lastSlice(ctx, p, r); err != nil {
		return err
	}
	if r.Hold == "" {
		r.Settled = true // there was no credit for its first minute
		return oerr
	}
	until := r.paidTo(p, *r.EndedAt)
	ran := &credit.Run{Started: *from, Finished: later(until, *from), IdleSeconds: r.idle(p, until),
		ProviderID: r.ProviderID, OwnerID: r.OwnerID, OrderedBy: p.UserID}
	if ran.OwnerID == nobody {
		ran.OwnerID = ""
	}
	if err := s.close(ctx, p, r, ran); err != nil {
		return err
	}
	r.Settled = oerr == nil
	return oerr
}

// lastSlice lets the hold of a run that stayed cover the minutes that it ran, because a charge is never more
// than the hold. They are fewer when billing-svc did not answer at the end. What there is no credit for is not
// charged.
func (s *Service) lastSlice(ctx context.Context, p *program, r *run) error {
	if r.Hold == holdClosed || !p.Order.Stays {
		return nil
	}
	minutes := startedMinutes(r.counts(p, r.paidTo(p, *r.EndedAt)))
	// Two, because the answer to the first one may have been lost before: then its number is used up, and
	// stands for fewer minutes.
	for range 2 {
		if r.Hold == holdOpen && r.ReservedMinutes >= minutes {
			return nil
		}
		ask, cancel := context.WithTimeout(ctx, billingWait)
		h, refused, err := s.slice(ask, p, r, minutes, nil) // Close says who earns
		cancel()
		if err != nil {
			return fmt.Errorf("hold the last minutes of a run: %w", err)
		}
		if refused == credit.Closed {
			r.Hold = holdOpen // closed before, and that was not stored here: Close says again what it has cost
		}
		if refused != "" {
			return nil
		}
		r.holds(h)
	}
	return nil
}
