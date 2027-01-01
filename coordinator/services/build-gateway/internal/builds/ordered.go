package builds

import (
	"context"
	"io"
	"path"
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
		out = append(out, orderedOf(v))
	}
	return out, nil
}

func orderedOf(v *View) Ordered {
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
	return o
}

// OneOrdered is an Ordered with what the page of this one build shows beside it.
type OneOrdered struct {
	Ordered
	// Shown are the films and pictures that it has brought back, also when it has failed: those of its tests, mostly.
	// They are here until ShownUntil, if that is known.
	Shown      []Shown    `json:"shown"`
	ShownUntil *time.Time `json:"shown_until,omitempty"`
}

// Shown is a file that a browser can show.
type Shown struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	SizeBytes int64  `json:"size_bytes"`
}

// ShownType is what a browser may take a file of a build for, by its name, and empty for everything else. The build has made
// the file, so nothing is in the list that could run on our website.
func ShownType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".mp4":
		return "video/mp4"
	case ".png":
		return "image/png"
	}
	return ""
}

// OneOrdered is one of Ordered.
func (s *Service) OneOrdered(ctx context.Context, workspaceID, id string) (*OneOrdered, error) {
	b, err := s.oneOrdered(ctx, workspaceID, id)
	if err != nil {
		return nil, err
	}
	v := s.Views(ctx, b)[0]
	o := &OneOrdered{Ordered: orderedOf(v), Shown: []Shown{}}
	files, _ := s.shown(b)
	for _, a := range files {
		if t := ShownType(a.Name); t != "" {
			o.Shown, o.ShownUntil = append(o.Shown, Shown{a.Name, t, a.SizeBytes}), v.ExpiresAt
		}
	}
	return o, nil
}

// OpenShown returns one of Shown.
func (s *Service) OpenShown(ctx context.Context, workspaceID, id, name string) (*Artifact, io.ReadSeekCloser, error) {
	b, err := s.oneOrdered(ctx, workspaceID, id)
	if err != nil {
		return nil, nil, err
	}
	if _, open := s.shown(b); open != nil && ShownType(name) != "" {
		return open(ctx, workspaceID, id, name)
	}
	return nil, nil, ErrNoSuchFile
}

func (s *Service) oneOrdered(ctx context.Context, workspaceID, id string) (*Build, error) {
	b, err := s.store.Get(ctx, workspaceID, id)
	if err == nil && (b.DemoID != "" || b.Source == SourceDevice) {
		err = ErrNotFound
	}
	return b, err
}

// shown returns the files that a build has brought back, and how to open one: a build has results, or those of its failure.
func (s *Service) shown(b *Build) ([]Artifact, func(ctx context.Context, workspaceID, id, name string) (*Artifact, io.ReadSeekCloser, error)) {
	switch {
	case !b.Status.Terminal() || b.Purging || b.PurgedAt != nil:
		return nil, nil
	case b.Status == StatusSucceeded:
		return b.Artifacts, s.OpenResult
	}
	return b.ArtifactsOnFailure, s.OpenOnFailure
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
