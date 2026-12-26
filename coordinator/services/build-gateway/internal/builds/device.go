package builds

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"strings"
)

// SourceDevice is Job.Source of an app that nobody built here: a person has sent it from his own device to open
// it on a phone in the browser. It is kept as a build that has succeeded and returned this one file, so whatever
// opens, keeps, counts and deletes the results of builds does the same with it. No list of builds has it.
const SourceDevice = "device"

// Sent is such an app on its way in.
type Sent struct {
	// ID is that of the build which it becomes. The same one again gives the build that is there.
	ID, WorkspaceID, UserID string
	Platform                string
	Name                    string // of the file, see ResultName
	// Size is what it has, and Limit what it may have.
	Size, Limit int64
	Body        io.Reader
	// Look says what is wrong with the app, once the archive itself was checked. A file that is refused is deleted.
	Look func(ctx context.Context, f io.ReadSeeker, size int64) error
}

// TakeApp stores an app from a person's device after the same checks as a result of a build.
func (s *Service) TakeApp(ctx context.Context, a Sent) (*Build, error) {
	if before, err := s.store.Get(ctx, a.WorkspaceID, a.ID); !errors.Is(err, ErrNotFound) {
		return before, err // the answer was lost
	}
	if s.storage == nil {
		return nil, ErrNoObjectStore
	}
	if a.Name != ResultName(a.Name) {
		return nil, &ErrValidation{Field: "name", Message: "1 to 128 characters from A-Z a-z 0-9 . _ + -, not beginning with a dot"}
	}
	key := objectPrefix(a.ID) + asResult.folder + randomHexID() + "/" + a.Name
	f := incoming{
		key: key, place: PlaceDevice + a.Name, contentType: "application/zip", buildID: a.ID, workspaceID: a.WorkspaceID,
		size: a.Size, limit: min(a.Limit, s.limits.Result), what: "an app", body: a.Body, sumOf: new(string),
		check: func(ctx context.Context, key string) error {
			if err := s.checkArchive(ctx, key); err != nil {
				return err
			}
			f, size, err := s.storage.Open(ctx, key)
			if err != nil {
				return s.away(key, err)
			}
			defer func() { _ = f.Close() }()
			return a.Look(ctx, f, size)
		},
	}
	// No build names the file until it is here. begin keeps others from taking it for a left one.
	defer s.begin(key)()
	size, err := s.upload(ctx, &s.fromDevices, f)
	if err != nil {
		return nil, err
	}
	ctx = context.WithoutCancel(ctx)
	now := s.now()
	b := &Build{
		ID: a.ID, WorkspaceID: a.WorkspaceID, SubmittedByUserID: a.UserID, Status: StatusSucceeded, SubmittedAt: now, FinishedAt: &now,
		Job: Job{Platform: a.Platform, Source: SourceDevice, Artifacts: []Artifact{{
			Name: a.Name, SizeBytes: size, Key: key, ContentType: f.contentType, SHA256: *f.sumOf, UploadedAt: now, BuildID: a.ID,
		}}},
	}
	if err := s.store.Create(ctx, b, math.MaxInt); err != nil { // it is not under way, so it counts for no limit
		s.remove(ctx, key)
		if before, again := s.store.Get(ctx, a.WorkspaceID, a.ID); again == nil {
			return before, nil // sent twice at the same time
		}
		return nil, err
	}
	s.logger.InfoContext(ctx, "an app from a device", slog.String("build_id", a.ID), slog.String("platform", a.Platform), slog.Int64("bytes", size))
	return b, nil
}

// Room says whether an app of so many bytes from a device can be kept for a workspace.
func (s *Service) Room(ctx context.Context, workspaceID string, bytes int64) error {
	if s.storage == nil {
		return ErrNoObjectStore
	}
	u, err := s.store.Usage(ctx, workspaceID)
	if err != nil {
		return err
	}
	u.Add(StoredFile{Place: PlaceDevice, Bytes: bytes})
	return s.roomForApp(u)
}

// ResultName makes the name of a file on somebody's device one that a result can have.
func ResultName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 0x80 && resultName.MatchString("a"+string(r)) {
			return r
		}
		return '-'
	}, name)
	name = strings.TrimLeft(name, ".")
	if long := len(name) - 128; long > 0 {
		name = name[long:] // the end says what it is
	}
	return strings.TrimLeft(name, ".")
}
