package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ExitReasonStopped ends the sessions of a customer whose VPN an administrator stops.
const ExitReasonStopped = "customer_stopped"

// Stop says that the VPN of a customer is stopped, and why.
type Stop struct {
	Reason string    `json:"reason"`
	At     time.Time `json:"stopped_at"`
}

// KeptStop is a stop as the administrators read it, also one that has ended.
type KeptStop struct {
	Stop
	By      uuid.UUID  `json:"stopped_by"`
	Ended   *time.Time `json:"ended_at,omitempty"`
	EndedBy *uuid.UUID `json:"ended_by,omitempty"`
}

// Stops are the customers whose VPN is stopped. They stand in the database of the sessions: whoever can make a session
// can also read whether there may be one, so no outage of anything else stops a customer or lets one through.
type Stops struct{ pool *pgxpool.Pool }

func NewStops(pool *pgxpool.Pool) *Stops { return &Stops{pool} }

// Of returns nil for a customer who is not stopped.
func (s *Stops) Of(ctx context.Context, customer uuid.UUID) (*Stop, error) {
	var is Stop
	err := s.pool.QueryRow(ctx, `SELECT reason, stopped_at FROM vpn_stops WHERE customer_id = $1 AND ended_at IS NULL`, customer).Scan(&is.Reason, &is.At)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("whether the VPN of a customer is stopped: %w", err)
	}
	return &is, nil
}

// All are the stops of a customer, the newest first. Only that one can be without an end.
func (s *Stops) All(ctx context.Context, customer uuid.UUID) ([]KeptStop, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT reason, stopped_at, stopped_by, ended_at, ended_by FROM vpn_stops WHERE customer_id = $1 ORDER BY id DESC`, customer)
	if err != nil {
		return nil, fmt.Errorf("the stops of a customer: %w", err)
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (k KeptStop, err error) {
		return k, row.Scan(&k.Reason, &k.At, &k.By, &k.Ended, &k.EndedBy)
	})
	if err != nil {
		return nil, fmt.Errorf("the stops of a customer: %w", err)
	}
	return all, nil
}

// Stop stops the VPN of a customer and ends every session of theirs. A second one ends the first and gives the new
// reason. before says whether it was stopped already.
//
// A session that is being made at this moment can come after it: no computer lets that one in, see notStopped.
func (s *Stops) Stop(ctx context.Context, customer, by uuid.UUID, reason string) (before bool, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if before, err = endStop(ctx, tx, customer, by); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO vpn_stops (customer_id, reason, stopped_by) VALUES ($1, $2, $3)`, customer, reason, by); err != nil {
			return err
		}
		return endOpen(ctx, tx, customer)
	})
	if err != nil {
		return false, fmt.Errorf("stop the VPN of a customer: %w", err)
	}
	return before, nil
}

// Lift lets the customer connect again. What came between is ended, or it would come back to life now.
func (s *Stops) Lift(ctx context.Context, customer, by uuid.UUID) (before bool, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if before, err = endStop(ctx, tx, customer, by); err != nil || !before {
			return err
		}
		return endOpen(ctx, tx, customer)
	})
	if err != nil {
		return false, fmt.Errorf("let a customer use the VPN again: %w", err)
	}
	return before, nil
}

// endStop ends the stop of a customer and says whether there was one. Two administrators do it one after the other.
func endStop(ctx context.Context, tx pgx.Tx, customer, by uuid.UUID) (bool, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('vpn_stops ' || $1::text, 0))`, customer); err != nil {
		return false, err
	}
	ended, err := tx.Exec(ctx, `UPDATE vpn_stops SET ended_at = now(), ended_by = $2 WHERE customer_id = $1 AND ended_at IS NULL`, customer, by)
	return ended.RowsAffected() > 0, err
}

func endOpen(ctx context.Context, tx pgx.Tx, customer uuid.UUID) error {
	_, err := tx.Exec(ctx, `
		UPDATE vpn_sessions SET terminated_at = NOW(), exit_reason = $2, state = 'TERMINATING', last_activity_at = NOW()
		WHERE customer_id = $1 AND terminated_at IS NULL`, customer, ExitReasonStopped)
	return err
}

// notStopped keeps the sessions of a stopped customer from the computers. A computer asks once a minute for all that it
// carries and ends what is not in the answer.
const notStopped = ` AND NOT EXISTS (SELECT 1 FROM vpn_stops WHERE vpn_stops.customer_id = vpn_sessions.customer_id AND vpn_stops.ended_at IS NULL)`
