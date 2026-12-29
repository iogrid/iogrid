package store

import (
	"context"
	"log/slog"
	"time"
)

// CandidatesEvery is how often CleanCandidates looks.
const CandidatesEvery = 10 * time.Minute

// CleanCandidates deletes the expired network addresses of computers, at the
// start and then at every interval, until ctx ends. A computer that reports
// replaces its own addresses; this is for those that report no more, for
// example because they were taken out. A round that fails is written down and
// made up for by the next one. Several copies of the service may do it at once.
func CleanCandidates(ctx context.Context, st Store, every time.Duration, logger *slog.Logger) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		if err := st.CleanupExpiredCandidates(ctx); err != nil && ctx.Err() == nil {
			logger.Warn("expired network addresses were not deleted, the next round tries again",
				slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
