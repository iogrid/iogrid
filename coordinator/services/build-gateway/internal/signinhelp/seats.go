package signinhelp

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

const lookEvery = 5 * time.Minute

// Keep forgets each seat after seatStays, and raises an alarm when a day has taken all the new ones that it may. It looks
// now and every five minutes, until ctx ends.
func (s *Store) Keep(ctx context.Context, log *slog.Logger, newInADay int, raise func(ctx context.Context, kind, reference, text string) error) {
	tick := time.NewTicker(lookEvery)
	defer tick.Stop()
	for {
		if err := s.look(ctx, newInADay, raise); err != nil && ctx.Err() == nil {
			log.Error("the seats of the passes for a Mac are not looked after, or nobody hears that a day is full", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// look does the same on every pod: billing-svc takes the same kind and reference once, so a day has one alarm. Without
// a number, newInADay is 0, no pass is taken, so there is nothing to say.
func (s *Store) look(ctx context.Context, newInADay int, raise func(ctx context.Context, kind, reference, text string) error) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := s.pool.Exec(ctx, `DELETE FROM sign_in_help_seats WHERE came_at <= now() - $1::interval`, seatStays); err != nil {
		return err
	}
	var came int
	if err := s.pool.QueryRow(ctx, "SELECT "+newSeats).Scan(&came); err != nil {
		return err
	}
	if newInADay == 0 || came < newInADay {
		return nil
	}
	return raise(ctx, "mac_passes_day_full", time.Now().UTC().Format(time.DateOnly), fmt.Sprintf(
		"In the last 24 hours %d iPhones that ioGrid did not know came with a pass for a Mac, and a day takes %d. "+
			"Until the first of them is a day old, every new one hears that no Mac is free. Who had a Mac before keeps it. "+
			"One person alone can bring this about. What to do: docs/operator/passes-for-a-mac.md.", came, newInADay))
}
