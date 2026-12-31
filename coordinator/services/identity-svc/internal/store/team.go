package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The team of a workspace: who is asked in, who comes, with which role, and who goes. Everything
// that changes it holds the row of the workspace first, so two changes come one after the other and
// each sees what the one before it did.

// The answers about a team, besides a fault of the database.
var (
	ErrNotMember    = errors.New("identity-svc: not a member of this workspace")
	ErrMayNot       = errors.New("identity-svc: this role may not do that")
	ErrTooManyAsked = errors.New("identity-svc: too many people were asked in lately")
	ErrTeamFull     = errors.New("identity-svc: this team is full")
)

// TeamLimits are how many people a team has, and how many can be asked in.
type TeamLimits struct {
	People int // members and open invitations of one workspace
	AMonth int // invitations in 30 days, in all workspaces of one owner, also those that were taken back
}

// Rank orders the roles: who has a higher one may more. An unknown one may nothing.
func (r Role) Rank() int {
	switch r {
	case RoleOwner:
		return 40
	case RoleAdmin:
		return 30
	case RoleBillingOnly:
		return 20
	case RoleReadOnly:
		return 10
	}
	return -1
}

// changeTeam runs fn alone for this workspace, with the role that by has in it.
func (s *Store) changeTeam(ctx context.Context, workspace, by uuid.UUID, fn func(tx pgx.Tx, role Role) error) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := holdTeam(ctx, tx, workspace); err != nil {
			return err
		}
		m, err := s.GetMembership(ctx, tx, workspace, by)
		if errors.Is(err, ErrNotFound) {
			return ErrNotMember
		}
		if err != nil {
			return err
		}
		return fn(tx, m.Role)
	})
}

func holdTeam(ctx context.Context, tx pgx.Tx, workspace uuid.UUID) error {
	err := tx.QueryRow(ctx, `SELECT id FROM workspaces WHERE id = $1 AND deleted_at IS NULL FOR NO KEY UPDATE`, workspace).Scan(&workspace)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// Asked is an open invitation to a team.
type Asked struct {
	ID        uuid.UUID `json:"id"`
	Address   string    `json:"address"`
	Role      Role      `json:"role"`
	CreatedAt time.Time `json:"asked_at"`
}

// cameByTeam says whether the owner of the workspace s was let into ioGrid by a team alone. Such an owner
// lets nobody in, or ten would bring a hundred, without an end.
const cameByTeam = `(SELECT COALESCE(bool_and(a.by_team), FALSE) FROM invited_addresses a
	JOIN identifiers i ON i.email = a.address::citext AND i.verified WHERE i.user_id = s.owner_user_id)`

// AskIn asks an address into a team, as inv says, once: a second time only changes the role. Whoever has
// no account can sign in with it from now on, also while only invited people can, unless the owner
// came by a team too: then ioGrid itself has to have invited them, and inv.Opens is false.
//
// It says neither whether the address has an account nor whether it is invited. So the answer is the
// same for every address, and whoever only wants to find out has the limit as everybody.
func (s *Store) AskIn(ctx context.Context, inv *WorkspaceInvite, most TeamLimits) error {
	return s.changeTeam(ctx, inv.WorkspaceID, inv.InvitedBy, func(tx pgx.Tx, role Role) error {
		if role.Rank() < RoleAdmin.Rank() || inv.Role.Rank() < 0 || inv.Role.Rank() >= role.Rank() {
			return ErrMayNot
		}
		var there bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM workspace_members m
				JOIN identifiers i ON i.user_id = m.user_id AND i.verified
				JOIN users u ON u.id = m.user_id AND u.deleted_at IS NULL
				WHERE m.workspace_id = $1 AND i.email = $2::text::citext)`, inv.WorkspaceID, inv.InviteeEmail).Scan(&there); err != nil {
			return err
		}
		if there {
			return ErrTaken
		}
		var guest bool
		if err := tx.QueryRow(ctx, `SELECT `+cameByTeam+` FROM workspaces s WHERE s.id = $1`, inv.WorkspaceID).Scan(&guest); err != nil {
			return err
		}
		inv.Opens = !guest
		err := tx.QueryRow(ctx, `
			UPDATE workspace_invites SET role = $3 WHERE workspace_id = $1 AND invitee_email = $2::text::citext AND consumed_at IS NULL
			RETURNING id, created_at`, inv.WorkspaceID, inv.InviteeEmail, string(inv.Role)).Scan(&inv.ID, &inv.CreatedAt)
		if err == nil || !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		// The limit of an owner counts all of their teams, so those wait for each other here.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('asks in ' || owner_user_id::text, 0))
			FROM workspaces WHERE id = $1`, inv.WorkspaceID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM asked_in a USING workspaces s
			WHERE s.id = $1 AND a.owner_user_id = s.owner_user_id AND a.asked_at < now() - interval '30 days'`, inv.WorkspaceID); err != nil {
			return err
		}
		var people, lately int
		if err := tx.QueryRow(ctx, `
			SELECT (SELECT count(*) FROM workspace_members WHERE workspace_id = $1)
			     + (SELECT count(*) FROM workspace_invites WHERE workspace_id = $1 AND consumed_at IS NULL),
			       (SELECT count(*) FROM asked_in a WHERE a.owner_user_id = s.owner_user_id)
			  FROM workspaces s WHERE s.id = $1`, inv.WorkspaceID).Scan(&people, &lately); err != nil {
			return err
		}
		switch {
		case people >= most.People:
			return ErrTeamFull
		case lately >= most.AMonth:
			return ErrTooManyAsked
		}
		return tx.QueryRow(ctx, `
			WITH door AS (INSERT INTO invited_addresses (address, by_team) SELECT $2::text, TRUE WHERE $5 ON CONFLICT DO NOTHING RETURNING 1),
			     counted AS (INSERT INTO asked_in (owner_user_id) SELECT owner_user_id FROM workspaces WHERE id = $1)
			INSERT INTO workspace_invites (workspace_id, invitee_email, role, invited_by, opened_door)
			VALUES ($1, $2::text::citext, $3, $4, EXISTS (SELECT 1 FROM door))
			RETURNING id, created_at`, inv.WorkspaceID, inv.InviteeEmail, string(inv.Role), inv.InvitedBy, inv.Opens).Scan(&inv.ID, &inv.CreatedAt)
	})
}

// ListAsked lists the open invitations of a team, for its owner and admins, and says whether a new one
// lets somebody into ioGrid, see AskIn.
func (s *Store) ListAsked(ctx context.Context, workspace, by uuid.UUID) (out []Asked, opens bool, err error) {
	err = s.changeTeam(ctx, workspace, by, func(tx pgx.Tx, role Role) error {
		if role.Rank() < RoleAdmin.Rank() {
			return ErrMayNot
		}
		if err := tx.QueryRow(ctx, `SELECT NOT `+cameByTeam+` FROM workspaces s WHERE s.id = $1`, workspace).Scan(&opens); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id, invitee_email::text, role, created_at FROM workspace_invites
			WHERE workspace_id = $1 AND consumed_at IS NULL ORDER BY created_at, id`, workspace)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Asked])
		return err
	})
	return out, opens, err
}

// TakeBack ends an open invitation, and with it the right to sign in that it gave.
func (s *Store) TakeBack(ctx context.Context, workspace, by, invitation uuid.UUID) error {
	return s.changeTeam(ctx, workspace, by, func(tx pgx.Tx, role Role) error {
		var asked Role
		err := tx.QueryRow(ctx, `SELECT role FROM workspace_invites WHERE id = $1 AND workspace_id = $2 AND consumed_at IS NULL FOR UPDATE`,
			invitation, workspace).Scan(&asked)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return err
		case role.Rank() < RoleAdmin.Rank() || asked.Rank() >= role.Rank():
			return ErrMayNot
		}
		return endInvitations(ctx, tx, `w.id = $1`, invitation)
	})
}

// endInvitations deletes the open invitations w for which where holds. An address that only they
// have put on the list of the invited goes off it, unless another team that lets people in has asked it
// too, or ioGrid has invited it meanwhile.
func endInvitations(ctx context.Context, tx pgx.Tx, where string, args ...any) error {
	rows, err := tx.Query(ctx, `DELETE FROM workspace_invites w WHERE w.consumed_at IS NULL AND `+where+` RETURNING w.invitee_email::text, w.opened_door`, args...)
	if err != nil {
		return err
	}
	type ended struct {
		Address string
		Door    bool
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ended])
	if err != nil {
		return err
	}
	for _, e := range all {
		if !e.Door {
			continue
		}
		tag, err := tx.Exec(ctx, `UPDATE workspace_invites SET opened_door = TRUE
			WHERE id = (SELECT o.id FROM workspace_invites o JOIN workspaces s ON s.id = o.workspace_id
			             WHERE o.invitee_email = $1::text::citext AND o.consumed_at IS NULL AND NOT `+cameByTeam+`
			             ORDER BY o.created_at, o.id LIMIT 1)`, e.Address)
		if err == nil && tag.RowsAffected() == 0 {
			_, err = tx.Exec(ctx, `DELETE FROM invited_addresses WHERE address = $1 AND by_team`, e.Address)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Invitation is what a person is told who was asked into a team.
type Invitation struct {
	ID        uuid.UUID `json:"id"`
	Workspace string    `json:"workspace"`
	Role      Role      `json:"role"`
	From      string    `json:"from"` // the address of who asks
	CreatedAt time.Time `json:"asked_at"`
}

// toUser are the open invitations w to the addresses that the user $1 has proven.
const toUser = `w.consumed_at IS NULL AND w.invitee_email IN (SELECT email FROM identifiers WHERE user_id = $1 AND verified)`

// InvitationsTo lists the teams that a person was asked into and has not answered.
func (s *Store) InvitationsTo(ctx context.Context, user uuid.UUID) ([]Invitation, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT w.id, s.name, w.role, u.primary_email::text, w.created_at
		  FROM workspace_invites w
		  JOIN workspaces s ON s.id = w.workspace_id AND s.deleted_at IS NULL
		  JOIN users u ON u.id = w.invited_by
		 WHERE `+toUser+` ORDER BY w.created_at, w.id`, user)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Invitation])
}

// Answer makes the person a member of the team that has asked, or with yes false ends the
// invitation. Who says no can still sign in: the door that the invitation opened stays open.
func (s *Store) Answer(ctx context.Context, user, invitation uuid.UUID, yes bool) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var workspace uuid.UUID
		err := tx.QueryRow(ctx, `SELECT w.workspace_id FROM workspace_invites w WHERE w.id = $2 AND `+toUser, user, invitation).Scan(&workspace)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := holdTeam(ctx, tx, workspace); err != nil {
			return err
		}
		var role string
		err = tx.QueryRow(ctx, `UPDATE workspace_invites w SET consumed_at = now() WHERE w.id = $2 AND `+toUser+` RETURNING w.role`, user, invitation).Scan(&role)
		if errors.Is(err, pgx.ErrNoRows) { // taken back a moment ago
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		// Whoever has come in stays in, also when the team that asked first takes its own invitation back.
		if _, err := tx.Exec(ctx, `UPDATE workspace_invites w SET opened_door = FALSE WHERE w.opened_door AND `+toUser+`
			AND (SELECT NOT `+cameByTeam+` FROM workspaces s WHERE s.id = $2)`, user, workspace); err != nil || !yes {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role)
			SELECT $1, id, $3 FROM users WHERE id = $2 AND deleted_at IS NULL ON CONFLICT DO NOTHING`, workspace, user, role)
		return err
	})
}

// SetRole gives a member another role. Only somebody with a higher role than the member has and
// than the member gets may do that: nobody raises himself, and an admin makes no admins.
func (s *Store) SetRole(ctx context.Context, workspace, by, member uuid.UUID, to Role) (m *WorkspaceMember, err error) {
	err = s.changeTeam(ctx, workspace, by, func(tx pgx.Tx, role Role) error {
		if m, err = s.GetMembership(ctx, tx, workspace, member); err != nil {
			return err
		}
		if m.Role == RoleOwner && by == member {
			return ErrOnlyOwner
		}
		if role.Rank() < RoleAdmin.Rank() || m.Role.Rank() >= role.Rank() || to.Rank() < 0 || to.Rank() >= role.Rank() {
			return ErrMayNot
		}
		m, err = s.UpdateMemberRole(ctx, tx, workspace, member, to)
		return err
	})
	return m, err
}

// TakeOut ends a membership: somebody leaves, or somebody with a higher role takes them out. They stay
// signed in, for what is theirs: every call about a workspace asks for the membership, so this one is
// closed to them from the next call on. What they have asked others into stays with the team, but for
// the invitations that nobody has answered.
func (s *Store) TakeOut(ctx context.Context, workspace, by, member uuid.UUID) error {
	return s.changeTeam(ctx, workspace, by, func(tx pgx.Tx, role Role) error {
		m, err := s.GetMembership(ctx, tx, workspace, member)
		if err != nil {
			return err
		}
		if by != member && (role.Rank() < RoleAdmin.Rank() || m.Role.Rank() >= role.Rank()) {
			return ErrMayNot
		}
		if err := s.RemoveMember(ctx, tx, workspace, member); err != nil {
			return err
		}
		return endInvitations(ctx, tx, `w.workspace_id = $1 AND w.invited_by = $2`, workspace, member)
	})
}
