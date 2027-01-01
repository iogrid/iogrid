// Package mails writes the mails that people need besides the sign-in code: one mail for one event,
// once (docs/adr/0017-mails-that-people-need.md).
//
// An event is a row of the table mails, written in one transaction with what it is about where that
// lies in this database, and otherwise told by another service with a name that is the same each
// time (package news). A loop hands the rows that are due to the notification service of the platform,
// each as a notice of one of our own types (types/*.json), which it registers there itself.
//
// Every notice has a key that is made of its row, and the service makes one mail of one key, however
// often it hears it. It remembers a key for 24 hours. So a try that nobody has answered is made again
// for less than that, and the service then says what became of the first one. After that nobody knows it
// any more: the mail counts as unsure and is never sent a second time.
package mails

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	netmail "net/mail"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/notice"
	"github.com/iogrid/iogrid/coordinator/shared/news"
)

const (
	// between is the pause after a mail, so that many at once, on the day something opens, do not
	// leave as one flood from the sender of the sign-in codes.
	between = 2 * time.Second
	// looks is how often a loop without work looks for some.
	looks = 5 * time.Second
	// within is for one whole mail. It has to be less than the first pause below, and than what a
	// pod gets to end (terminationGracePeriodSeconds).
	within = 25 * time.Second
	// kept is how long a row stays when its mail is over.
	kept = 90 * day
	// asks is how long the notification service is asked again about a mail that it may have. It has to be
	// less than the 24 hours for which it knows the key.
	asks = 23 * time.Hour
	// longestEnd is how long after its first try a mail may still leave there. The service takes 7 days at most.
	longestEnd = 6 * day
	// learns is how often a notification service that cannot take our types is asked whether it can now.
	learns = 10 * time.Minute
)

// next is when a mail whose try has just begun may be tried again: after 2, 4, 8, 16, 32 minutes, and
// then each hour. Until then nobody else takes it.
const next = `now() + make_interval(mins => LEAST(60, 2 ^ LEAST(tries + 1, 6))::int)`

// Box is the outbox.
type Box struct {
	Setting
	pool  *pgxpool.Pool
	log   *slog.Logger
	site  *url.URL
	types map[string]notice.Type

	between, looks time.Duration

	asking     sync.Mutex  // one asks at a time whether it takes our types
	registered atomic.Bool // it has them
	cannot     atomic.Bool // it cannot take any, and the log has said so
}

// Post is the notification service (package notice).
type Post interface {
	Call(ctx context.Context, name string) error
	Register(ctx context.Context, name string, t notice.Type) error
	Send(ctx context.Context, n notice.Notice) (notice.Became, error)
}

// Setting is what an installation decides.
type Setting struct {
	Site string // the address of the website
	// Writes: while it is not set, the outbox takes and sends nothing but what no switch stops (news.Always).
	Writes bool
	// Post takes the mails. Nil: this installation has none, and the mails wait until they are no news any more.
	Post Post
	// Operators is the address that hears of a new alarm. Empty: nobody does.
	Operators string
	// Raise makes an alarm for the operators (guess.Billing), of a mail that must not get lost. It may be nil.
	Raise func(ctx context.Context, kind, reference, text string) error
}

// New returns the outbox of an installation.
func New(pool *pgxpool.Pool, s Setting, log *slog.Logger) (*Box, error) {
	u, err := url.Parse(s.Site)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("mails: the address of the website is not good")
	}
	if s.Operators != "" { // they may have written a name with it
		to, err := netmail.ParseAddress(s.Operators)
		if err != nil {
			log.Error("nobody gets a mail about an alarm: the address of the operators (IOGRID_ALARM_MAIL_TO) is none")
			to = &netmail.Address{}
		}
		s.Operators = to.Address
	}
	t, err := types(u)
	if err != nil {
		return nil, err
	}
	return &Box{Setting: s, pool: pool, log: log, site: u, types: t, between: between, looks: looks}, nil
}

// On reports whether this installation writes these mails. Those of news.Always it writes in any case.
func (b *Box) On() bool { return b != nil && b.Writes }

// CanLeave reports whether a mail that is written now can leave soon. It cannot while the notification service of the
// platform is too old for ours. Then it waits, and leaves by itself if the service learns it in time.
func (b *Box) CanLeave() bool { return b.On() && !b.cannot.Load() }

// ErrBad refuses an event that is none.
var ErrBad = errors.New("mails: no such event, or something is missing in it")

// told are the kinds that another service may tell.
var told = map[string]bool{news.Ready: true, news.First: true, news.Silent: true, news.Low: true, news.Kept: true, news.Paid: true,
	news.Opens: true, news.Wallet: true, news.WalletOff: true, news.Alarm: true}

// Tell takes an event from another service and says what becomes of it, in the words of package news.
func (b *Box) Tell(ctx context.Context, e news.Event) (string, error) {
	f := facts{Facts: e.Facts}
	whose := (e.User != uuid.Nil) != (e.Workspace != uuid.Nil)
	address := ""
	if e.Kind == news.Alarm {
		whose = e.User == uuid.Nil && e.Workspace == uuid.Nil
	}
	if !told[e.Kind] || e.Name == "" || len(e.Name) > 200 || e.About == "" || len(e.About) > 200 || !whose ||
		!f.complete(e.Kind) || e.At.IsZero() || time.Until(e.At) > time.Hour {
		return "", ErrBad
	}
	if b == nil || !b.Writes && !news.Always[e.Kind] {
		return news.Off, nil
	}
	if e.Kind == news.Alarm {
		address = b.Operators
	}
	k := kinds[e.Kind]
	ends := e.At.Add(k.news)
	if time.Now().After(ends) {
		return news.Old, nil
	}
	// It does not ask the notification service now: whoever tells an event does not wait that long.
	state := news.Taken
	if news.Always[e.Kind] && !b.registered.Load() {
		state = news.Waits
		f.Waits = e.Kind == news.Alarm
	}
	isNew := false
	err := pgx.BeginFunc(ctx, b.pool, func(tx pgx.Tx) error {
		// Two events about the same thing at once: the second one sees the first.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('mails'), hashtext($1))`, e.Kind+" "+e.About); err != nil {
			return err
		}
		// Whoever has bought GRID for a team may have deleted the account since. The GRID are in the
		// team all the same, so its owner hears of them.
		workspace := e.Workspace
		if e.Kind == news.Paid && workspace == uuid.Nil {
			workspace, _ = uuid.Parse(e.About)
		}
		var user, waits *uuid.UUID
		var known, enough bool
		if e.Kind == news.Alarm {
			// billing-svc tells an alarm again until its mail can leave, together with those that came since. So
			// the newest event takes the place of the one that waits, and there is one mail.
			err := tx.QueryRow(ctx, `SELECT id FROM mails WHERE kind = $1 AND state = 'waiting' AND handed_at IS NULL AND facts->>'waits' = 'true'
				ORDER BY made_at LIMIT 1 FOR UPDATE`, e.Kind).Scan(&waits)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		err := tx.QueryRow(ctx, `SELECT COALESCE(
				(SELECT u.id FROM users u WHERE u.id = $3 AND u.deleted_at IS NULL),
				(SELECT u.id FROM workspaces w JOIN users u ON u.id = w.owner_user_id WHERE w.id = $4 AND u.deleted_at IS NULL)),
				EXISTS (SELECT FROM mails WHERE kind = $1 AND event = $2 AND id IS DISTINCT FROM $7),
				EXISTS (SELECT FROM mails WHERE kind = $1 AND about = $5 AND made_at > now() - make_interval(secs => $6))`,
			e.Kind, e.Name, nullable(e.User), nullable(workspace), e.About, k.rest.Seconds(), waits).Scan(&user, &known, &enough)
		switch {
		case err != nil:
			return err
		case known:
			state = news.Known
		case waits != nil && address != "":
			return renew(ctx, tx, *waits, row{event: e.Name, address: address, facts: f, ends: ends})
		case enough:
			state = news.Enough
		case user == nil && address == "":
			state = news.Nobody
		default:
			isNew = true
			return put(ctx, tx, row{kind: e.Kind, event: e.Name, about: e.About, user: user, address: address, facts: f, ends: ends})
		}
		return nil
	})
	if err == nil && isNew && state == news.Waits {
		b.log.WarnContext(ctx, "a mail is kept until the notification service has the types of our mails", slog.String("kind", e.Kind))
	}
	return state, err
}

func nullable(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

type row struct {
	kind, event, about, address string
	user                        *uuid.UUID
	facts                       facts
	ends                        time.Time
}

type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func put(ctx context.Context, q execer, r row) error {
	facts, err := json.Marshal(r.facts)
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `INSERT INTO mails (kind, event, about, user_id, address, facts, ends_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (kind, event) DO NOTHING`, r.kind, r.event, r.about, r.user, r.address, facts, r.ends)
	return err
}

// renew puts a newer event into the row of one that waits. When it need not wait any more its mail leaves now.
func renew(ctx context.Context, q execer, id uuid.UUID, r row) error {
	facts, err := json.Marshal(r.facts)
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `UPDATE mails SET event = $2, address = $3, facts = $4, ends_at = $5, next_at = CASE WHEN $6 THEN next_at ELSE now() END
		WHERE id = $1`, id, r.event, r.address, facts, r.ends, r.facts.Waits)
	return err
}

// Invited writes the mail for an address that was put on the list of the invited in this
// transaction. Whoever was taken off the list and comes back on it gets a second one.
func (b *Box) Invited(ctx context.Context, tx pgx.Tx, address string) error {
	if !b.On() {
		return nil
	}
	return put(ctx, tx, row{
		kind: Invited, event: uuid.NewString(), about: Invited, address: address, ends: time.Now().Add(kinds[Invited].news),
	})
}

// Leaves writes to each of these addresses of a person that their account is deleted at that moment, because somebody
// who looks after ioGrid has set it. It reports whether a mail leaves.
func (b *Box) Leaves(ctx context.Context, tx pgx.Tx, user uuid.UUID, addresses []string, at time.Time) (bool, error) {
	if !b.On() {
		return false, nil
	}
	for _, a := range addresses {
		if err := put(ctx, tx, row{kind: Leaves, event: uuid.NewString(), about: Leaves, address: a, user: &user, facts: facts{At: at}, ends: at}); err != nil {
			return false, err
		}
	}
	return len(addresses) > 0 && b.CanLeave(), nil
}

// Run sends what is due until ctx ends. It does not leave a mail in the middle: it returns when the
// one that it has begun is over.
func (b *Box) Run(ctx context.Context) {
	if b == nil {
		return
	}
	var asked time.Time
	for ctx.Err() == nil {
		// Also when no mail is due, so that the log says how it stands.
		if !b.registered.Load() && time.Since(asked) >= learns {
			b.ready(ctx)
			asked = time.Now()
		}
		some, err := b.One(ctx)
		if err != nil {
			b.log.WarnContext(ctx, "the outbox of mails cannot be used now, it is tried again", slog.String("error", err.Error()))
		}
		pause := b.looks
		if some && err == nil {
			pause = b.between
		}
		select {
		case <-ctx.Done():
		case <-time.After(pause):
		}
	}
}

// one is a row that this process has taken for one try.
type one struct {
	id      uuid.UUID
	kind    string
	about   string
	user    *uuid.UUID // nil: only the address is known
	try     int
	facts   []byte
	address string // of the row, or the proven one of the person
	stopped bool   // nobody is there any more, or does not want it
	late    bool
	handed  bool // the notification service may have it from an earlier try
	old     bool // and that was so long ago that it does not know it any more
	ends    time.Time
}

// One takes one mail that is due through one try. It reports whether there was one.
func (b *Box) One(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), within)
	defer cancel()
	m, err := b.take(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	log := b.log.With(slog.String("mail", m.id.String()), slog.String("kind", m.kind), slog.Int("try", m.try))
	nobody := m.stopped || m.address == ""
	switch {
	case m.handed && (m.old || nobody):
		log.WarnContext(ctx, "nobody knows whether a mail has arrived. It is not sent again")
		return true, b.over(ctx, m, "unsure")
	case m.late && !m.handed:
		if b.CanLeave() || news.Always[m.kind] { // else one line has said it for all
			log.WarnContext(ctx, "a mail could not leave while it was news, it is not sent any more")
		}
		return true, b.over(ctx, m, "late")
	case nobody:
		return true, b.over(ctx, m, "stopped")
	}
	var f facts
	err = json.Unmarshal(m.facts, &f)
	if err == nil && ofABalance[m.kind] {
		var bad error
		if f.In, bad = b.whereIs(ctx, m); bad != nil {
			return true, bad // nothing has left, so it is tried again
		}
	}
	var values map[string]any
	if err == nil {
		values, err = write(m.kind, f, b.site)
	}
	if err != nil {
		log.ErrorContext(ctx, "a mail cannot be written", slog.String("error", err.Error()))
		return true, b.over(ctx, m, "refused")
	}
	if !b.ready(ctx) {
		return true, nil // it waits, and it is late when it is no news any more
	}
	first, err := b.handOver(ctx, m)
	if err != nil {
		return true, err
	}
	n := notice.Notice{Type: m.kind, To: m.address, Values: values, Key: notice.KeyOf(m.id), Ends: m.ends}
	if last := first.Add(longestEnd); last.Before(n.Ends) {
		n.Ends = last
	}
	became, err := b.Post.Send(ctx, n)
	if errors.Is(err, notice.ErrUnknownType) && b.again(ctx) {
		became, err = b.Post.Send(ctx, n)
	}
	// What follows is about a mail that may have left, so it gets its own time.
	ctx, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer done()
	if err == nil {
		log = log.With(slog.String("notice", became.ID), slog.String("reason", became.Reason))
		switch became.State {
		case notice.Sent:
			log.InfoContext(ctx, "a mail was sent")
			return true, b.over(ctx, m, "sent")
		case notice.Refused:
			log.WarnContext(ctx, "the notification service cannot deliver a mail")
			return true, b.over(ctx, m, "refused")
		case notice.Late:
			log.WarnContext(ctx, "a mail could not leave while it was news, it is not sent any more")
			return true, b.over(ctx, m, "late")
		}
		log.InfoContext(ctx, "the notification service has a mail and has not sent it yet")
		return true, nil
	}
	nothing := errors.Is(err, notice.ErrNotThere)
	switch {
	case errors.Is(err, notice.ErrNoMailbox):
		log.WarnContext(ctx, "the notification service does not write to this address")
		return true, b.over(ctx, m, "refused")
	case errors.Is(err, notice.ErrOther):
		log.WarnContext(ctx, "nobody knows whether a mail has arrived. It is not sent again", slog.String("error", err.Error()))
		return true, b.over(ctx, m, "unsure")
	case nothing && m.late:
		log.WarnContext(ctx, "a mail could not leave while it was news, it is not sent any more")
		return true, b.over(ctx, m, "late")
	}
	log.WarnContext(ctx, "a mail could not leave, it is tried again", slog.String("error", err.Error()))
	if nothing || (errors.Is(err, notice.ErrNotAsked) && !m.handed) {
		_, err := b.pool.Exec(ctx, `UPDATE mails SET handed_at = NULL WHERE id = $1 AND tries = $2 AND state = 'waiting'`, m.id, m.try)
		return true, err
	}
	return true, nil
}

// ready reports whether the notification service has our types, and gives them to it when it does not.
// That it cannot take any is no error of ours: the log says so once, and the mails wait.
func (b *Box) ready(ctx context.Context) bool {
	b.asking.Lock()
	defer b.asking.Unlock()
	if b.registered.Load() {
		return true
	}
	err := notice.ErrNoTypes
	if b.Post != nil {
		err = b.register(ctx)
	}
	switch {
	case err == nil:
		b.registered.Store(true)
		b.cannot.Store(false)
		b.log.InfoContext(ctx, "the notification service has the types of our mails")
		return true
	case !errors.Is(err, notice.ErrNoTypes):
		b.log.WarnContext(ctx, "the notification service has not taken the types of our mails, it is asked again", slog.String("error", err.Error()))
	case !b.cannot.Swap(true):
		why := "the notification service of this platform takes no types of its callers yet"
		if b.Post == nil {
			why = "this installation has no notification service"
		}
		b.log.WarnContext(ctx, "no mail that people need can leave yet: they wait, begin by themselves when it can, and are dropped when they are no news any more",
			slog.String("why", why))
	}
	return false
}

// again is ready for a service that does not know a type any more.
func (b *Box) again(ctx context.Context) bool {
	b.registered.Store(false)
	return b.ready(ctx)
}

func (b *Box) register(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := b.Post.Call(ctx, notice.Caller); err != nil {
		return err
	}
	for name, t := range b.types {
		if err := b.Post.Register(ctx, name, t); err != nil {
			return err
		}
	}
	return nil
}

// take makes the mail that has waited longest this process's own until its next time.
func (b *Box) take(ctx context.Context) (m one, err error) {
	var prefs []byte
	var gone bool
	err = b.pool.QueryRow(ctx, `
		WITH due AS (
			UPDATE mails SET tries = tries + 1, next_at = `+next+`
			 WHERE id = (SELECT id FROM mails WHERE state = 'waiting' AND next_at <= now() AND ($2 OR kind = ANY($3))
			              ORDER BY next_at, id LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING *)
		SELECT d.id, d.kind, d.about, u.id, d.tries, d.facts, d.ends_at, d.ends_at <= now(), d.handed_at IS NOT NULL,
		       COALESCE(d.handed_at < now() - make_interval(secs => $1), false),
		       d.user_id IS NOT NULL AND u.id IS NULL, u.notification_prefs,
		       COALESCE(NULLIF(d.address, ''), (
		           -- what he has proven, and not what stands in his profile
		           SELECT i.email::text FROM identifiers i WHERE i.user_id = u.id AND i.verified AND i.email IS NOT NULL
		            ORDER BY (i.email = u.primary_email) DESC NULLS LAST, i.last_used_at DESC, i.id LIMIT 1), '')
		  FROM due d LEFT JOIN users u ON u.id = d.user_id AND u.deleted_at IS NULL`, asks.Seconds(), b.Writes, slices.Collect(maps.Keys(news.Always))).
		Scan(&m.id, &m.kind, &m.about, &m.user, &m.try, &m.facts, &m.ends, &m.late, &m.handed, &m.old, &gone, &prefs, &m.address)
	m.stopped = gone || stopped(prefs, kinds[m.kind].key)
	return m, err
}

// whereIs says which balance a payment went into, as whoever gets the mail finds it on the page. It is
// read when the mail leaves: its row keeps no name that somebody has typed.
func (b *Box) whereIs(ctx context.Context, m one) (in balance, err error) {
	workspace, bad := uuid.Parse(m.about)
	if bad != nil || m.user == nil {
		return balance{}, nil
	}
	// The page calls the same one "My own" (FirstOwnWorkspace).
	err = b.pool.QueryRow(ctx, `
		SELECT w.id, w.name, w.id IS NOT DISTINCT FROM (
			SELECT o.id FROM workspaces o JOIN workspace_members p ON p.workspace_id = o.id AND p.user_id = o.owner_user_id
			 WHERE o.owner_user_id = $2 AND o.deleted_at IS NULL ORDER BY o.created_at, o.id LIMIT 1)
		  FROM workspaces w JOIN workspace_members m ON m.workspace_id = w.id AND m.user_id = $2
		 WHERE w.id = $1 AND w.deleted_at IS NULL`, workspace, m.user).Scan(&in.Workspace, &in.Name, &in.Own)
	if errors.Is(err, pgx.ErrNoRows) { // not in that team any more
		return balance{}, nil
	}
	return in, err
}

// ofABalance are the kinds about the GRID of a workspace: their button opens that balance, not the one that was open last.
var ofABalance = map[string]bool{news.Paid: true, news.Low: true, news.Kept: true}

// stopped reports whether a person has switched a key off. The prefs are as the website writes them:
// {"computer_silent":{"email":false}}.
func stopped(prefs []byte, key string) bool {
	if key == "" || len(prefs) == 0 {
		return false
	}
	var all map[string]json.RawMessage
	var this struct {
		Email *bool `json:"email"`
	}
	return json.Unmarshal(prefs, &all) == nil && json.Unmarshal(all[key], &this) == nil && this.Email != nil && !*this.Email
}

var errTaken = errors.New("mails: this try is too late, somebody else has the mail")

// handOver writes down that the notification service may have the mail from now on, and says since when it
// may. Only the newest try may do it.
func (b *Box) handOver(ctx context.Context, m one) (since time.Time, err error) {
	err = b.pool.QueryRow(ctx, `UPDATE mails SET handed_at = COALESCE(handed_at, now())
		WHERE id = $1 AND tries = $2 AND state = 'waiting' RETURNING handed_at`, m.id, m.try).Scan(&since)
	if errors.Is(err, pgx.ErrNoRows) {
		return since, errTaken
	}
	return since, err
}

// over ends a mail. The address stays only where a person may have to write by hand.
func (b *Box) over(ctx context.Context, m one, state string) error {
	if kinds[m.kind].alarm && b.Raise != nil && (state == "unsure" || state == "refused" || state == "late") {
		// When it fails the mail stays, and its next try comes here again.
		if err := b.Raise(ctx, "owner_not_mailed", m.id.String(), "The mail \""+m.kind+"\" to the owner of a computer about the wallet "+
			"has not arrived, or perhaps not ("+state+"). The command mails of identity-svc shows it."); err != nil {
			return err
		}
	}
	_, err := b.pool.Exec(ctx, `UPDATE mails SET state = $3, over_at = now(), facts = '{}',
			address = CASE WHEN $3 IN ('sent', 'stopped') THEN '' ELSE address END
		WHERE id = $1 AND tries = $2 AND state = 'waiting'`, m.id, m.try, state)
	return err
}

// Purge deletes what was over long ago. By then the event is so old that nobody can tell it again.
func Purge(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, `DELETE FROM mails WHERE over_at < now() - make_interval(secs => $1)`, kept.Seconds())
	return err
}

// Count is how many mails of a kind are in a state.
type Count struct {
	Kind, State string
	Mails       int
}

// Trouble is a mail that has not arrived, or perhaps not.
type Trouble struct {
	ID          uuid.UUID
	Kind, State string
	Address     string
	User        *uuid.UUID
	Tries       int
	Made        time.Time
}

// Look says what became of the mails of the last weeks.
func (b *Box) Look(ctx context.Context) ([]Count, []Trouble, error) {
	rows, err := b.pool.Query(ctx, `SELECT kind, state, count(*)::int FROM mails GROUP BY 1, 2 ORDER BY 1, 2`)
	if err != nil {
		return nil, nil, err
	}
	counts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Count])
	if err != nil {
		return nil, nil, err
	}
	rows, err = b.pool.Query(ctx, `SELECT id, kind, state, address, user_id, tries, made_at FROM mails
		WHERE state IN ('unsure', 'refused', 'late') OR (state = 'waiting' AND tries > 0) ORDER BY made_at DESC, id LIMIT 100`)
	if err != nil {
		return nil, nil, err
	}
	trouble, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Trouble])
	return counts, trouble, err
}

// Waiting are the people who want to hear that something has opened, and were not told.
type Waiting struct {
	Known   int // have an account, or an invitation: somebody has vouched for the address
	Unknown int // anybody can have typed these
}

// Asked counts who waits for one thing.
func (b *Box) Asked(ctx context.Context, what string) (w Waiting, err error) {
	if opens[what] == "" {
		return w, fmt.Errorf("%w: %q is nothing that people can wait for", ErrBad, what)
	}
	err = b.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE known), count(*) FILTER (WHERE NOT known) FROM (`+asked+`) a`, what).Scan(&w.Known, &w.Unknown)
	return w, err
}

const asked = `SELECT w.address, u.id AS user_id, u.id IS NOT NULL OR i.address IS NOT NULL AS known
	  FROM wishes w
	  LEFT JOIN invited_addresses i ON i.address = w.address
	  LEFT JOIN LATERAL (
		SELECT u.id FROM identifiers f JOIN users u ON u.id = f.user_id
		 WHERE f.email = w.address::citext AND f.verified AND u.deleted_at IS NULL
		 ORDER BY f.last_used_at DESC, f.id LIMIT 1) u ON true
	 WHERE w.what = $1 AND w.told_at IS NULL`

// Open writes one mail to each who waits for it, and that they were told: in one transaction, so
// that a second call finds nobody. page is where the thing is on the website. The addresses that
// nobody has vouched for are left out, unless everybody is asked for; they keep their place. While no mail
// can leave nobody is told, because each is told only once.
func (b *Box) Open(ctx context.Context, what, where string, everybody bool) (n int, err error) {
	f := facts{What: what, Page: where}
	switch {
	case !f.complete(Opened):
		return 0, ErrBad
	case !b.On():
		return 0, errors.New("mails: this installation writes no such mails, they are switched off")
	case !b.ready(ctx):
		return 0, errors.New("mails: no mail can leave now, so nobody was told and all keep their place")
	}
	err = pgx.BeginFunc(ctx, b.pool, func(tx pgx.Tx) error {
		// The rows are locked first: of two calls at once the second one sees who was told.
		if _, err := tx.Exec(ctx, `SELECT FROM wishes WHERE what = $1 AND told_at IS NULL ORDER BY address FOR UPDATE`, what); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT address, user_id FROM (`+asked+`) a WHERE known OR $2 ORDER BY address`, what, everybody)
		if err != nil {
			return err
		}
		type person struct {
			Address string
			User    *uuid.UUID
		}
		people, err := pgx.CollectRows(rows, pgx.RowToStructByPos[person])
		if err != nil {
			return err
		}
		// At this pace the last of them is sent long after the first.
		ends := time.Now().Add(kinds[Opened].news + time.Duration(len(people))*2*b.between)
		for _, p := range people {
			if _, err := tx.Exec(ctx, `UPDATE wishes SET told_at = now() WHERE address = $1 AND what = $2`, p.Address, what); err != nil {
				return err
			}
			if err := put(ctx, tx, row{kind: Opened, event: uuid.NewString(), about: what, address: p.Address, user: p.User, facts: f, ends: ends}); err != nil {
				return err
			}
		}
		n = len(people)
		return nil
	})
	return n, err
}
