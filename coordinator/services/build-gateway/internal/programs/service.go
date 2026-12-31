package programs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
	"github.com/iogrid/iogrid/coordinator/shared/programprice"
)

// Queue is workloads-svc, which finds a computer for a run.
type Queue interface {
	SubmitProgram(ctx context.Context, run workloadclient.ProgramRun) (string, error)
	LookupProgram(ctx context.Context, runID string) (workloadclient.ProgramState, error)
	Cancel(ctx context.Context, runID, reason string) error
}

// Ledger is billing-svc: each run is one hold there.
type Ledger interface {
	Reserve(ctx context.Context, o credit.Order) (*credit.Hold, error)
	Good(ctx context.Context, runID string) (string, error)
	Extend(ctx context.Context, runID, workspaceID string, slice, minutes int, use *credit.Use) (*credit.Hold, error)
	Close(ctx context.Context, runID, workspaceID string, run *credit.Run) (*credit.Hold, error)
	Account(ctx context.Context, workspaceID string) (credit.Account, error)
	Alarm(ctx context.Context, kind, reference, text string) error
}

// Images finds the digest of an image (Registry).
type Images interface {
	Find(ctx context.Context, image, processor string) (Image, error)
}

// Limits keep a mistake of a customer, a loop for example, from using up his GRID.
type Limits struct {
	Runs    int           // copies of a workspace at the same time
	PerHour int           // orders of a workspace
	PerDay  credit.Amount // what the programs of a workspace may cost in 24 hours
}

// UsualLimits are those without settings.
var UsualLimits = Limits{Runs: 20, PerHour: 60, PerDay: 500 * credit.Grid}

// Options of a Service. Ours are the workspaces whose programs are ioGrid's own. Beside them only those that are
// Invited may order, and theirs run on checked computers alone; or Everybody may, and it is as each order says.
type Options struct {
	Pool   *pgxpool.Pool
	Queue  Queue
	Ledger Ledger
	Images Images
	// Owner says whose computer it is, "" when nobody knows the computer.
	Owner  func(ctx context.Context, providerID string) (string, error)
	Key    string // of the service, for what customers keep secret
	Limits Limits
	Ours   []string

	Invited   []string
	Everybody bool

	Base   string // https://<host>, where requests to a program go
	Logger *slog.Logger
	Now    func() time.Time
}

// Service takes orders for programs and brings each run to its end (run.go).
type Service struct {
	Options
	pool   *pgxpool.Pool
	tables *Tables
	sealer *sealer
	news   chan struct{}

	lookups lookups
}

// lookups keeps anybody from letting us ask registries as often as he likes: also an order with a wrong image
// asks one, and those count for no other limit.
type lookups struct {
	atOnce chan struct{}
	mu     sync.Mutex
	since  time.Time
	of     map[string]int // of each workspace since then
}

const (
	lookupsAtOnce = 8
	lookupsMost   = 60 // of a workspace in lookupsIn, on each pod
	lookupsIn     = 10 * time.Minute
)

func (l *lookups) enter(ctx context.Context, workspaceID string, now time.Time) error {
	l.mu.Lock()
	if now.Sub(l.since) >= lookupsIn {
		l.since, l.of = now, map[string]int{}
	}
	l.of[workspaceID]++
	n := l.of[workspaceID]
	l.mu.Unlock()
	if n > lookupsMost {
		return tooMany("Too many orders in a short time. Try it again in ten minutes.")
	}
	select {
	case l.atOnce <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *lookups) leave() { <-l.atOnce }

const (
	logsKept = 7 * 24 * time.Hour
	overKept = 30 * 24 * time.Hour
)

// New makes the service and its tables.
func New(ctx context.Context, o Options) (*Service, error) {
	seal, err := newSealer(o.Key)
	if err != nil {
		return nil, err
	}
	o.Key = ""
	if o.Limits == (Limits{}) {
		o.Limits = UsualLimits
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	s := &Service{Options: o, pool: o.Pool, tables: NewTables(o.Pool), sealer: seal, news: make(chan struct{}, 1),
		lookups: lookups{atOnce: make(chan struct{}, lookupsAtOnce)}}
	return s, s.tables.EnsureAll(ctx)
}

func (s *Service) now() time.Time { return s.Now() }

// errOff: programs are not switched on for this workspace.
var errOff = errors.New("programs: not for this workspace")

func (s *Service) isOurs(workspaceID string) bool {
	return slices.Contains(s.Ours, strings.ToLower(workspaceID))
}

// MayOrder says whether programs of this workspace are taken.
func (s *Service) MayOrder(workspaceID string) bool {
	return s.Everybody || s.isOurs(workspaceID) || slices.Contains(s.Invited, strings.ToLower(workspaceID))
}

// Refusal is a "no" of the routes: their code, and one sentence.
type Refusal struct {
	Status        int
	Code, Message string
}

func (r *Refusal) Error() string { return r.Code + ": " + r.Message }

func usedUp(needed, has credit.Amount) *Refusal {
	return &Refusal{http.StatusPaymentRequired, "insufficient_credit", fmt.Sprintf("This needs %s, and there is %s.", needed, has)}
}

func tooMany(message string) *Refusal {
	return &Refusal{http.StatusTooManyRequests, "too_many", message}
}

var (
	errFrozen  = &Refusal{http.StatusPaymentRequired, "insufficient_credit", "The credit of this workspace is frozen."}
	errBilling = &Refusal{http.StatusServiceUnavailable, "billing_unavailable", "Your GRID cannot be checked at the moment. Nothing was charged. Try it again in a few seconds."}
	errClosed  = &Refusal{http.StatusGone, "workspace_closed", "This workspace is closed, its owner has deleted the account."}
	errImages  = &Refusal{http.StatusServiceUnavailable, "registry_unavailable", "The registry of the image does not answer. Nothing was charged. Try it again in a few seconds."}
)

// Customer is who orders: his workspace, the person, and the key by its name.
type Customer struct{ WorkspaceID, UserID, KeyName string }

// byKey stands before the name of the key, or of the workspace when somebody orders on the website. So it is a name
// and not the id of a key: billing-svc gives nothing more to an order whose key has ended, and the programs of a team
// would stop when the person leaves who has connected something.
const byKey = "programs:"

// Order takes an order. The same key with the same order again is the same program (fresh is false).
func (s *Service) Order(ctx context.Context, c Customer, orderKey string, o Order) (_ *Program, fresh bool, err error) {
	if err := o.Complete(); err != nil {
		return nil, false, err
	}
	if err := credit.Workspace(c.WorkspaceID); err != nil {
		return nil, false, errBilling
	}
	if !s.MayOrder(c.WorkspaceID) {
		return nil, false, errOff
	}
	mark, err := s.sealer.print(o)
	if err != nil {
		return nil, false, err
	}
	if id, err := s.ordered(ctx, s.pool, c.WorkspaceID, orderKey, mark); id != "" || err != nil {
		if err != nil {
			return nil, false, err
		}
		p, err := s.Get(ctx, c.WorkspaceID, id)
		return p, false, err
	}

	p := &program{ID: newID(), WorkspaceID: c.WorkspaceID, UserID: c.UserID, KeyName: c.KeyName, State: Waiting, CreatedAt: s.now(),
		Ours: s.isOurs(c.WorkspaceID)}
	if !s.Everybody && !p.Ours {
		o.Checked = true
	}
	if err := s.affordable(ctx, p, o); err != nil {
		return nil, false, err
	}
	if err := s.room(ctx, s.pool, p, o); err != nil {
		return nil, false, err
	}
	image, err := s.image(ctx, p, o)
	if err != nil {
		return nil, false, err
	}
	sealed, err := s.sealer.seal(p.ID, ownWords{o.Arguments, o.Settings})
	if err != nil {
		return nil, false, err
	}
	p.ImageMiB = image.MiB
	if len(o.Settings) > 0 {
		o.SettingNames = []string{someSettings}
	}
	o.Image, o.Processor, o.Arguments, o.Settings = image.Name, image.Processor, nil, nil
	p.Order = o

	// The lease keeps the pods away until the credit for the first run is there.
	until := s.now().Truncate(time.Microsecond).Add(lease)
	first := make([]*run, o.Copies)
	for i := range first {
		first[i] = &run{ID: newID(), ProgramID: p.ID, Copy: i + 1, State: Waiting, CreatedAt: p.CreatedAt, NextAt: p.CreatedAt, BusyUntil: &until}
	}
	id, err := s.insert(ctx, p, orderKey, mark, sealed, first)
	if err != nil {
		return nil, false, err
	}
	if id != p.ID { // the same order came twice at the same moment
		there, err := s.Get(ctx, c.WorkspaceID, id)
		return there, false, err
	}

	// From here on the order stands, also for a customer who has hung up. One that ends holds its credit now.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stepWait)
	defer cancel()
	for _, r := range first {
		if err := s.step(ctx, r.ID, until); err != nil {
			s.Logger.WarnContext(ctx, "the first step of a run, it will be tried again", "run_id", r.ID, "err", err)
		}
	}
	if !o.Stays { // it has one copy
		var refused string
		if err := s.pool.QueryRow(ctx, `SELECT refused FROM program_runs WHERE id = $1`, first[0].ID).Scan(&refused); err != nil {
			return nil, false, fmt.Errorf("programs: read an order back: %w", err)
		}
		if refused != "" {
			return nil, false, s.takeBack(ctx, p, refused)
		}
	}
	made, err := s.Get(ctx, c.WorkspaceID, p.ID)
	return made, true, err
}

// image is what p runs: that of a registry, or one of our own models on a Mac's own chip.
func (s *Service) image(ctx context.Context, p *program, o Order) (Image, error) {
	if strings.HasPrefix(o.Image, ownAI) {
		return Image{Name: o.Image, Processor: o.Processor}, o.ownAI(p.Ours)
	}
	if err := s.lookups.enter(ctx, p.WorkspaceID, s.now()); err != nil {
		return Image{}, err
	}
	defer s.lookups.leave()
	image, err := s.Images.Find(ctx, o.Image, o.Processor)
	if errors.Is(err, errRegistry) {
		s.Logger.WarnContext(ctx, "no answer of the registry of an image", "err", err)
		return Image{}, errImages
	}
	return image, err
}

// takeBack undoes an order for which there was no credit after all. It holds nothing and is in no queue.
func (s *Service) takeBack(ctx context.Context, p *program, refused string) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM programs WHERE id = $1`, p.ID); err != nil {
		return fmt.Errorf("programs: take a refused order back: %w", err)
	}
	if refused == refusedMany {
		return tooMany(whyStopped(refused))
	}
	return &Refusal{http.StatusPaymentRequired, "insufficient_credit", whyStopped(refused)}
}

// ordered finds the program that was made with this key, "" for none.
func (s *Service) ordered(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, workspaceID, orderKey string, mark []byte) (id string, err error) {
	if orderKey == "" {
		return "", nil
	}
	var was []byte
	err = q.QueryRow(ctx, `SELECT id, coalesce(order_print, '') FROM programs WHERE workspace_id = $1 AND order_key = $2`, workspaceID, orderKey).Scan(&id, &was)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("programs: look for an order: %w", err)
	case string(was) != string(mark):
		return "", &Refusal{http.StatusConflict, "idempotency_conflict", "This Idempotency-Key was used for another order."}
	}
	return id, nil
}

// priced is what the price counts of an order.
func (o *Order) priced() programprice.Size {
	return programprice.Size{CPUs: o.CPUs, MemoryMiB: o.MemoryMiB, CardMemoryMiB: o.CardMemoryMiB, Stays: o.Stays}
}

// minutes is what one copy holds at first: all of its time, or the first slice.
func (o *Order) minutes() int {
	if o.Stays {
		return sliceMinutes
	}
	return startedMinutes(time.Duration(o.EndsAfterSecs) * time.Second)
}

// affordable asks billing-svc for the price, and whether there is enough for the beginning.
func (s *Service) affordable(ctx context.Context, p *program, o Order) error {
	ask, cancel := context.WithTimeout(ctx, billingWait)
	defer cancel()
	a, err := s.Ledger.Account(ask, p.WorkspaceID)
	if err != nil {
		s.Logger.WarnContext(ctx, "no answer about the credit for a program", "err", err)
		return errBilling
	}
	minute := a.Programs.Minute(o.priced())
	if minute <= 0 {
		s.Logger.ErrorContext(ctx, "billing-svc says no price for a program")
		return errBilling
	}
	p.Price = int64(minute)
	switch needed := minute * credit.Amount(o.minutes()*o.Copies); {
	case p.Ours:
	case a.Frozen:
		return errFrozen
	case a.Available < needed:
		return usedUp(needed, a.Available)
	}
	return nil
}

// room looks at the limits of a workspace.
func (s *Service) room(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, p *program, o Order) error {
	if p.Ours {
		return nil
	}
	const day = 24 * 60
	var live, orders int
	var costs int64
	now := s.now()
	err := q.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE r.ended_at IS NULL), count(DISTINCT p.id) FILTER (WHERE p.created_at > $2),
       coalesce(sum(CASE WHEN r.ended_at IS NOT NULL THEN r.charged
                         WHEN (p.spec->>'stays')::boolean THEN p.price * $4
                         ELSE p.price * (((p.spec->>'ends_after_secs')::bigint + 59) / 60) END), 0)::bigint
  FROM programs p JOIN program_runs r ON r.program_id = p.id
 WHERE p.workspace_id = $1 AND (r.ended_at IS NULL OR r.ended_at > $3)`, p.WorkspaceID, now.Add(-time.Hour), now.Add(-24*time.Hour), day).
		Scan(&live, &orders, &costs)
	if err != nil {
		return fmt.Errorf("programs: the limits of a workspace: %w", err)
	}
	mine := p.Price * int64(o.Copies)
	if o.Stays {
		mine *= day
	} else {
		mine *= int64(o.minutes())
	}
	switch l := s.Limits; {
	case live+o.Copies > l.Runs:
		return tooMany(fmt.Sprintf("At most %d copies of programs run or wait at the same time, and there are %d. Stop one, or ask us for more.", l.Runs, live))
	case orders >= l.PerHour:
		return tooMany(fmt.Sprintf("At most %d programs can be started in an hour. Try it again later.", l.PerHour))
	case costs+mine > int64(l.PerDay):
		return tooMany(fmt.Sprintf("Your programs may cost at most %s in a day, and with this one they would cost %s. Stop one, or ask us for more.",
			l.PerDay, credit.Amount(costs+mine)))
	}
	return nil
}

// insert stores the order with its first runs. It returns the id of the program that has the key: the same
// order may come twice at the same moment.
func (s *Service) insert(ctx context.Context, p *program, orderKey string, mark, sealed []byte, runs []*run) (id string, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// What is there when the workspace is closed is ended with it, and nothing comes later.
		if err := store.KeepOpen(ctx, tx, p.WorkspaceID); errors.Is(err, builds.ErrWorkspaceClosed) {
			return errClosed
		} else if err != nil {
			return err
		}
		// One order of a workspace after the other, so that none passes the limits beside another.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('programs of ' || $1, 0))`, p.WorkspaceID); err != nil {
			return err
		}
		if id, err = s.ordered(ctx, tx, p.WorkspaceID, orderKey, mark); id != "" || err != nil {
			return err
		}
		if err := s.room(ctx, tx, p, p.Order); err != nil {
			return err
		}
		id = p.ID
		if _, err := tx.Exec(ctx, `
INSERT INTO programs (id, workspace_id, user_id, key_name, order_key, order_print, spec, sealed, port, state, created_at, image_mib, price, ours)
VALUES ($1, $2, $3, $4, nullif($5, ''), $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
			p.ID, p.WorkspaceID, p.UserID, p.KeyName, orderKey, mark, p.Order, sealed, p.Order.Port, p.State, p.CreatedAt, p.ImageMiB, p.Price, p.Ours); err != nil {
			return err
		}
		for _, r := range runs {
			if err := insertRun(ctx, tx, r); err != nil {
				return err
			}
		}
		return nil
	})
	no, fault := (*Refusal)(nil), (*Fault)(nil)
	if err != nil && !errors.As(err, &no) && !errors.As(err, &fault) {
		err = fmt.Errorf("programs: store an order: %w", err)
	}
	return id, err
}

// Get is one program of a workspace.
func (s *Service) Get(ctx context.Context, workspaceID, id string) (*Program, error) {
	all, err := s.views(ctx, `p.workspace_id = $1 AND p.id = $2`, workspaceID, id)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, ErrNotFound
	}
	return all[0], nil
}

// mostListed is far above what a workspace has that is not over.
const mostListed = 500

// List are the programs of a workspace, the newest first, those that are over for 30 days.
func (s *Service) List(ctx context.Context, workspaceID string) ([]*Program, error) {
	all, err := s.views(ctx, `p.workspace_id = $1 AND (p.ended_at IS NULL OR p.ended_at > $2)`, workspaceID, s.now().Add(-overKept))
	if err == nil && len(all) == 0 && !s.MayOrder(workspaceID) {
		return nil, errOff // who had some before still sees and stops them
	}
	return all, err
}

// views are programs as the routes answer them.
func (s *Service) views(ctx context.Context, where string, args ...any) ([]*Program, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+programColumns+`, p.sealed FROM programs p WHERE `+where+` ORDER BY p.created_at DESC, p.id LIMIT `+fmt.Sprint(mostListed), args...)
	if err != nil {
		return nil, fmt.Errorf("programs: read: %w", err)
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*program, error) {
		var p program
		var sealed []byte
		if err := row.Scan(append(p.columns(), &sealed)...); err != nil || !slices.Contains(p.Order.SettingNames, someSettings) {
			return &p, err
		}
		p.Order.SettingNames = nil
		if sealed == nil { // it is over
			return &p, nil
		}
		words, err := s.sealer.open(p.ID, sealed)
		if err != nil { // its customer must still see and stop it
			s.Logger.ErrorContext(ctx, "an answer without the names of the settings", "program_id", p.ID, "err", err)
		}
		p.Order.SettingNames = slices.Sorted(maps.Keys(words.Settings))
		return &p, nil
	})
	if err != nil {
		return nil, fmt.Errorf("programs: read: %w", err)
	}
	ids := make([]string, len(all))
	for i, p := range all {
		ids[i] = p.ID
	}
	// The newest run of each copy, how many computers the copy has had, and what its older runs have cost.
	rows, err = s.pool.Query(ctx, `
SELECT DISTINCT ON (r.program_id, r.copy) `+runColumns+`, count(*) FILTER (WHERE r.provider_id <> '') OVER c, (sum(r.charged) OVER c)::bigint
  FROM program_runs r WHERE r.program_id = ANY ($1) WINDOW c AS (PARTITION BY r.program_id, r.copy)
 ORDER BY r.program_id, r.copy, r.created_at DESC, r.id`, ids)
	if err != nil {
		return nil, fmt.Errorf("programs: read their runs: %w", err)
	}
	type copyRow struct {
		run
		had     int
		charged int64
	}
	copies, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*copyRow, error) {
		var c copyRow
		return &c, row.Scan(append(c.columns(), &c.had, &c.charged)...)
	})
	if err != nil {
		return nil, fmt.Errorf("programs: read their runs: %w", err)
	}
	of := map[string][]*copyRow{}
	for _, c := range copies {
		of[c.ProgramID] = append(of[c.ProgramID], c)
	}
	now, out := s.now(), make([]*Program, len(all))
	for i, p := range all {
		v := &Program{ID: p.ID, Name: p.Order.Name, Order: p.Order, State: p.State, Reason: p.Reason, Copies: []Copy{},
			PerMinute: grid(p.Price * int64(p.Order.Copies)), CreatedAt: p.CreatedAt.UTC(), EndedAt: utc(p.EndedAt)}
		if key := strings.TrimPrefix(p.KeyName, byKey); key != p.WorkspaceID {
			v.Key = key
		}
		if p.Ours {
			v.PerMinute = grid(0)
		}
		if p.Order.Port > 0 {
			v.URL = s.Base + "/v1/programs/" + p.ID + "/http/"
		}
		if p.State == Ready && p.LastsUntil != nil {
			v.Reason = "Your GRID last until " + p.LastsUntil.UTC().Format("2 January, 15:04") + " UTC. Add some, or it stops then."
		}
		charged := int64(0)
		for _, c := range of[p.ID] {
			charged += c.charged
			if !c.Settled {
				charged += c.costs(p, now)
			}
			v.Copies = append(v.Copies, Copy{Copy: c.Copy, State: c.State, Reason: c.Reason, ReadyAt: utc(c.ReadyAt), ExitCode: c.ExitCode, Runs: c.had})
		}
		v.Charged = grid(charged)
		out[i] = v
	}
	return out, nil
}

// costs is what a run costs until now that is not settled yet, as its end will charge it.
func (r *run) costs(p *program, now time.Time) int64 {
	if r.begins(p) == nil || r.Hold == holdClosed || p.Ours || r.onOwnComputer(p) {
		return 0
	}
	return p.Price * int64(min(startedMinutes(r.counts(p, r.paidTo(p, now))), max(r.ReservedMinutes, 1)))
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// grid is an amount as the answers have it, "0.03".
func grid(a int64) string { return strings.TrimSuffix(credit.Amount(a).String(), " GRID") }

// Stop stops a program of a workspace. Again it is the same.
func (s *Service) Stop(ctx context.Context, workspaceID, id string) (*Program, error) {
	if _, err := s.halt(ctx, "", `p.id = $1 AND p.workspace_id = $2`, id, workspaceID); err != nil {
		return nil, err
	}
	s.wake()
	return s.Get(ctx, workspaceID, id)
}

// Job is what only the computer of a run hears: its arguments and settings. ErrOver: nobody may begin it any
// more.
func (s *Service) Job(ctx context.Context, runID string) (ownWords, error) {
	p, r, err := s.one(ctx, runID)
	if err != nil {
		return ownWords{}, err
	}
	if r.EndedAt != nil || r.Refused != "" || p.StopAt != nil {
		return ownWords{}, ErrOver
	}
	why, err := s.mayBegin(ctx, p, r)
	if err != nil {
		return ownWords{}, errBilling
	}
	if why != "" {
		if _, err := s.pool.Exec(ctx, `UPDATE program_runs SET refused = $2 WHERE id = $1 AND ended_at IS NULL AND ready_at IS NULL`, runID, why); err != nil {
			return ownWords{}, fmt.Errorf("programs: a run without credit: %w", err)
		}
		return ownWords{}, errors.Join(ErrOver, s.poke(ctx, runID))
	}
	var sealed []byte
	if err := s.pool.QueryRow(ctx, `SELECT sealed FROM programs WHERE id = $1`, p.ID).Scan(&sealed); err != nil {
		return ownWords{}, fmt.Errorf("programs: the settings of a program: %w", err)
	}
	return s.sealer.open(p.ID, sealed)
}

// ErrOver: the run has ended, or may not begin.
var ErrOver = errors.New("programs: this run is over")

// enough says whether there is credit for so many minutes of one copy: "" if so, credit.TryLater if other orders
// of the workspace hold it, and it may come back.
func enough(a credit.Account, p *program, minutes int) string {
	needed := credit.Amount(p.Price * int64(minutes))
	switch {
	case a.Frozen:
		return credit.Frozen
	case a.Available >= needed:
		return ""
	case a.Available+a.Reserved-a.ProgramsUsed >= needed:
		return credit.TryLater
	}
	return credit.Insufficient
}

// mayBegin asks before a computer gets a run whether there is still credit: "" if so.
func (s *Service) mayBegin(ctx context.Context, p *program, r *run) (string, error) {
	if p.Ours {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, billingWait)
	defer cancel()
	if !p.Order.Stays {
		return s.Ledger.Good(ctx, r.ID)
	}
	a, err := s.Ledger.Account(ctx, p.WorkspaceID)
	if err != nil {
		return "", err
	}
	return enough(a, p, 1), nil
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
