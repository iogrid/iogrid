package builds

import (
	"context"
	"strings"
	"time"
)

// mostOrdered is how many builds the website shows.
const mostOrdered = 50

// Ordered is a build as each member of its workspace sees it on the website. It has nothing of the order that could hold a
// secret: not the address of the code, not the command, no setting.
type Ordered struct {
	ID       string `json:"id"`
	Platform string `json:"platform"`
	// Name is that of the repository. Empty for code that was sent.
	Name   string `json:"name,omitempty"`
	GitRef string `json:"git_ref,omitempty"`
	Status Status `json:"status"`
	// QueuePosition is 1 for the build that is next.
	QueuePosition int `json:"queue_position,omitempty"`
	// NoneCan and CouldRun are those of View.
	NoneCan     bool       `json:"none_can,omitempty"`
	CouldRun    string     `json:"could_run,omitempty"`
	Failure     Failure    `json:"failure,omitempty"`
	SubmittedAt time.Time  `json:"submitted_at"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	// Results are the names of what it has made and what is still here, until ExpiresAt if that is known.
	Results   []string   `json:"results"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// Ordered lists the newest builds that somebody has ordered: neither the phones that ran, nor what came from a device.
func (s *Service) Ordered(ctx context.Context, workspaceID string) ([]Ordered, error) {
	all, err := s.store.ListOrdered(ctx, workspaceID, mostOrdered)
	if err != nil {
		return nil, err
	}
	out := make([]Ordered, 0, len(all))
	for _, v := range s.Views(ctx, all...) {
		o := Ordered{ID: v.ID, Platform: v.Platform, Name: repository(v.GitURL), GitRef: v.GitRef, Status: v.Status, QueuePosition: v.QueuePosition, NoneCan: v.NoneCan, CouldRun: v.CouldRun,
			Failure: v.Failure, SubmittedAt: v.SubmittedAt, StartedAt: v.StartedAt, FinishedAt: v.FinishedAt, Results: []string{}}
		if v.Status == StatusSucceeded && !v.Purging && v.PurgedAt == nil {
			for _, a := range v.Artifacts {
				o.Results = append(o.Results, a.Name)
			}
			if len(o.Results) > 0 {
				o.ExpiresAt = v.ExpiresAt
			}
		}
		out = append(out, o)
	}
	return out, nil
}

// repository is the last part of the address of a repository, without what may come after it. Whoever has put a password into the
// address has put it before the host.
func repository(address string) string {
	address, _, _ = strings.Cut(address, "?")
	address, _, _ = strings.Cut(address, "#")
	_, address, found := strings.Cut(address, "://")
	if !found {
		return ""
	}
	_, path, _ := strings.Cut(address, "/")
	path = strings.TrimSuffix(strings.TrimRight(path, "/"), ".git")
	return path[strings.LastIndex(path, "/")+1:]
}
