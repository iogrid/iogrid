package phones

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/shared/news"
)

const (
	// lowAt is how many minutes are left for the phones that are open when their person gets a mail.
	lowAt = 4
	// keptFor is what the website promises for a phone whose data nobody pays for: at least that.
	keptFor = 30 * 24 * time.Hour
)

// TellNews tells identity-svc of what people get a mail about, until ctx ends: their GRID last for a
// few minutes more, their GRID are used up while a phone keeps something, and a phone begins for which no Mac was connected (package news).
func (s *Service) TellNews(ctx context.Context, identityURL, serviceToken string) {
	news.New(identityURL, serviceToken, s.log, s.low, s.unpaidNews, s.begins).Run(ctx)
}

// low are the workspaces whose open phones pause in a few minutes. Phones of a link alone are not
// meant: whoever has made it does not look at them.
func (s *Service) low(ctx context.Context) ([]news.Event, error) {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT b.workspace_id FROM build_gateway_builds b
		WHERE b.status = $1 AND EXISTS (SELECT FROM build_gateway_phones p WHERE p.workspace_id = b.workspace_id AND p.deleted_at IS NULL)
		ORDER BY 1`, string(builds.StatusRunning))
	if err != nil {
		return nil, fmt.Errorf("look for open phones: %w", err)
	}
	all, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("look for open phones: %w", err)
	}
	var events []news.Event
	var failed error
	for _, id := range all {
		workspace, err := uuid.Parse(id)
		if err != nil {
			continue // nobody owns it, as in a test
		}
		b, err := s.builds.Balance(ctx, id)
		if err != nil {
			failed = err // the others are told all the same
			continue
		}
		left := b.Lasts()
		if left < 1 || left > lowAt {
			continue
		}
		var first string
		for _, open := range b.Open {
			if !open.Free && !open.Ended && open.PhoneID != "" {
				first = open.BuildID
				break
			}
		}
		if first == "" {
			continue
		}
		now := time.Now()
		events = append(events, news.Event{
			Kind: news.Low, Name: first + " " + now.UTC().Format(time.DateOnly), About: id, Workspace: workspace, At: now, Facts: news.Facts{Minutes: left},
		})
	}
	return events, failed
}

// begins are the phones for which a Mac is there again, and whose people have asked to hear that.
func (s *Service) begins(ctx context.Context) ([]news.Event, error) {
	all, err := s.demos.ToTell(ctx)
	if err != nil {
		return nil, fmt.Errorf("look for phones that begin: %w", err)
	}
	var events []news.Event
	for _, b := range all {
		if user, err := uuid.Parse(b.Person); err == nil {
			// Its Mac can be gone before anybody was told. Then it begins once more, and that is another event.
			events = append(events, news.Event{Kind: news.Opens, Name: fmt.Sprintf("%s %d", b.Demo, b.At.UnixMilli()), About: b.Demo, User: user, At: b.At})
		}
	}
	return events, nil
}

// unpaidNews are the workspaces whose GRID did not suffice for what their phones keep, since the last
// day. All phones of one workspace are one event.
func (s *Service) unpaidNews(ctx context.Context) ([]news.Event, error) {
	rows, err := s.pool.Query(ctx, `SELECT workspace_id, min(unpaid_since)
		FROM build_gateway_phones WHERE deleted_at IS NULL AND unpaid_since > now() - interval '24 hours'
		GROUP BY workspace_id ORDER BY workspace_id`)
	if err != nil {
		return nil, fmt.Errorf("look for phones that nobody pays for: %w", err)
	}
	var events []news.Event
	var id string
	var since time.Time
	_, err = pgx.ForEachRow(rows, []any{&id, &since}, func() error {
		if workspace, err := uuid.Parse(id); err == nil {
			events = append(events, news.Event{
				Kind: news.Kept, Name: fmt.Sprintf("%s %d", id, since.Unix()), About: id, Workspace: workspace, At: since,
				Facts: news.Facts{Day: since.Add(keptFor).UTC().Format(time.DateOnly)},
			})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("look for phones that nobody pays for: %w", err)
	}
	return events, nil
}
