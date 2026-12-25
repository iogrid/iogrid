package install

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/apk"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
)

// An app for Android needs no helper on the phone: its browser fetches the file and Android
// installs it. So three things are different from the iPhone.
//
//   - The file is handed out as it is. Its maker has signed it, with a key that we never see, and
//     each byte that we changed would make it another one. A build without a key returns an app
//     that nobody has signed; its maker signs that and sends it back (TakeSigned).
//   - A browser sends no key with a download, so the right to one stands in its address. That is
//     why the address is not the reference of the link: it is for one file, for ten minutes, and
//     a link gives five of them. One download can break off, or begin in the browser of a
//     messenger that cannot install.
//   - There is no installation that we know of. A link is used up with its last address.

const (
	// AddressLife is how long an address of a file can be used.
	AddressLife = 10 * time.Minute
	// Addresses is how many a link gives.
	Addresses = 5

	// arriving is how many signed apps one replica takes at a time.
	arriving = 8
	// signatureRoom is by how much a signed app may be larger than what the build returned.
	signatureRoom = 32 << 20

	apkType = "application/vnd.android.package-archive"
)

var (
	// ErrNotSigned: a build has returned an app that nobody has signed so far.
	ErrNotSigned = errors.New("nobody has signed this app yet, and a phone installs only a signed one; " +
		"sign it with your own key and send it back with PUT /v1/builds/{id}/signed/{result}")
	// ErrOtherPlatform: the link is for the other kind of phone.
	ErrOtherPlatform = errors.New("this link is for an app for another kind of phone")
)

// notSigned is the word that is stored for ErrNotSigned.
const notSigned = "not_signed"

// Android is what we know of an app for Android beside its name and version.
type Android struct {
	Minimum     string   `json:"minimum"` // the lowest version of Android, as people know it: "8.0"
	Certificate string   `json:"certificate_sha256"`
	Permissions []string `json:"permissions"`
	Warnings    []string `json:"warnings"`
}

// Words of Warnings. The page behind a link has a sentence for each.
const (
	debugKey   = "debug_key"
	debuggable = "debuggable"
	oldTarget  = "old_target"
	keyChanged = "key_changed"
)

const (
	lowestTarget = 24 // new phones refuse what was made for an older Android
	// calmTarget is the oldest version for which Play Protect does not warn: two below the newest
	// one, 17.
	calmTarget = 35
	// plainTarget is from when on the table of resources has to lie there unpacked, and the oldest
	// signature is not enough.
	plainTarget = 30
)

// AppKey is by what we know an app of one maker, and returns false for what is no name of an app.
// An iPhone does not tell large letters from small ones in it, Android does.
func AppKey(platform, name string) (string, bool) {
	if platform == builds.PlatformAndroid {
		return "android:" + name, apk.IsPackageName(name)
	}
	return strings.ToLower(name), name != ""
}

// appKey is that of the app in f.
func (f *File) appKey() string {
	key, _ := AppKey(f.Platform(), f.Facts.App.BundleID)
	return key
}

// Platform is builds.PlatformIOS or builds.PlatformAndroid.
func (f *File) Platform() string { return cmp.Or(f.Facts.Platform, builds.PlatformIOS) }

func (f *File) isAndroid() bool { return f.Facts.Platform == builds.PlatformAndroid }

// phone is what the file is for, in the log.
func (f *File) phone() string {
	if f.isAndroid() {
		return "an Android phone"
	}
	return "an iPhone"
}

// invitation is a link for somebody else than the maker. Nobody can make one yet.
const invitation = "invitation"

// judge says which warnings a link for this app has, or why it gets none. before is the
// certificate that the same maker had for the same app until now, or empty.
func judge(a *apk.App, before, kind string) ([]string, error) {
	refuse := func(code, format string, args ...any) ([]string, error) {
		return nil, &archive.Problem{Code: code, Detail: fmt.Sprintf(format, args...)}
	}
	debugVariant := strings.Contains(a.Subject, "CN=Android Debug")
	switch {
	case a.Part:
		return refuse(archive.PartOfAnApp, "build the app as one APK, for example with ./gradlew assembleRelease")
	case len(a.Schemes) == 0:
		return refuse(archive.NotSigned, "%s", a.Unsigned())
	case a.OnlyOldest() && (a.TargetSDK >= plainTarget || a.Certificate == ""):
		return refuse(archive.SignatureTooOld, "it has a signature of the kind v1 alone")
	case !a.ResourcesPlain && a.TargetSDK >= plainTarget:
		return refuse(archive.ResourcesCompressed, "it was made for Android %s", apk.Version(a.TargetSDK))
	case a.TargetSDK < lowestTarget:
		return refuse(archive.TargetTooOld, "its targetSdk is %d, and has to be %d or more", a.TargetSDK, lowestTarget)
	case kind == invitation && debugVariant:
		return refuse(archive.DebugKey, "%s", a.Subject)
	case kind == invitation && a.Debuggable:
		return refuse(archive.Debuggable, "it is marked as debuggable")
	case kind == invitation && before != "" && before != a.Certificate:
		return refuse(archive.KeyChanged, "it was %s", before)
	}
	warnings := []string{}
	for _, w := range []struct {
		word string
		is   bool
	}{
		{debugKey, debugVariant}, {debuggable, a.Debuggable}, {oldTarget, a.TargetSDK < calmTarget},
		{keyChanged, before != "" && before != a.Certificate},
	} {
		if w.is {
			warnings = append(warnings, w.word)
		}
	}
	return warnings, nil
}

// androidFacts writes into f what a is, if a link for it can be made.
func (s *Service) androidFacts(ctx context.Context, f *File, a *apk.App) error {
	key, ok := AppKey(builds.PlatformAndroid, a.Package)
	if !ok {
		return &archive.Problem{Code: archive.NotAnApp, Detail: fmt.Sprintf("%.100q is no name of a package", a.Package)}
	}
	before, err := s.Store.Certificate(ctx, f.WorkspaceID, key)
	if err != nil {
		return err
	}
	warnings, err := judge(a, before, KindOwn)
	if err != nil {
		return err
	}
	f.Facts.App = archive.App{Name: a.Name, BundleID: a.Package, Version: a.Version, Build: a.Build}
	f.Facts.Android = &Android{Minimum: apk.Version(a.MinSDK), Certificate: a.Certificate, Warnings: warnings,
		Permissions: append([]string{}, a.Permissions...)}
	return nil
}

func isAPK(name string) bool { return strings.HasSuffix(strings.ToLower(name), ".apk") }
func isAAB(name string) bool { return strings.HasSuffix(strings.ToLower(name), ".aab") }

// chooseAndroid is choose for a build for Android.
func chooseAndroid(results []builds.Artifact, name string) (*builds.Artifact, error) {
	bundle := &archive.Problem{Code: archive.IsBundle, Detail: "build an APK too, for example with ./gradlew assembleRelease"}
	var found *builds.Artifact
	hasBundle := false
	for i := range results {
		r := &results[i]
		switch {
		case name != "" && r.Name != name:
		case isAAB(r.Name):
			hasBundle = true
		case name != "":
			return r, nil
		case !isAPK(r.Name), strings.HasSuffix(r.Name, "-androidTest.apk"): // this one holds only the tests of an app
		case found != nil:
			return nil, fmt.Errorf("%w: %s or %s, for example", ErrSeveralApps, found.Name, r.Name)
		default:
			found = r
		}
	}
	switch {
	case found != nil:
		return found, nil
	case hasBundle:
		return nil, bundle
	case name != "":
		return nil, builds.ErrNoSuchFile
	}
	return nil, ErrNoApp
}

// fillAndroid takes the app over as the build has returned it, if the build has signed it.
func (s *Service) fillAndroid(ctx context.Context, f *File, b *builds.Build, size int64) error {
	_, from, err := s.Builds.OpenResult(ctx, b.WorkspaceID, b.ID, f.Result)
	if err != nil {
		return fmt.Errorf("open the result: %w", err)
	}
	defer func() { _ = from.Close() }()
	app, err := apk.Read(from, size)
	if err != nil {
		return err
	}
	if app.Unsigned() != "" && !app.Part {
		return ErrNotSigned
	}
	if err := s.androidFacts(ctx, f, app); err != nil {
		return err
	}
	if err := s.Store.KeepRoom(ctx, f.ID, f.appKey(), size, s.room); err != nil {
		return err
	}
	f.Bytes = size
	if _, err := from.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("read the result: %w", err)
	}
	sum := sha256.New()
	if err := s.Storage.Put(ctx, f.key(), apkType, io.TeeReader(from, sum)); err != nil {
		return err
	}
	if f.SHA256 = hex.EncodeToString(sum.Sum(nil)); f.SHA256 != f.ResultSHA256 {
		return s.notDelivered(f)
	}
	return nil
}

// TakeSigned takes back an app that its maker has signed: the result of a build with a signature,
// and nothing else. From then on links for that result are for this file, and it stays as long as
// the results of a build do, or longer if a link needs it. Another one takes its place.
//
// sum is the SHA-256 of the file as the maker says it, and size its length.
func (s *Service) TakeSigned(ctx context.Context, workspaceID, buildID, result, sum string, size int64, body io.Reader) (*File, error) {
	b, err := s.Builds.Get(ctx, workspaceID, buildID)
	if err != nil {
		return nil, err
	}
	if b.Status != builds.StatusSucceeded {
		return nil, ErrNotFinished
	}
	if b.Platform != builds.PlatformAndroid {
		return nil, &archive.Problem{Code: archive.NotAnApp, Detail: "only an app for Android is signed by its maker and sent back"}
	}
	art, err := chooseAndroid(b.Artifacts, result)
	if err != nil {
		return nil, err
	}
	arrives, err := builds.Check(body, sum, art.SizeBytes+signatureRoom)
	switch {
	case err != nil:
		return nil, err
	case size <= 0:
		return nil, &builds.ErrValidation{Field: "Content-Length", Message: "has to say how long the signed app is"}
	case size > art.SizeBytes+signatureRoom:
		return nil, fmt.Errorf("%w: a signature adds a few KB, and this file is %d MB larger than what the build returned",
			builds.ErrTooLarge, (size-art.SizeBytes)>>20)
	}
	facts, err := s.factsOf(ctx, b, art)
	if err != nil {
		return nil, err
	}
	if !s.arrivals.TryAcquire(1) {
		return nil, builds.ErrBusy
	}
	defer s.arrivals.Release(1)

	// Until it is checked it has a name that no result has, so that the one before it stays.
	id := newID()
	f := &File{ID: id, WorkspaceID: b.WorkspaceID, BuildID: b.ID, Result: "signed:" + id, ResultSHA256: art.SHA256,
		ProviderID: art.ProviderID, AttemptID: art.AttemptID, State: Making, Facts: facts, MadeAt: s.Now(), KeepUntil: s.Now().Add(s.Limits.KeepSigned)}
	begin, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if _, _, err := s.Store.Begin(begin, f, s.Now().Add(-silent)); err != nil {
		return nil, err
	}
	s.making.Add(1)
	defer s.making.Done()
	work, stop := context.WithTimeout(ctx, makeLimit)
	defer stop()
	defer context.AfterFunc(s.running, stop)()
	s.stops.Store(f.ID, context.CancelFunc(stop))
	defer s.stops.Delete(f.ID)
	s.making.Go(func() { s.keepAlive(work, stop, f.ID) })

	err = s.fillSigned(work, f, b, art, arrives, size)
	if err == nil {
		f.Result = art.Name
	}
	kept := s.conclude(work, f, Rights{}, err, time.Now())
	var problem *archive.Problem
	switch {
	case err == nil && kept:
		return f, nil
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case s.running.Err() != nil, errors.Is(work.Err(), context.DeadlineExceeded):
		return nil, builds.ErrBusy // this replica ends, or it took too long
	case err == nil, work.Err() != nil:
		return nil, ErrWithdrawn // while it was on its way
	case errors.As(err, &problem), isOfSender(err):
		return nil, err
	}
	return nil, f.whyGone()
}

func (s *Service) fillSigned(ctx context.Context, f *File, b *builds.Build, art *builds.Artifact, body *builds.Checked, size int64) error {
	// The places are for work that needs much memory, and nobody may sit on one by sending slowly.
	inPlace := func(work func() error) error {
		if err := s.places.Acquire(ctx, 1); err != nil {
			return err
		}
		defer s.places.Release(1)
		return work()
	}
	var built *apk.App
	if err := inPlace(func() error {
		_, from, err := s.Builds.OpenResult(ctx, b.WorkspaceID, b.ID, art.Name)
		if err != nil {
			return fmt.Errorf("open the result: %w", err)
		}
		defer func() { _ = from.Close() }()
		if err := s.unchanged(from, f); err != nil {
			return err
		}
		built, err = apk.Read(from, art.SizeBytes)
		return err
	}); err != nil {
		return err
	}
	key, _ := AppKey(builds.PlatformAndroid, built.Package)
	if err := s.Store.KeepRoom(ctx, f.ID, key, size, s.room); err != nil {
		return err
	}
	f.Bytes = size
	stored := s.Storage.Put(ctx, f.key(), apkType, body)
	switch {
	case body.Refused() != nil:
		return body.Refused()
	case stored != nil:
		return stored
	case !body.Whole():
		return ErrStoreAway // it took only a part of the file
	}
	f.SHA256, f.Bytes = body.SHA256(), body.Size()
	return inPlace(func() error {
		signed, _, err := s.Storage.Open(ctx, f.key())
		if err != nil {
			return fmt.Errorf("read the signed app: %w", err)
		}
		defer func() { _ = signed.Close() }()
		app, err := apk.Read(signed, f.Bytes)
		if err != nil {
			return err
		}
		if err := app.IsBuild(built); err != nil {
			return err
		}
		return s.androidFacts(ctx, f, app)
	})
}

// Download is the address from which a browser fetches a file.
type Download struct {
	Address   Secret
	Name      string // of the file
	ExpiresAt time.Time
	File      *File
}

// Download gives out one address of the file that a link is for.
func (s *Service) Download(caller context.Context, reference string) (*Download, error) {
	ctx, cancel := s.patient(caller)
	defer cancel()
	l, err := s.Lookup(ctx, reference)
	if err != nil {
		return nil, err
	}
	if !l.File.isAndroid() {
		return nil, ErrOtherPlatform
	}
	now := s.Now()
	d := &Download{Address: NewSecret(), Name: fileName(l.File), ExpiresAt: now.Add(AddressLife), File: l.File}
	err = s.asStranger(ctx, func(ctx context.Context) error {
		// It ends with its caller, or an address would be counted that nobody has. See Redeem.
		ctx, stop := context.WithCancel(ctx)
		defer stop()
		defer context.AfterFunc(caller, stop)()
		return s.Store.AddAddress(ctx, l.Hash, d.Address.Hash(), now, d.ExpiresAt, Addresses)
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}

// notInName is what a file name does not need, on any phone.
var notInName = regexp.MustCompile(`[^A-Za-z0-9]+`)

// fileName is what the file is called on the phone. It also stands in an address and a header, so
// it has the letters that are the same everywhere.
func fileName(f *File) string {
	return cmp.Or(strings.Trim(notInName.ReplaceAllString(f.Facts.App.Name, "-"), "-"), f.Facts.App.BundleID) + ".apk"
}

// OpenAddress returns the file for an address that Download gave out.
func (s *Service) OpenAddress(ctx context.Context, address string) (*File, string, io.ReadSeekCloser, error) {
	a, ok := ParseSecret(address)
	if !ok {
		return nil, "", nil, ErrLinkUnknown
	}
	patient, cancel := s.patient(ctx) // the file itself may take longer
	defer cancel()
	var f *File
	if err := s.asStranger(patient, func(ctx context.Context) (err error) { f, err = s.Store.Address(ctx, a.Hash(), s.Now()); return err }); err != nil {
		return nil, "", nil, err
	}
	from, _, err := s.Storage.Open(ctx, f.key())
	if err != nil {
		if errors.Is(err, s3artifact.ErrNotFound) {
			return nil, "", nil, ErrLinkExpired // deleted between the two
		}
		if ctx.Err() == nil {
			s.Logger.Error("the file of a link cannot be read", slog.String("file_id", f.ID), slog.String("error", err.Error()))
		}
		return nil, "", nil, ErrStoreAway
	}
	return f, fileName(f), from, nil
}
