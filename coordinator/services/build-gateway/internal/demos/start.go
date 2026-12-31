package demos

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// State is a demo as its visitor sees it. It is also what demo-gateway passes on.
type State struct {
	State Status `json:"state"`
	App   string `json:"app"`
	// Platform is that of the app, and so of the phone.
	Platform string `json:"platform"`
	// Size is the one that it was opened with.
	Size Size `json:"size,omitempty"`
	// Reason is there once it has ended.
	Reason Reason `json:"reason,omitempty"`
	// Place is his place among the visitors, 1 for the one that is next. Machine: it is his
	// turn, and he waits for a Mac.
	Place   int  `json:"place,omitempty"`
	Machine bool `json:"machine,omitempty"`
	// Builds is how many builds go before him, beside the visitors. nil: nobody knows.
	Builds *int `json:"builds_before,omitempty"`
	// NoneCan: he waits, and no connected Mac can run his phone. So it is no line, and nobody knows when it opens.
	NoneCan bool `json:"none_can,omitempty"`
	// CouldRun says what kind of computer could, "a Mac with macOS 26 or newer". "": none of that kind was here lately.
	CouldRun string `json:"could_run,omitempty"`
	// Tells: somebody gets a mail when it begins.
	Tells bool `json:"tells,omitempty"`
	// Waited is how long ago he pressed "Start".
	Waited int `json:"waited_seconds"`
	// UpTo is how long a start can take, from the begin on a Mac to the first picture. It is
	// there as long as he waits for that.
	UpTo int `json:"start_up_to_seconds,omitempty"`
	// Away is how long the visitor may be away and keeps his place. It is there as long as he has
	// none of a phone: from its order on a closed page ends nothing.
	Away int `json:"away_seconds,omitempty"`
	// Idle is after how long without a touch it ends by itself, as its maker has set it. Not there: it goes on until somebody ends it.
	Idle int `json:"idle_seconds,omitempty"`
}

// Started is the answer to a visitor who has pressed "Start".
type Started struct {
	ID        string `json:"id"`
	ViewerKey string `json:"viewer_key"`
	State
}

// Start begins a demo for whoever has the reference of a link.
func (s *Service) Start(ctx context.Context, reference string) (*Started, error) {
	if !s.on {
		return nil, ErrOff
	}
	if !isKey(reference) {
		return nil, ErrNoLink
	}
	leave, err := s.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	// Whoever tries references gets his answer here, before he can hold up those who
	// have a real one. There is no limit on tries: nobody finds 256 random bits.
	var link string
	err = s.pool.QueryRow(ctx, `SELECT id FROM build_gateway_demo_links WHERE reference_sha256 = $1`, hashOf(reference)).Scan(&link)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoLink
	}
	if err != nil {
		return nil, err
	}
	d := &Started{ID: newID()}
	var viewer []byte
	d.ViewerKey, viewer = newKey()
	err = s.oneAtATime(ctx, func(tx pgx.Tx) error {
		var workspace, who, why, platform string
		var size Size
		var live bool
		var left, open int
		err := tx.QueryRow(ctx, `
SELECT workspace_id, `+person+`, platform, size, ended_at IS NULL AND expires_at > now(), ended_why, starts_left,
       (SELECT count(*) FROM build_gateway_demos d WHERE d.link_id = l.id AND d.status <> 'ended')
  FROM build_gateway_demo_links l WHERE id = $1 FOR UPDATE`, link).Scan(&workspace, &who, &platform, &size, &live, &why, &left, &open)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNoLink
		case err != nil:
			return err
		case why == ErrNoStart.Code:
			return ErrNoStart
		case why == ErrLinkUsedUp.Code:
			return ErrLinkUsedUp
		case !live:
			return ErrLinkExpired
		case open > 0:
			return ErrRunning
		case left == 0:
			return ErrLinkUsedUp
		case s.kits[platform] == nil:
			return ErrOff
		}
		if err := s.room(ctx, tx, workspace, who); err != nil {
			return err
		}
		if err := s.freeStarts(ctx, tx, workspace, who, false); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE build_gateway_demo_links SET starts_left = starts_left - 1 WHERE id = $1`, link); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
INSERT INTO build_gateway_demos (id, link_id, workspace_id, person, viewer_key_sha256, size) VALUES ($1, $2, $3, $4, $5, $6)`, d.ID, link, workspace, who, viewer, size)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.log.Info("demo started", slog.String("demo_id", d.ID))
	s.soon()
	st, err := s.state(ctx, d.ID)
	if err != nil {
		return nil, err
	}
	d.State = *st
	return d, nil
}

// person is who made a link: the user, or the owner of the key that made it. Anybody can make any
// number of workspaces, so what has a limit for each workspace has the same one for each person.
// Without a user it is the workspace: two such keys are not one person.
const person = `COALESCE(NULLIF(made_by, ''), workspace_id)`

// room counts what visitors have open; the phones of owners have a number of their own. The order
// of the checks is that of who can do something about it.
func (s *Service) room(ctx context.Context, tx pgx.Tx, workspace, who string) error {
	var all, open int
	if err := tx.QueryRow(ctx, `
SELECT count(*), GREATEST(count(*) FILTER (WHERE d.workspace_id = $1), count(*) FILTER (WHERE d.person = $2))
  FROM build_gateway_demos d JOIN build_gateway_demo_links l ON l.id = d.link_id WHERE d.status <> 'ended' AND NOT l.owned`, workspace, who).Scan(&all, &open); err != nil {
		return err
	}
	switch l := s.limits; {
	case open >= l.OpenPerSpace:
		return ErrWorkspace
	case all >= l.Open:
		return ErrBusy
	}
	return nil
}

// freeStarts refuses whoever lets machines start phones again and again and hardly has one. A phone costs from its first
// picture on (builds.Phones), so without this he would have those machines for nothing. In 24 hours his starts may take
// FreeStarts longer than he had phones. A start that failed before our program was there is our own fault, and does
// not count. One that failed after it is mostly a slow Mac, but the app may have kept the picture away: five minutes of
// it count. The visitors of his links and he himself, with the phones that he owns, have such a time each.
func (s *Service) freeStarts(ctx context.Context, tx pgx.Tx, workspace, who string, owned bool) error {
	var much bool
	if err := tx.QueryRow(ctx, `
SELECT COALESCE(GREATEST(sum(free) FILTER (WHERE workspace_id = $1), sum(free) FILTER (WHERE person = $2)) >= $4::interval, FALSE)
  FROM (SELECT d.workspace_id, d.person, CASE
                 WHEN d.picture_at IS NULL AND d.reason = ANY($6) THEN LEAST(d.ended_at - d.begun_at, interval '5 minutes')
                 WHEN d.picture_at IS NULL THEN COALESCE(d.ended_at, now()) - d.begun_at
                 ELSE d.picture_at - d.begun_at - (COALESCE(d.ended_at, now()) - d.picture_at)
               END AS free
          FROM build_gateway_demos d JOIN build_gateway_demo_links l ON l.id = d.link_id
         WHERE (d.workspace_id = $1 OR d.person = $2) AND l.owned = $3 AND d.created_at > now() - interval '1 day' AND d.begun_at IS NOT NULL
           AND NOT (d.reason = ANY($5) OR d.device_at IS NULL AND d.reason = ANY($6))) AS starts`,
		workspace, who, owned, s.limits.FreeStarts, slices.Collect(maps.Keys(givenBack)), []Reason{StartFailed, DeviceLost}).Scan(&much); err != nil {
		return err
	}
	if much {
		return ErrManyStarts
	}
	return nil
}

// StateFor answers a visitor who shows the key of his demo. Whoever asks has got it, so he has come
// (see expire), also when no socket gets through to him. It says no more than that: his place in the
// line, and a Mac for him, take a socket.
func (s *Service) StateFor(ctx context.Context, id, viewerKey string) (*State, error) {
	if !isKey(viewerKey) {
		return nil, ErrNoDemo
	}
	leave, err := s.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	var known bool
	err = s.pool.QueryRow(ctx, `
WITH came AS (
  UPDATE build_gateway_demos SET viewer_seen_at = created_at + interval '1 microsecond'
   WHERE id = $1 AND viewer_key_sha256 = $2 AND viewer_seen_at = created_at)
SELECT TRUE FROM build_gateway_demos WHERE id = $1 AND viewer_key_sha256 = $2`, id, hashOf(viewerKey)).Scan(&known)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoDemo
	}
	if err != nil {
		return nil, err
	}
	return s.state(ctx, id)
}

func (s *Service) state(ctx context.Context, id string) (*State, error) {
	return s.stateIn(ctx, s.pool, id)
}

// Reader is a pool, or a transaction in which several answers belong to one moment.
type Reader interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

var (
	_ Reader = (*pgxpool.Pool)(nil)
	_ Reader = (pgx.Tx)(nil)
)

func (s *Service) stateIn(ctx context.Context, q Reader, id string) (*State, error) {
	st := &State{}
	var before int
	var ordered, sized, visits bool
	// The line is that of claim: whoever has an order, and then as they get one.
	err := q.QueryRow(ctx, `
WITH me AS (SELECT d.*, t.* FROM build_gateway_demos d, `+turn+` WHERE d.id = $1)
SELECT d.status, d.reason, l.app, l.platform, d.size, d.sized, d.order_id IS NOT NULL, d.ordered_at IS NOT NULL,
       (SELECT count(*) FROM me, (SELECT d.*, t.* FROM build_gateway_demos d, `+turn+` WHERE d.status <> 'ended' AND NOT (`+stuck+`)) o
         WHERE me.order_id IS NULL AND o.id <> me.id
           AND (o.order_id IS NOT NULL OR (o.refused_at, o.round, o.served, o.created_at, o.id) < (me.refused_at, me.round, me.served, me.created_at, me.id))),
       CASE WHEN d.status <> 'waiting' THEN NULL WHEN d.ordered_at IS NOT NULL THEN d.builds_before
            ELSE (SELECT o.builds_before_next FROM build_gateway_demos o
                   WHERE o.status <> 'ended' AND o.ordered_at IS NOT NULL ORDER BY o.ordered_at DESC LIMIT 1) END,
       d.none_can AND d.status = 'waiting', d.could_run, d.tell <> '', NOT l.owned,
       extract(epoch FROM COALESCE(d.picture_at, d.ended_at, now()) - d.created_at)::int, COALESCE(l.idle_seconds, 0)
  FROM me d JOIN build_gateway_demo_links l ON l.id = d.link_id`, id).
		Scan(&st.State, &st.Reason, &st.App, &st.Platform, &st.Size, &sized, &ordered, &st.Machine, &before, &st.Builds, &st.NoneCan, &st.CouldRun, &st.Tells, &visits, &st.Waited, &st.Idle)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoDemo
	}
	if err != nil {
		return nil, err
	}
	st.Size = st.Size.On(st.Platform, sized)
	st.Machine = st.Machine && st.State == Waiting
	if st.State == Ended {
		return st, nil
	}
	if !st.NoneCan {
		st.CouldRun = ""
	}
	if !ordered || st.NoneCan && visits { // see expire
		st.Away = seconds(s.limits.VisitorAway)
	}
	switch st.State {
	case Running:
		return st, nil
	case Waiting:
		st.Place = before + 1
	}
	// All but one of the last ten starts of this platform took no longer than this.
	var starts int
	err = q.QueryRow(ctx, `
SELECT count(*), COALESCE(percentile_disc(0.9) WITHIN GROUP (ORDER BY extract(epoch FROM picture_at - begun_at)), 0)::int
  FROM (SELECT picture_at, begun_at FROM build_gateway_demos
         WHERE picture_at IS NOT NULL AND begun_at IS NOT NULL
           AND (SELECT platform FROM build_gateway_demo_links l WHERE l.id = link_id) = $1 ORDER BY picture_at DESC LIMIT 10) t`, st.Platform).Scan(&starts, &st.UpTo)
	if starts < 10 {
		st.UpTo = max(st.UpTo, freshStart)
	}
	return st, err
}

// freshStart is what a start takes on a Mac whose machine has never started an iPhone, in
// seconds: 219 were measured. Few starts say nothing about the next one, so until there are ten
// nobody hears less. For Android nobody has measured it yet.
const freshStart = 240
