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

// Stop says that the VPN of a customer is stopped, and why. The customer reads the reason.
type Stop struct {
	Reason string    `json:"reason"`
	At     time.Time `json:"stopped_at"`
}

// Stops are the customers whose VPN is stopped. They stand in the database of the sessions: whoever can make a session
// can also read whether there may be one, so no outage of anything else stops a customer or lets one through.
type Stops struct{ pool *pgxpool.Pool }

func NewStops(pool *pgxpool.Pool) *Stops { return &Stops{pool} }

// Of returns nil for a customer who is not stopped.
func (s *Stops) Of(ctx context.Context, customer uuid.UUID) (*Stop, error) {
	var is Stop
	err := s.pool.QueryRow(ctx, `SELECT reason, stopped_at FROM vpn_stops WHERE customer_id = $1`, customer).Scan(&is.Reason, &is.At)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("whether the VPN of a customer is stopped: %w", err)
	}
	return &is, nil
}

// Stop stops the VPN of a customer and ends every session of theirs. A second one gives the new reason. before says
// whether it was stopped already.
//
// A session that is being made at this moment can come after it: no computer lets that one in, see notStopped.
func (s *Stops) Stop(ctx context.Context, customer uuid.UUID, reason string) (before bool, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// xmax is 0 in a row that is new.
		if err := tx.QueryRow(ctx, `
			INSERT INTO vpn_stops AS s (customer_id, reason) VALUES ($1, $2)
			ON CONFLICT (customer_id) DO UPDATE SET reason = EXCLUDED.reason
			RETURNING s.xmax <> 0`, customer, reason).Scan(&before); err != nil {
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
func (s *Stops) Lift(ctx context.Context, customer uuid.UUID) (before bool, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		gone, err := tx.Exec(ctx, `DELETE FROM vpn_stops WHERE customer_id = $1`, customer)
		if before = gone.RowsAffected() > 0; err != nil || !before {
			return err
		}
		return endOpen(ctx, tx, customer)
	})
	if err != nil {
		return false, fmt.Errorf("let a customer use the VPN again: %w", err)
	}
	return before, nil
}

func endOpen(ctx context.Context, tx pgx.Tx, customer uuid.UUID) error {
	_, err := tx.Exec(ctx, `
		UPDATE vpn_sessions SET terminated_at = NOW(), exit_reason = $2, state = 'TERMINATING', last_activity_at = NOW()
		WHERE customer_id = $1 AND terminated_at IS NULL`, customer, ExitReasonStopped)
	return err
}

// notStopped keeps the sessions of a stopped customer from the computers. A computer asks once a minute for all that it
// carries and ends what is not in the answer.
const notStopped = ` AND NOT EXISTS (SELECT 1 FROM vpn_stops WHERE vpn_stops.customer_id = vpn_sessions.customer_id)`
