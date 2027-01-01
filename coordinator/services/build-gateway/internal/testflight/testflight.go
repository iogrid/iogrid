// Package testflight sends a finished, signed app of a customer to TestFlight in the customer's own Apple account
// (docs/adr/0031).
//
// The customer gives a key for the App Store Connect API. It is kept sealed, is opened only here for the upload, and never goes
// to a computer that builds: those belong to other people. An upload is a row in the database. Whichever pod has the lease of
// a row takes it further, and what is at Apple already is never sent a second time.
package testflight

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/shared/publicnet"
)

// Builds is where the finished apps are.
type Builds interface {
	Get(ctx context.Context, workspaceID, id string) (*builds.Build, error)
	OpenResult(ctx context.Context, workspaceID, id, name string) (*builds.Artifact, io.ReadSeekCloser, error)
}

// Problem is a no before anything was sent, in words for the customer.
type Problem struct{ Code, Message string }

func (p *Problem) Error() string { return "testflight: " + p.Code }

// The codes of a Problem.
const (
	NoKey       = "no_apple_key"
	KeyRefused  = "apple_refuses_key"
	KeyChanged  = "apple_key_changed"
	NotFinished = "build_not_finished"
	NoApp       = "no_app"
	SeveralApps = "several_apps"
	NotForStore = "not_for_testflight"
	NotTrusted  = "not_from_trusted_mac"
	TooMany     = "too_many_uploads"
)

// ErrAway: Apple does not answer now, so nobody knows whether a key is good.
var ErrAway = errAway

// The website gives up on this service after 10 seconds, and nobody would know then whether the key is kept.
const checkTakes = 7 * time.Second

// Service is all of it.
type Service struct {
	tables *Tables
	builds Builds
	sealer *sealer
	apple  *appleAPI
	logger *slog.Logger
	now    func() time.Time
	beat   time.Duration // between two signs of life of a worker
	check  time.Duration // how long Apple may take to say whether a key is good

	poke    chan struct{}
	stop    context.CancelFunc
	running sync.WaitGroup
}

// New needs the setting with which customers' secrets are encrypted, of at least 32 characters.
func New(pool *pgxpool.Pool, from Builds, setting string, logger *slog.Logger) (*Service, error) {
	s, err := newSealer(setting)
	if err != nil {
		return nil, err
	}
	return &Service{tables: NewTables(pool), builds: from, sealer: s, apple: newApple(publicnet.Control), logger: logger,
		now: time.Now, beat: beat, check: checkTakes, poke: make(chan struct{}, 1), stop: func() {}}, nil
}

// SetKey asks Apple whether the key is good for anything, and keeps it for the workspace in place of the one before. Uploads
// that still go on with another key end.
func (s *Service) SetKey(ctx context.Context, workspaceID, userID string, k *Key) (*KeyInfo, error) {
	before, err := s.tables.sealedKey(ctx, workspaceID, "")
	if err != nil {
		return nil, err
	}
	soon, cancel := context.WithTimeout(ctx, s.check)
	defer cancel()
	if err := s.apple.check(soon, k); err != nil {
		if soon.Err() != nil && ctx.Err() == nil {
			return nil, ErrAway
		}
		no, ok := errors.AsType[*refused](err)
		if !ok {
			return nil, err
		}
		if reasonOf(no) == agreementMissing {
			return nil, &Problem{KeyRefused, withApple("Apple takes the key only when the newest agreement is accepted. The Account Holder does that in App Store Connect, under Business. Then give the key here again.", no.said)}
		}
		return nil, &Problem{KeyRefused, withApple("Apple does not take this key. Look whether the key ID and the issuer ID are those of this key, whether it is a team key or an individual one, and whether somebody has revoked it.", no.said)}
	}
	sealed, err := s.sealer.seal(workspaceID, k)
	if err != nil {
		return nil, err
	}
	info := &KeyInfo{KeyID: k.id, Kind: k.Kind(), SetAt: s.now().UTC()}
	return info, s.tables.setKey(ctx, workspaceID, userID, info, sealed, before)
}

// Key says which key a workspace has, never the key itself. Nil: none.
func (s *Service) Key(ctx context.Context, workspaceID string) (*KeyInfo, error) {
	return s.tables.key(ctx, workspaceID)
}

// RemoveKey deletes the key and ends what still goes on with it. Without a key it does nothing.
func (s *Service) RemoveKey(ctx context.Context, workspaceID string) error {
	return s.tables.removeKey(ctx, workspaceID, s.now())
}

// Uploads are those of one build.
func (s *Service) Uploads(ctx context.Context, workspaceID, buildID string) ([]Upload, error) {
	if _, err := s.builds.Get(ctx, workspaceID, buildID); err != nil {
		return nil, err
	}
	return s.tables.uploads(ctx, workspaceID, buildID)
}

// Send begins the upload of a build's app, or returns the one that is on its way or through. One that has failed begins again.
// file names the result; it may be left out if there is one .ipa.
func (s *Service) Send(ctx context.Context, workspaceID, userID, buildID, file string) (*Upload, error) {
	b, err := s.builds.Get(ctx, workspaceID, buildID)
	if err != nil {
		return nil, err
	}
	app, err := choose(b, file)
	if err != nil {
		return nil, err
	}
	k, err := s.tables.key(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if k == nil {
		return nil, noKey()
	}
	about, err := s.about(ctx, workspaceID, b.ID, app.Name)
	if err != nil {
		return nil, err
	}
	u, err := s.tables.begin(ctx, &job{workspaceID: workspaceID, userID: userID, sha256: app.SHA256, Upload: Upload{BuildID: b.ID, File: app.Name,
		BundleID: about.BundleID, Version: about.Version, BuildNumber: about.Build, Bytes: app.SizeBytes}}, s.now())
	if err != nil {
		return nil, err
	}
	select {
	case s.poke <- struct{}{}:
	default:
	}
	return u, nil
}

func noKey() *Problem {
	return &Problem{NoKey, "We have no Apple key of this account yet. Give one first: it takes your app to your own TestFlight."}
}

// choose returns the one result that Apple can take.
func choose(b *builds.Build, name string) (*builds.Artifact, error) {
	switch {
	case b.Platform != builds.PlatformIOS:
		return nil, &Problem{NoApp, "Only an app for the iPhone or iPad can go to TestFlight, and this build is for another system."}
	case !b.Status.Terminal():
		return nil, &Problem{NotFinished, "This build is not finished yet."}
	case b.Status != builds.StatusSucceeded:
		return nil, &Problem{NotFinished, "This build has not succeeded, so there is no app to send."}
	case !b.NeedsTrustedMac():
		// Apple would refuse it anyway: only a build with the customer's certificate is signed, and that is a secret.
		return nil, &Problem{NotTrusted, "This build ran without your certificate, so its app is not signed, and TestFlight takes only signed apps."}
	}
	var found *builds.Artifact
	for i := range b.Artifacts {
		a := &b.Artifacts[i]
		if name != "" && a.Name != name || !strings.HasSuffix(strings.ToLower(a.Name), ".ipa") {
			continue
		}
		if found != nil {
			return nil, &Problem{SeveralApps, "This build has more than one .ipa. Say which one it is, " + found.Name + " or " + a.Name + ", for example."}
		}
		found = a
	}
	if found == nil {
		return nil, &Problem{NoApp, "This build has no .ipa of that name. TestFlight takes the .ipa that Xcode exports with the method app-store-connect."}
	}
	return found, nil
}

// about reads what the app says about itself, and refuses at once what Apple would refuse after the upload.
func (s *Service) about(ctx context.Context, workspaceID, buildID, name string) (*archive.StoreApp, error) {
	a, f, err := s.builds.OpenResult(ctx, workspaceID, buildID, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	about, err := archive.ReadStoreApp(f, a.SizeBytes)
	if bad, ok := errors.AsType[*archive.Problem](err); ok {
		return nil, &Problem{NoApp, "The file " + name + " cannot go to TestFlight: " + bad.Detail + "."}
	}
	if err != nil {
		return nil, err
	}
	switch about.Signed {
	case archive.Unsigned:
		return nil, &Problem{NotForStore, "This app is not signed. Export it with your distribution certificate and a profile for App Store Connect."}
	case archive.ForPhones:
		return nil, &Problem{NotForStore, "This app is signed for single iPhones, and TestFlight does not take it. Export it with the method app-store-connect and a profile for App Store Connect."}
	}
	return about, nil
}
