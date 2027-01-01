package testflight

import (
	"context"
	"crypto/md5" //nolint:gosec // Apple asks for this sum. The SHA-256 of the result is what says that it is the right file.
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
)

const (
	atOnce    = 4 // uploads of one pod, all customers together
	lookEvery = 3 * time.Second
	beat      = 30 * time.Second // well within leaseLasts
	within    = 10 * time.Second // for one line in the database

	// mostTries are for one upload altogether, with about half an hour between the first and the last.
	mostTries   = 12
	longestWait = 5 * time.Minute

	// Apple calls it a problem when checking takes longer than a day.
	appleTakes = 26 * time.Hour
	// answerTakes is how long we look whether the customer has answered Apple's question. The build stays with Apple after that, too.
	answerTakes = 14 * 24 * time.Hour
	// silent is how long Apple may say nothing about testers of an upload that is through, before the customer is asked to look.
	silent = 5 * time.Minute
	// mostRefusals in a row about an upload that Apple has are its last word. By the pauses between them that takes five minutes.
	mostRefusals = 6
	// unheard is how long Apple may still wait for a file that we have called whole. After that it never took our word for it.
	unheard = time.Hour
)

// ended is why an upload is over without success.
type ended struct {
	why  Reason
	said string
}

func (e *ended) Error() string { return "testflight: over: " + string(e.why) }

// errStore: we cannot read the app out of our own store now.
var errStore = errors.New("testflight: the app cannot be read now")

// Run looks after the uploads until ctx ends.
func (s *Service) Run(ctx context.Context) {
	ctx, s.stop = context.WithCancel(ctx)
	seats := make(chan struct{}, atOnce)
	s.running.Go(func() {
		tick := time.NewTicker(lookEvery)
		defer tick.Stop()
		for {
			s.takeAll(ctx, seats)
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			case <-s.poke:
			}
		}
	})
}

// takeAll gives each free seat an upload, as long as there are any.
func (s *Service) takeAll(ctx context.Context, seats chan struct{}) {
	for {
		select {
		case seats <- struct{}{}:
		default:
			return // all busy; the next look comes soon
		}
		j, err := s.tables.claim(ctx, rand.Text(), s.now())
		if j == nil {
			<-seats
			if err != nil && ctx.Err() == nil {
				s.logger.WarnContext(ctx, "no upload to TestFlight can be claimed", slog.String("error", err.Error()))
			}
			return
		}
		s.running.Go(func() {
			defer func() { <-seats }()
			s.work(ctx, j)
		})
	}
}

// Close stops, and waits at most until ctx ends. What was going on goes on in another pod, or here after the start.
func (s *Service) Close(ctx context.Context) {
	s.stop()
	done := make(chan struct{})
	go func() { s.running.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// work takes one upload as far as it goes now.
func (s *Service) work(ctx context.Context, j *job) {
	mine, cancel := context.WithCancel(ctx)
	defer cancel()
	go s.hold(mine, cancel, j)

	err := s.step(mine, j)
	if errors.Is(err, errLost) {
		return
	}
	now := s.now()
	over, isOver := errors.AsType[*ended](err)
	no, isNo := errors.AsType[*refused](err)
	switch {
	case err == nil:
		j.tries, j.refusals = 0, 0
	case isOver:
		j.end(Failed, over.why, over.said, now)
	case isNo:
		j.end(Failed, reasonOf(no), no.said, now)
	case mine.Err() != nil:
		j.nextAt = now // we stop, or somebody has ended it: then nothing below is written down
	default:
		j.tries++
		j.nextAt = now.Add(min(longestWait, 5*time.Second<<min(j.tries, 10)))
		if j.State == Uploading && j.tries >= mostTries {
			why := ourSide
			if errors.Is(err, errAway) || errors.Is(err, errPart) {
				why = appleAway
			}
			j.end(Failed, why, "", now)
		}
		s.logger.WarnContext(ctx, "an upload to TestFlight does not go on now", slog.String("build_id", j.BuildID), slog.Int("tries", j.tries), slog.String("error", err.Error()))
	}
	// Also when this pod stops: the next one goes on at once.
	soon, cancelSoon := context.WithTimeout(context.WithoutCancel(ctx), within)
	defer cancelSoon()
	switch err := s.tables.save(soon, j, now, true); {
	case errors.Is(err, errLost):
	case err != nil:
		s.logger.ErrorContext(ctx, "how an upload to TestFlight stands is not written down", slog.String("build_id", j.BuildID), slog.String("error", err.Error()))
	case j.EndedAt != nil:
		s.logger.InfoContext(ctx, "an upload to TestFlight is over", slog.String("build_id", j.BuildID), slog.String("state", string(j.State)), slog.String("reason", string(j.Reason)))
	}
}

// hold keeps the lease, and ends the work when it is lost.
func (s *Service) hold(ctx context.Context, cancel func(), j *job) {
	tick := time.NewTicker(s.beat)
	defer tick.Stop()
	lost := time.Now().Add(leaseLasts)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		began := time.Now()
		soon, done := context.WithTimeout(ctx, within)
		err := s.tables.extend(soon, j, s.now())
		done()
		switch {
		case err == nil:
			lost = began.Add(leaseLasts)
		case errors.Is(err, errLost), time.Now().Add(s.beat + within).After(lost):
			cancel() // the database may have given it to somebody else before we hear of it
			return
		}
	}
}

func ours(tag pgconn.CommandTag, err error) error {
	if err != nil {
		return fmt.Errorf("testflight: write an upload down: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return errLost
	}
	return nil
}

func (j *job) end(state State, why Reason, said string, now time.Time) {
	j.State, j.Reason, j.AppleSays, j.EndedAt, j.nextAt = state, why, said, &now, now
}

// forget gives up a reservation at Apple that never became a build. Apple counts it for nothing.
func (j *job) forget() {
	j.appleUpload, j.appleFile, j.partsDone, j.BytesSent, j.committed, j.taken, j.refusals = "", "", 0, 0, false, false, 0
}

// save writes down how far it is. errLost: stop.
func (s *Service) save(ctx context.Context, j *job) error {
	return s.tables.save(ctx, j, s.now(), false)
}

func (s *Service) step(ctx context.Context, j *job) error {
	sealed, err := s.tables.sealedKey(ctx, j.workspaceID, j.KeyID)
	if err != nil {
		return err
	}
	if sealed == nil {
		return &ended{why: keyGone}
	}
	k, err := s.sealer.open(j.workspaceID, j.KeyID, sealed)
	if err != nil {
		s.logger.ErrorContext(ctx, "an Apple key cannot be opened", slog.String("error", err.Error()))
		return &ended{why: keyGone}
	}
	if j.State == Uploading {
		return s.send(ctx, j, k)
	}
	return s.look(ctx, j, k)
}

// send gets the file to Apple. It begins with what Apple has of it already.
func (s *Service) send(ctx context.Context, j *job, k *Key) error {
	var parts []part
	again := j.committed // an earlier try has told Apple that the file is whole, or was about to
	if j.appleUpload != "" {
		found, err := s.resume(ctx, j, k)
		if err != nil || j.State != Uploading {
			return err
		}
		parts = found
	}
	if j.appleUpload == "" {
		again = false
		found, err := s.reserve(ctx, j, k)
		if err != nil {
			return err
		}
		parts = found
	}
	if !j.committed {
		if err := s.sendParts(ctx, j, parts); err != nil {
			return err
		}
		// The last look at whether it is still ours: a key that was deleted meanwhile sends nothing off.
		j.committed = true
		if err := s.save(ctx, j); err != nil {
			return err
		}
	}
	err := s.apple.commit(ctx, k, j.appleFile, j.md5)
	if no, ok := errors.AsType[*refused](err); ok {
		reason := reasonOf(no)
		switch {
		case reason == keyRefused || reason == agreementMissing:
			j.committed = again // a first no is a known one: the parts are there, and Apple has not taken the file
			return err
		case !again:
			j.forget() // a known no: Apple has no build of it
			return err
		}
		// The earlier try has gone through, it seems, although its answer was lost. Apple's own state says it for sure.
	} else if err != nil {
		return err
	} else {
		j.taken = true
	}
	s.handed(j)
	return nil
}

// handed: from now on Apple is asked how it stands.
func (s *Service) handed(j *job) {
	now := s.now()
	j.State, j.committed, j.BytesSent, j.handedAt, j.nextAt = Checking, true, j.Bytes, &now, now.Add(lookEvery)
}

// doubt does not take Apple's word for a no about an upload that Apple has, or may have: a moment later it may say something
// else, and everything would be over, or sent twice. Nil: that was the last word.
func (j *job) doubt(no *refused) error {
	if j.refusals++; j.refusals < mostRefusals {
		return fmt.Errorf("%w, or it does not mean it: %v", errAway, no) // no *refused for errors.AsType
	}
	return nil
}

// resume asks Apple how far an earlier try has come. It returns the parts if there are more to send.
func (s *Service) resume(ctx context.Context, j *job, k *Key) ([]part, error) {
	u, err := s.apple.upload(ctx, k, j.appleUpload)
	no, isNo := errors.AsType[*refused](err)
	if isNo && j.committed {
		if err := j.doubt(no); err != nil {
			return nil, err
		}
	}
	if isNo && (no.status == http.StatusNotFound || no.status == http.StatusForbidden) {
		if err := s.apple.check(ctx, k); err != nil {
			return nil, err // it is the key
		}
		j.forget() // it is in another account, for example, whose key was here before
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	j.refusals = 0
	switch u.state() {
	case processing, complete:
		j.taken = true
		s.handed(j)
		return nil, nil
	case broken:
		if j.committed {
			return nil, s.broken(j, u)
		}
		j.forget()
		return nil, nil
	case awaiting:
		if j.committed {
			return nil, nil
		}
		f, err := s.apple.file(ctx, k, j.appleFile)
		if _, ok := errors.AsType[*refused](err); ok || err == nil && !covers(f.Attributes.UploadOperations, j.Bytes) {
			j.forget()
			return nil, nil
		}
		return f.Attributes.UploadOperations, err
	}
	return nil, errAway // a state that nobody has described
}

// reserve makes a new place for the file at Apple, if nothing speaks against it.
func (s *Service) reserve(ctx context.Context, j *job, k *Key) ([]part, error) {
	app, err := s.apple.app(ctx, k, j.BundleID)
	if err != nil {
		return nil, err
	}
	if app == "" {
		return nil, &ended{why: noSuchApp}
	}
	used, err := s.apple.other(ctx, k, app, j.Version, j.BuildNumber)
	if err != nil {
		return nil, err
	}
	if used {
		return nil, &ended{why: versionUsed}
	}
	if err := s.sums(ctx, j); err != nil {
		return nil, err
	}
	id, f, err := s.apple.reserve(ctx, k, app, j.Version, j.BuildNumber, j.Bytes)
	if err != nil {
		return nil, err
	}
	if !covers(f.Attributes.UploadOperations, j.Bytes) {
		return nil, errAway
	}
	j.forget()
	j.appleUpload, j.appleFile = id, f.ID
	return f.Attributes.UploadOperations, s.save(ctx, j)
}

// open returns the app from our store.
func (s *Service) open(ctx context.Context, j *job) (io.ReadSeekCloser, error) {
	_, f, err := s.builds.OpenResult(ctx, j.workspaceID, j.BuildID, j.File)
	switch {
	case errors.Is(err, builds.ErrNoSuchFile), errors.Is(err, builds.ErrNotFound):
		return nil, &ended{why: fileGone}
	case err != nil:
		return nil, errStore
	}
	return f, nil
}

// sums reads the whole file once: is it the one of the build, and what is the sum that Apple asks for?
func (s *Service) sums(ctx context.Context, j *job) error {
	if j.md5 != "" {
		return nil
	}
	f, err := s.open(ctx, j)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	right, forApple := sha256.New(), md5.New() //nolint:gosec // as above
	n, err := io.Copy(io.MultiWriter(right, forApple), io.LimitReader(f, j.Bytes+1))
	if err != nil {
		return errStore
	}
	if n != j.Bytes || !strings.EqualFold(hex.EncodeToString(right.Sum(nil)), j.sha256) {
		s.logger.ErrorContext(ctx, "an app in our store is not the one of its build", slog.String("build_id", j.BuildID))
		return &ended{why: fileGone}
	}
	j.md5 = hex.EncodeToString(forApple.Sum(nil))
	return nil
}

// sendParts goes on behind the last part that Apple has.
func (s *Service) sendParts(ctx context.Context, j *job, parts []part) error {
	var sent int64
	for i := range min(j.partsDone, len(parts)) {
		sent += parts[i].Length
	}
	if j.partsDone > len(parts) || sent != j.BytesSent { // Apple has cut the file another way now
		j.partsDone, j.BytesSent = 0, 0
	}
	for _, p := range parts[j.partsDone:] {
		if err := s.sendPart(ctx, j, p); err != nil {
			if errors.Is(err, errPart) {
				j.forget()
			}
			return err
		}
		j.partsDone++
		j.BytesSent += p.Length
		if err := s.save(ctx, j); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) sendPart(ctx context.Context, j *job, p part) error {
	f, err := s.open(ctx, j)
	if err != nil {
		return err
	}
	if _, err := f.Seek(p.Offset, io.SeekStart); err != nil {
		_ = f.Close()
		return errStore
	}
	content := &piece{Reader: io.LimitReader(f, p.Length), Closer: f}
	if err = s.apple.put(ctx, p, content); err != nil && content.broken.Load() {
		return errStore
	}
	return err
}

// piece is the body of one request. The request closes it, maybe after it has been answered, so each has a file of its own.
type piece struct {
	io.Reader
	io.Closer
	broken atomic.Bool // our store has stopped in the middle, not Apple
}

func (p *piece) Read(b []byte) (int, error) {
	n, err := p.Reader.Read(b)
	if err != nil && err != io.EOF {
		p.broken.Store(true)
	}
	return n, err
}

// look asks Apple how a build stands that it has.
func (s *Service) look(ctx context.Context, j *job, k *Key) error {
	u, err := s.apple.upload(ctx, k, j.appleUpload)
	if err != nil {
		return s.unseen(j, err)
	}
	switch u.state() {
	case processing:
		j.taken = true
	case broken:
		return s.broken(j, u)
	case awaiting:
		if s.now().Sub(*j.handedAt) >= unheard {
			j.forget()
			return &ended{why: notTaken}
		}
	case complete:
		j.taken = true
		if u.Relationships.Build.Data == nil {
			break
		}
		stands, err := s.apple.testing(ctx, k, u.Relationships.Build.Data.ID)
		if no, ok := errors.AsType[*refused](err); err != nil && (!ok || reasonOf(no) == agreementMissing) {
			return s.unseen(j, err)
		}
		now := s.now()
		if stands != "" {
			j.silentSince = nil
		} else if j.silentSince == nil {
			j.silentSince = &now
		}
		switch stands {
		case "READY_FOR_BETA_TESTING", "IN_BETA_TESTING":
			j.end(Ready, "", "", now)
			return nil
		case "MISSING_EXPORT_COMPLIANCE":
			return s.ask(j, encryptionAsked)
		case "IN_EXPORT_COMPLIANCE_REVIEW":
			return s.ask(j, encryptionChecked)
		case "PROCESSING_EXCEPTION":
			_, said := u.reasons()
			j.forget()
			return &ended{appleRefused, said}
		case "EXPIRED":
			return &ended{why: withdrawn}
		case "PROCESSING":
			j.State, j.Reason = Checking, ""
		case "":
			// A question that is open stays the one that it is.
			if j.State == Checking && now.Sub(*j.silentSince) >= silent {
				return s.ask(j, testersUnseen)
			}
		}
	}
	return s.late(j, nil)
}

// unseen is for a look that Apple did not answer, or with a no.
func (s *Service) unseen(j *job, err error) error {
	if no, ok := errors.AsType[*refused](err); ok {
		if err = j.doubt(no); err == nil {
			if why := reasonOf(no); why == keyRefused || why == agreementMissing {
				return &ended{why, no.said}
			}
			return &ended{notShown, no.said}
		}
	}
	return s.late(j, err)
}

// broken: Apple has looked at the file and does not take it. The same number can be used again after that.
func (s *Service) broken(j *job, u *upload) error {
	codes, said := u.reasons()
	j.forget()
	return &ended{reasonAfter(codes), said}
}

// late says when to look again, or that it is enough. err is why this look has found nothing.
func (s *Service) late(j *job, err error) error {
	now := s.now()
	has := now.Sub(*j.handedAt)
	switch {
	case j.State == Question && has >= answerTakes:
		j.EndedAt = &now
		return nil
	case j.State == Question || has < appleTakes:
	case err == nil:
		return &ended{why: appleSlow}
	case j.tries >= mostTries: // so it is not only this look that finds nothing
		return &ended{why: appleAway}
	}
	if err != nil {
		return err
	}
	switch {
	case has < 10*time.Minute:
		j.nextAt = now.Add(15 * time.Second)
	case has < time.Hour:
		j.nextAt = now.Add(time.Minute)
	default:
		j.nextAt = now.Add(5 * time.Minute)
	}
	return nil
}

// ask: the build is through, and Apple waits for its owner.
func (s *Service) ask(j *job, what Reason) error {
	j.State, j.Reason = Question, what
	return s.late(j, nil)
}
