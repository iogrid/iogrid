package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/shared/mail"
)

// The answers to somebody who deletes the account, besides a fault of the database.
var (
	ErrOthersInTeam = errors.New("identity-svc: other people are in a workspace of this person")
	ErrBegun        = errors.New("identity-svc: the account is being deleted and cannot be kept any more")
	ErrKeysLeft     = errors.New("identity-svc: a key that this person has made is not ended yet")
	ErrNotSet       = errors.New("identity-svc: the account is not set to be deleted")
	ErrTheirOwn     = errors.New("identity-svc: the person has set it alone, and nobody else takes that back")
)

// Leaving is somebody who has asked that the account be deleted.
type Leaving struct {
	AskedAt time.Time `json:"asked_at"`
	EndsAt  time.Time `json:"ends_at"`  // until then it can be taken back
	GivesUp int64     `json:"gives_up"` // of the balance
	Held    string    `json:"held"`     // what stood in the way at the end
	Begun   bool      `json:"begun"`
}

// OwnWorkspace is one that goes with its owner. Others counts the members beside the owner.
type OwnWorkspace struct {
	ID     uuid.UUID `json:"id"`
	Name   string    `json:"name"`
	Others int       `json:"others"`
	Closed bool      `json:"closed"`
}

// Due is a leaving whose time has come, for the one who has taken it.
type Due struct {
	UserID     uuid.UUID      `json:"user_id"`
	GivesUp    int64          `json:"gives_up"`
	Begun      bool           `json:"begun"`
	Erased     bool           `json:"erased"`
	Workspaces []OwnWorkspace `json:"workspaces" db:"-"`
	// Mails are the addresses that the person has proven, for the services that know people by them.
	// Once this service has forgotten the person there are none.
	Mails []string `json:"mails" db:"-"`
}

// LeavingOf says whether the person has asked for it, nil when not. ErrNotFound: there is no such
// account.
func (s *Store) LeavingOf(ctx context.Context, user uuid.UUID) (*Leaving, []OwnWorkspace, error) {
	var there bool
	if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND deleted_at IS NULL)`, user).Scan(&there); err != nil {
		return nil, nil, err
	}
	if !there {
		return nil, nil, ErrNotFound
	}
	own, err := ownWorkspaces(ctx, s.Pool, user)
	if err != nil {
		return nil, nil, err
	}
	l, err := leavingOf(ctx, s.Pool, user)
	return l, own, err
}

// Deleted says whether this account was here and is deleted, or is being deleted. An id that this service
// has never seen is no such account.
func (s *Store) Deleted(ctx context.Context, user uuid.UUID) (is bool, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND deleted_at IS NOT NULL)`, user).Scan(&is)
	return is, err
}

func leavingOf(ctx context.Context, q Querier, user uuid.UUID) (*Leaving, error) {
	l := &Leaving{}
	err := q.QueryRow(ctx, `SELECT asked_at, ends_at, gives_up, held, begun_at IS NOT NULL FROM leavings WHERE user_id = $1`, user).
		Scan(&l.AskedAt, &l.EndsAt, &l.GivesUp, &l.Held, &l.Begun)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return l, err
}

// ownWorkspaces are all that the person owns, those that are closed too: something of them may
// still be elsewhere.
func ownWorkspaces(ctx context.Context, q Querier, owner uuid.UUID) ([]OwnWorkspace, error) {
	rows, err := q.Query(ctx, `
		SELECT w.id, w.name,
		       (SELECT count(*) FROM workspace_members m WHERE m.workspace_id = w.id AND m.user_id <> $1 AND w.deleted_at IS NULL),
		       w.deleted_at IS NOT NULL
		  FROM workspaces w WHERE w.owner_user_id = $1 ORDER BY w.created_at, w.id`, owner)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[OwnWorkspace])
}

// Leave writes down that the person wants the account deleted. Asked again it stays with the first
// day, and only what is given up of the balance changes. ErrOthersInTeam: first the others have to
// go, or somebody of them has to have the workspace.
func (s *Store) Leave(ctx context.Context, user uuid.UUID, after time.Duration, givesUp int64) (*Leaving, error) {
	return s.LeaveFor(ctx, user, nil, after, givesUp, nil)
}

// Tell writes to these addresses that the account is deleted at that moment, in the transaction that sets it.
type Tell func(ctx context.Context, tx pgx.Tx, user uuid.UUID, addresses []string, at time.Time) error

// LeaveFor is Leave, written down by somebody who looks after ioGrid because the person has asked for it. by is nil when
// the person does it alone. Either way the register of the requests has it (requests.go).
//
// What somebody else sets, its owner hears of at every address that they have proven: it may be the account of another
// person, or the letter was not from them.
func (s *Store) LeaveFor(ctx context.Context, user uuid.UUID, by *uuid.UUID, after time.Duration, givesUp int64, tell Tell) (l *Leaving, err error) {
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := holdUser(ctx, tx, user); err != nil {
			return err
		}
		if err := alone(ctx, tx, user); err != nil {
			return err
		}
		before, err := leavingOf(ctx, tx, user)
		if err != nil {
			return err
		}
		if before == nil {
			if err := noteSet(ctx, tx, user, by); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO leavings (user_id, ends_at, next_at, gives_up)
			VALUES ($1, now() + $2::interval, now() + $2::interval, $3)
			ON CONFLICT (user_id) DO UPDATE SET gives_up = EXCLUDED.gives_up, held = '',
			       next_at = greatest(leavings.ends_at, now())
			 WHERE leavings.begun_at IS NULL`, user, after, givesUp); err != nil {
			return err
		}
		if l, err = leavingOf(ctx, tx, user); err != nil || before != nil || by == nil {
			return err
		}
		addresses, err := provenBy(ctx, tx, user)
		if err != nil {
			return err
		}
		return tell(ctx, tx, user, addresses, l.EndsAt)
	})
	return l, err
}

// Keep takes it back. It is no error when nobody has asked for it.
func (s *Store) Keep(ctx context.Context, user uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		switch err := takeBack(ctx, tx, user); {
		case errors.Is(err, ErrNotSet):
			return nil
		case err != nil:
			return err
		}
		return endOpen(ctx, tx, user, Withdrawn, WantsErase)
	})
}

// KeepFor takes back what somebody who looks after ioGrid has set: it was the wrong account, or its owner has written
// that they want to stay. The request itself is open again, for whoever ends it says why. What the person has set alone
// on the website only they take back.
func (s *Store) KeepFor(ctx context.Context, request, by uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var user uuid.UUID
		err := tx.QueryRow(ctx, `SELECT user_id FROM data_requests WHERE id = $1`, request).Scan(&user)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := takeBack(ctx, tx, user); err != nil {
			return err
		}
		// Now that nobody else can end it: it has to be the one of this request, and not of a newer one.
		if _, wants, err := holdRequest(ctx, tx, request); err != nil {
			return err
		} else if wants != WantsErase {
			return ErrNotSet
		}
		var ours bool
		if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT by IS NOT NULL FROM data_request_steps WHERE request_id = $1 AND what = $2 ORDER BY id DESC LIMIT 1), false)`, request, stepSet).Scan(&ours); err != nil {
			return err
		}
		if !ours {
			return ErrTheirOwn
		}
		return addStep(ctx, tx, request, &by, stepKept, "")
	})
}

// takeBack ends the leaving itself, and the mails about it that have not left yet (mails.Leaves). ErrNotSet: there is none.
func takeBack(ctx context.Context, tx pgx.Tx, user uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM leavings WHERE user_id = $1 AND begun_at IS NULL`, user)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		_, err := tx.Exec(ctx, `DELETE FROM mails WHERE user_id = $1 AND kind = 'leaves' AND state = 'waiting' AND handed_at IS NULL`, user)
		return err
	}
	l, err := leavingOf(ctx, tx, user)
	switch {
	case err != nil:
		return err
	case l != nil:
		return ErrBegun
	}
	return ErrNotSet
}

// holdUser holds the row of a person who is still here, so that what asks, begins and joins for the
// same person comes one after the other.
func holdUser(ctx context.Context, tx pgx.Tx, user uuid.UUID) error {
	err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id = $1 AND deleted_at IS NULL FOR NO KEY UPDATE`, user).Scan(&user)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// holdOwn holds the teams of all workspaces of the person, as holdTeam.
func holdOwn(ctx context.Context, tx pgx.Tx, user uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT id FROM workspaces WHERE owner_user_id = $1 AND deleted_at IS NULL ORDER BY id FOR NO KEY UPDATE`, user)
	return err
}

// alone looks whether anybody else is in a workspace of the person.
func alone(ctx context.Context, tx pgx.Tx, user uuid.UUID) error {
	own, err := ownWorkspaces(ctx, tx, user)
	if err != nil {
		return err
	}
	for _, w := range own {
		if w.Others > 0 {
			return ErrOthersInTeam
		}
	}
	return nil
}

// TakeDue hands out one leaving whose time has come, to one caller alone for this long, or nil.
// Whoever dies over it, or fails, leaves it to the next one after that time.
func (s *Store) TakeDue(ctx context.Context, lease time.Duration) (*Due, error) {
	d := &Due{}
	err := s.Pool.QueryRow(ctx, `
		UPDATE leavings SET next_at = now() + $1::interval WHERE user_id = (
			SELECT user_id FROM leavings WHERE next_at <= now() ORDER BY next_at, user_id LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING user_id, gives_up, begun_at IS NOT NULL, erased_at IS NOT NULL`, lease).
		Scan(&d.UserID, &d.GivesUp, &d.Begun, &d.Erased)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if d.Workspaces, err = ownWorkspaces(ctx, s.Pool, d.UserID); err != nil {
		return nil, err
	}
	d.Mails, err = provenBy(ctx, s.Pool, d.UserID)
	return d, err
}

// Hold writes down what stands in the way, one word that the page explains, and looks again later.
func (s *Store) Hold(ctx context.Context, user uuid.UUID, why string, again time.Duration) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE leavings SET held = $2, next_at = now() + $3::interval WHERE user_id = $1 AND begun_at IS NULL`, user, why, again)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// Begin is the point from which it cannot be taken back. Nobody signs in as this person any more,
// the workspaces are closed and every membership ends, so nothing new begins for them anywhere.
// With the same address somebody can sign in at once: that is a new account.
func (s *Store) Begin(ctx context.Context, user uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if l, err := leavingOf(ctx, tx, user); err != nil || l != nil && l.Begun {
			return err
		}
		if err := holdUser(ctx, tx, user); err != nil {
			return err
		}
		if err := holdOwn(ctx, tx, user); err != nil {
			return err
		}
		// Before the look at who is there: whoever has just come with one is seen by it.
		if err := endInvitations(ctx, tx, `(w.invited_by = $1 OR w.workspace_id IN (SELECT id FROM workspaces WHERE owner_user_id = $1))`, user); err != nil {
			return err
		}
		if err := alone(ctx, tx, user); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE leavings SET begun_at = now(), held = '' WHERE user_id = $1 AND begun_at IS NULL AND ends_at <= now()`, user)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound // kept a moment ago
		}
		if id, err := openRequest(ctx, tx, user, WantsErase); err != nil {
			return err
		} else if id != uuid.Nil {
			if err := addStep(ctx, tx, id, nil, stepBegun, ""); err != nil {
				return err
			}
		}
		return steps(ctx, tx, beginning, user)
	})
}

type step struct{ what, sql string }

func steps(ctx context.Context, tx pgx.Tx, all []step, user uuid.UUID) error {
	for _, step := range all {
		if _, err := tx.Exec(ctx, step.sql, user); err != nil {
			return fmt.Errorf("%s: %w", step.what, err)
		}
	}
	return nil
}

var beginning = []step{
	{"sessions", `UPDATE sessions SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`},
	{"memberships", `DELETE FROM workspace_members WHERE user_id = $1`},
	{"workspaces", `UPDATE workspaces SET deleted_at = COALESCE(deleted_at, now()), updated_at = now() WHERE owner_user_id = $1`},
	{"user", `UPDATE users SET deleted_at = COALESCE(deleted_at, now()), updated_at = now() WHERE id = $1`},
}

// addresses are those that the person $1 has proven. What lies here for any other one belongs to
// whoever has that mailbox.
const addresses = `(SELECT email FROM identifiers WHERE user_id = $1 AND verified AND email IS NOT NULL)`

// noteGone writes down, for the website, which addresses are given up with these identifiers.
func noteGone(which string) string {
	return `INSERT INTO gone_addresses (sha256)
		SELECT DISTINCT sha256(convert_to(lower(email::text), 'UTF8')) FROM identifiers WHERE verified AND email <> '' AND ` + which + `
		ON CONFLICT (sha256) DO UPDATE SET gone_at = now()`
}

// erasing takes everything about the user $1 out of this database, in this order. The row in users
// stays with the id alone: records of payments elsewhere name it, and it must never be somebody
// else's. TestNothingStays finds a table that is missing here by itself.
var erasing = []step{
	{"their addresses, for the website", noteGone(`user_id = $1`)},
	{"invitations to and from them", `DELETE FROM workspace_invites WHERE invited_by = $1 OR invitee_email IN ` + addresses + `
		OR workspace_id IN (SELECT id FROM workspaces WHERE owner_user_id = $1)`},
	{"links to their addresses", `DELETE FROM magic_link_tokens WHERE user_id = $1 OR email IN ` + addresses},
	{"codes", `DELETE FROM sign_in_codes WHERE address::citext IN ` + addresses + ` OR mailbox::citext IN ` + addresses},
	{"wishes", `DELETE FROM wishes WHERE address::citext IN ` + addresses},
	{"the list of the invited", `DELETE FROM invited_addresses WHERE address::citext IN ` + addresses},
	{"mails to them", `DELETE FROM mails WHERE user_id = $1 OR address::citext IN ` + addresses},
	{"when they have asked somebody in", `DELETE FROM asked_in WHERE owner_user_id = $1`},
	{"memberships", `DELETE FROM workspace_members WHERE user_id = $1`},
	// Its name is often the name of its owner.
	{"workspaces", `
		UPDATE workspaces
		   SET name = 'Deleted workspace', billing_customer_id_stripe = '', updated_at = now(), deleted_at = COALESCE(deleted_at, now())
		 WHERE owner_user_id = $1`},
	{"sessions", `DELETE FROM sessions WHERE user_id = $1`},
	{"wallets", `DELETE FROM customer_wallet_bindings WHERE user_id = $1`},
	{"merges", `DELETE FROM merge_audit WHERE primary_user_id = $1 OR merged_user_id = $1`},
	{"accounts that they have removed", `DELETE FROM removed_sign_ins WHERE user_id = $1`},
	// The register of the requests stays, with the number of the account alone.
	{"words about their requests", `UPDATE data_request_steps SET note = '' WHERE request_id IN (SELECT id FROM data_requests WHERE user_id = $1)`},
	// A report of misuse stays, without who told us. What we wrote when we stopped somebody can name the person too.
	{"what they have told us", `
		WITH theirs AS (UPDATE misuse_reports SET mail = '', says = '' WHERE mail::citext IN ` + addresses + ` RETURNING id)
		UPDATE misuse_steps SET note = '' WHERE note <> '' AND (report_id IN (SELECT id FROM theirs)
			OR workspace_id IN (SELECT id FROM workspaces WHERE owner_user_id = $1))`},
	{"ways to sign in", `DELETE FROM identifiers WHERE user_id = $1`},
	{"user", `
		UPDATE users
		   SET primary_email = 'deleted-' || id || '@deleted.invalid', display_name = '', picture_url = '',
		       roles = ARRAY[]::TEXT[], last_login_at = NULL, preferred_landing_role = NULL,
		       apple_sub_hash = NULL, notification_prefs = NULL,
		       updated_at = now(), deleted_at = COALESCE(deleted_at, now())
		 WHERE id = $1`},
	{"request", `UPDATE leavings SET erased_at = now() WHERE user_id = $1`},
}

// Erase is the deed itself, once everything elsewhere has ended. It can be done again.
//
// ErrKeysLeft: a key that the person has made still opens the balance of a workspace. This row is all
// that names the key and its maker, so it does not go before the key.
func (s *Store) Erase(ctx context.Context, user uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var begun bool
		err := tx.QueryRow(ctx, `SELECT begun_at IS NOT NULL FROM leavings WHERE user_id = $1 FOR UPDATE`, user).Scan(&begun)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !begun {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var keys bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM key_makers k JOIN workspaces w ON w.id = k.workspace_id
			WHERE k.user_id = $1 OR w.owner_user_id = $1)`, user).Scan(&keys); err != nil {
			return err
		}
		if keys {
			return ErrKeysLeft
		}
		return steps(ctx, tx, erasing, user)
	})
}

// Gone forgets the leaving itself, after the last look at the other services.
func (s *Store) Gone(ctx context.Context, user uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM leavings WHERE user_id = $1 AND erased_at IS NOT NULL`, user)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return endOpen(ctx, tx, user, Erased, WantsErase, WantsSee)
	})
}

// Unknown says which of these addresses somebody has given up here in the last 30 days, and nobody has
// proven since who has an account. The website asks for those that it keeps itself, and forgets them.
// An address that was never here is not among them: see gone_addresses.
func (s *Store) Unknown(ctx context.Context, list []string) ([]string, error) {
	letters, ascii := make([]string, len(list)), make([]string, len(list))
	for i, a := range list {
		letters[i], ascii[i] = mail.Forms(a)
	}
	if _, err := s.Pool.Exec(ctx, `DELETE FROM gone_addresses WHERE gone_at < now() - interval '30 days'`); err != nil {
		return nil, err
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT a.typed FROM unnest($1::text[], $2::text[], $3::text[]) a (typed, letters, ascii)
		 WHERE EXISTS (
			SELECT 1 FROM gone_addresses
			 WHERE sha256 IN (sha256(convert_to(lower(a.letters), 'UTF8')), sha256(convert_to(lower(a.ascii), 'UTF8'))))
		   AND NOT EXISTS (
			SELECT 1 FROM identifiers i JOIN users u ON u.id = i.user_id
			 WHERE i.email IN (a.letters::citext, a.ascii::citext) AND i.verified AND u.deleted_at IS NULL)`, list, letters, ascii)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
