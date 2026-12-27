package programs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	logKept = 1 << 20 // the last MiB of a run
	// logLate is how long after the end of a run its computer may still send what is left of its log.
	logLate = 3 * time.Minute
	logLook = 500 * time.Millisecond
)

// TakeLog keeps what a run has written. from is where the text begins in all that the run has written, as its
// computer counts it: a part that comes twice is kept once. nil: it follows what is there.
func (s *Service) TakeLog(ctx context.Context, runID string, from *uint64, text []byte) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var begins, end, got int64
		var ended *time.Time
		err := tx.QueryRow(ctx, `SELECT log_begin, log_end, log_got, ended_at FROM program_runs WHERE id = $1 FOR NO KEY UPDATE`, runID).Scan(&begins, &end, &got, &ended)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if ended != nil && s.now().Sub(*ended) > logLate {
			return ErrOver
		}
		if from != nil && *from < uint64(got) {
			text = text[min(uint64(got)-*from, uint64(len(text))):]
		}
		if len(text) == 0 {
			return nil
		}
		if from != nil && *from > uint64(got) && *from < 1<<62 {
			got = int64(*from) // a part is missing, and will not come
		}
		got += int64(len(text))
		if cut := len(text) - logKept; cut > 0 {
			text, end = text[cut:], end+int64(cut)
		}
		sealed, err := s.sealer.lock(ofLog(runID, end), text)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO program_logs (run_id, begins, text, sealed) VALUES ($1, $2, '', $3)`, runID, end, sealed); err != nil {
			return err
		}
		end += int64(len(text))
		if begins = max(begins, end-logKept); begins > 0 {
			if _, err := tx.Exec(ctx, `DELETE FROM program_logs WHERE run_id = $1 AND `+logEnds+` <= $2`, runID, begins); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE program_runs SET log_begin = $2, log_end = $3, log_got = $4 WHERE id = $1`, runID, begins, end, got)
		return err
	})
	if err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrOver) {
		return fmt.Errorf("programs: store a log: %w", err)
	}
	return err
}

// ofLog is where a part of a log belongs, for the sealer.
func ofLog(runID string, begins int64) string { return fmt.Sprintf("log %s %d", runID, begins) }

// logEnds is where a part ends in all that its run has written.
var logEnds = fmt.Sprintf(`begins + coalesce(octet_length(sealed) - %d, octet_length(text))`, sealedMore)

// Log is a part of what the newest run of a copy has written.
type Log struct {
	RunID string
	Next  int64 // where the next part begins
	Text  []byte
}

// ReadLog returns the log of a copy from this byte on. With wait it waits so long for something new, or until
// the run is over. A run that has written less than from is another one than the caller thinks: it is read
// from its beginning.
func (s *Service) ReadLog(ctx context.Context, workspaceID, id string, copyNumber int, from int64, wait time.Duration) (*Log, error) {
	until := time.Now().Add(wait)
	for {
		var out Log
		var begins int64
		var ended *time.Time
		err := s.pool.QueryRow(ctx, `
SELECT r.id, r.log_begin, r.log_end, r.ended_at FROM program_runs r JOIN programs p ON p.id = r.program_id
 WHERE p.id = $1 AND p.workspace_id = $2 AND r.copy = $3 ORDER BY r.created_at DESC, r.id LIMIT 1`, id, workspaceID, copyNumber).
			Scan(&out.RunID, &begins, &out.Next, &ended)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("programs: read a log: %w", err)
		}
		if from > out.Next {
			from = 0
		}
		if from = max(from, begins); from < out.Next {
			out.Text, err = s.logText(ctx, out.RunID, from, out.Next)
			return &out, err
		}
		if ended != nil || !time.Now().Before(until) {
			return &out, nil
		}
		select {
		case <-ctx.Done():
			return &out, nil
		case <-time.After(logLook):
		}
	}
}

func (s *Service) logText(ctx context.Context, runID string, from, until int64) ([]byte, error) {
	rows, err := s.pool.Query(ctx, `SELECT begins, text, sealed FROM program_logs WHERE run_id = $1 AND `+logEnds+` > $2 AND begins < $3 ORDER BY begins`, runID, from, until)
	if err != nil {
		return nil, fmt.Errorf("programs: read a log: %w", err)
	}
	var (
		all          []byte
		begins       int64
		part, sealed []byte
	)
	_, err = pgx.ForEachRow(rows, []any{&begins, &part, &sealed}, func() (err error) {
		if sealed != nil {
			if part, err = s.sealer.unlock(ofLog(runID, begins), sealed); err != nil {
				return err
			}
		}
		all = append(all, part[max(from-begins, 0):]...)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("programs: read a log: %w", err)
	}
	return all, nil
}
