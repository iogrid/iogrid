package builds

import (
	"context"
	"errors"
	"fmt"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// ErrWorkspaceClosed: the owner of the workspace has deleted the account. Nothing begins there.
var ErrWorkspaceClosed = errors.New("this workspace is closed, its owner has deleted the account")

const (
	// closeAtOnce is how many builds CloseWorkspace reads in one go.
	closeAtOnce = 100
	accountGone = "the account was deleted"
	ordererGone = "whoever ordered it has deleted the account" // what the others in the workspace read
)

// Closed says whether the workspace is closed. Every request with an API key asks it, because
// this service gets its keys from its configuration: they outlive the account.
func (s *Service) Closed(ctx context.Context, workspaceID string) (bool, error) {
	return s.store.Closed(ctx, workspaceID)
}

// EndsWith adds something that ends with a workspace beside its builds: its phones, its programs, the
// links that show its apps. It has to be called before the first request. end may be called again after an
// error, and for a workspace that has nothing.
func (s *Service) EndsWith(end func(ctx context.Context, workspaceID string) error) {
	s.ends = append(s.ends, end)
}

// EndsWithPerson is EndsWith for what a person has begun in a workspace that belongs to somebody else.
func (s *Service) EndsWithPerson(end func(ctx context.Context, person string) error) {
	s.personEnds = append(s.personEnds, end)
}

// EndsLast is EndsWith and EndsWithPerson for something that may have to wait for somebody else, and says so with an
// error: everything else, the builds too, has ended by then and does not wait with it.
func (s *Service) EndsLast(workspace, person func(ctx context.Context, id string) error) {
	s.endsLast, s.personEndsLast = workspace, person
}

// EndPerson ends what a person has begun, in whatever workspace, because the account is deleted: the
// links that they have made, the phones that they have open, the builds and programs that they have
// ordered and that are not over yet. The workspace of somebody else would pay for it, and nobody is left who
// ends it. What is over stays as it is, and so does everything of the others. It can be repeated.
//
// The id is written down as used up beside those of the workspaces, before anything ends: a key that is a
// setting, and that names this person, opens nothing from here on.
func (s *Service) EndPerson(ctx context.Context, person string) error {
	if err := s.store.Close(ctx, person); err != nil {
		return err
	}
	for _, end := range s.personEnds {
		if err := end(ctx, person); err != nil {
			return err
		}
	}
	live, err := s.store.ListLiveOf(ctx, person)
	if err != nil {
		return err
	}
	for _, b := range live {
		if _, err := s.Cancel(ctx, b.WorkspaceID, b.ID, ordererGone); err != nil && !errors.Is(err, workloadclient.ErrAlreadyTerminal) {
			return fmt.Errorf("cancel build %s: %w", b.ID, err)
		}
	}
	if s.personEndsLast != nil {
		return s.personEndsLast(ctx, person)
	}
	return nil
}

// CloseWorkspace ends what runs for a workspace whose owner deletes the account, and lets go of
// everything of its builds that people made: Purge deletes their files and logs in its next round, or,
// of a build that still runs, in the first one after its end. What the build cost stays.
//
// From its first step on no build and no link begins in the workspace, so that what is ended after
// it stays ended. That cannot be taken back.
//
// withdraw takes the apps of a build back from the phones that it was sent to. Each build is
// marked last, so whoever calls again after an error goes on where it stopped, and a call for a
// workspace that is closed changes nothing.
func (s *Service) CloseWorkspace(ctx context.Context, workspaceID string, withdraw func(ctx context.Context, buildID string) error) error {
	if err := s.store.Close(ctx, workspaceID); err != nil {
		return err
	}
	// Before the builds: a link that ends lets go of the results of its build.
	for _, end := range s.ends {
		if err := end(ctx, workspaceID); err != nil {
			return err
		}
	}
	for {
		open, err := s.store.ListUnclosed(ctx, workspaceID, closeAtOnce)
		if err != nil {
			return err
		}
		if len(open) == 0 {
			break
		}
		for _, b := range open {
			if err := s.closeBuild(ctx, b, withdraw); err != nil {
				return fmt.Errorf("close build %s: %w", b.ID, err)
			}
		}
	}
	if s.endsLast != nil {
		return s.endsLast(ctx, workspaceID)
	}
	return nil
}

func (s *Service) closeBuild(ctx context.Context, b *Build, withdraw func(ctx context.Context, buildID string) error) error {
	if _, err := s.Cancel(ctx, b.WorkspaceID, b.ID, accountGone); err != nil && !errors.Is(err, workloadclient.ErrAlreadyTerminal) {
		return err
	}
	if withdraw != nil {
		if err := withdraw(ctx, b.ID); err != nil {
			return err
		}
	}
	_, err := s.store.Update(ctx, b.ID, func(curr *Build) error {
		curr.OwnerGone, curr.KeepUntil = true, nil
		if curr.Status.Terminal() {
			curr.forget()
		}
		return nil
	})
	return err
}

// forget empties what the customer wrote into an order that has ended. The numbers of the build,
// its times, its machine and its payment stay.
func (b *Build) forget() {
	b.GitURL, b.GitRef, b.BuildCommand, b.SigningTeamID = "", "", "", ""
	b.EnvVars, b.Webhook, b.ArtifactPaths, b.ArtifactPathsOnFailure = nil, nil, []string{}, nil
	b.Statement, b.Errors = nil, nil // they name the repository and the files
	b.StatusNote, b.ResultsNote = "", accountGone
}
