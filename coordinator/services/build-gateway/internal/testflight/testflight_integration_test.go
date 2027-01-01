//go:build integration

package testflight

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive/apptest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
)

const (
	person = "7a1d6c9e-0000-4000-8000-0000000000aa"
	aBuild = "7a1d6c9e-0000-4000-8000-0000000000b1"
)

// shelf has the builds, and their files in a store.
type shelf struct {
	builds map[string]*builds.Build
	files  *s3artifact.InMemory
}

func (s *shelf) Get(_ context.Context, workspaceID, id string) (*builds.Build, error) {
	if b := s.builds[id]; b != nil && b.WorkspaceID == workspaceID {
		return b, nil
	}
	return nil, builds.ErrNotFound
}

func (s *shelf) OpenResult(ctx context.Context, workspaceID, id, name string) (*builds.Artifact, io.ReadSeekCloser, error) {
	b, err := s.Get(ctx, workspaceID, id)
	if err != nil {
		return nil, nil, err
	}
	for i := range b.Artifacts {
		if a := &b.Artifacts[i]; a.Name == name {
			f, _, err := s.files.Open(ctx, a.Key)
			if errors.Is(err, s3artifact.ErrNotFound) {
				err = builds.ErrNoSuchFile
			}
			return a, f, err
		}
	}
	return nil, nil, builds.ErrNoSuchFile
}

type world struct {
	*testing.T
	s     *Service
	apple *standIn
	shelf *shelf
	pool  *pgxpool.Pool
	store *store.Postgres
	at    time.Time
	log   bytes.Buffer
	key   *Key
	app   []byte // of aBuild
}

func newWorld(t *testing.T) *world {
	t.Helper()
	dsn := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("BUILD_GATEWAY_TEST_DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	w := &world{T: t, apple: newStandIn(t), shelf: &shelf{builds: map[string]*builds.Build{}, files: s3artifact.NewInMemory()}, pool: pool, at: time.Now().Truncate(time.Second)}
	w.apple.now = func() time.Time { return w.at }
	w.store = store.NewPostgres(pool, time.Now)
	if err := w.store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := NewTables(pool).EnsureSchema(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(t.Context(), `TRUNCATE build_gateway_apple_keys, build_gateway_testflight, build_gateway_closed_workspaces`); err != nil {
		t.Fatal(err)
	}
	w.s = w.pod()
	w.app = w.build(aBuild, "1.2", "57")
	w.key = w.apple.key(t, anID, anIssuer)
	return w
}

// pod is one more of this service.
func (w *world) pod() *Service {
	w.Helper()
	s, err := New(w.pool, w.shelf, aSetting, slog.New(slog.NewJSONHandler(&w.log, nil)))
	if err != nil {
		w.Fatal(err)
	}
	s.apple, s.now = w.apple.client(), func() time.Time { return w.at }
	return s
}

// build puts a finished build on the shelf. Its app is large enough for four parts.
func (w *world) build(id, version, number string) []byte {
	w.Helper()
	noise := make([]byte, 0, 3000)
	for i := byte(0); len(noise) < 3000; i++ {
		sum := sha256.Sum256([]byte{i})
		noise = append(noise, sum[:]...)
	}
	app := apptest.StoreApp("org.example.Demo", version, number, nil, map[string][]byte{"noise": noise})
	if n := len(app); n < 3*partSize || n > 9*partSize {
		w.Fatalf("the app has %d bytes", n)
	}
	sum := sha256.Sum256(app)
	if err := w.shelf.files.Put(w.Context(), id, "", bytes.NewReader(app)); err != nil {
		w.Fatal(err)
	}
	w.shelf.builds[id] = &builds.Build{ID: id, WorkspaceID: oneSpace, Status: builds.StatusSucceeded,
		Job: builds.Job{Artifacts: []builds.Artifact{{Name: "Demo.ipa", Key: id, SizeBytes: int64(len(app)), SHA256: hex.EncodeToString(sum[:])}}}}
	w.shelf.builds[id].Platform, w.shelf.builds[id].HasSecrets = builds.PlatformIOS, true
	return app
}

func (w *world) giveKey() {
	w.Helper()
	if _, err := w.s.SetKey(w.Context(), oneSpace, person, w.key); err != nil {
		w.Fatal(err)
	}
}

// replaceKey is what SetKey does when Apple has said that the key is good.
func (w *world) replaceKey() error {
	before, err := w.s.tables.sealedKey(w.Context(), oneSpace, "")
	if err != nil {
		return err
	}
	return w.s.tables.setKey(w.Context(), oneSpace, person, &KeyInfo{KeyID: "ZZZZZ12345", Kind: "team", SetAt: w.at}, []byte("sealed"), before)
}

func (w *world) send(build string) *Upload {
	w.Helper()
	u, err := w.s.Send(w.Context(), oneSpace, person, build, "")
	if err != nil {
		w.Fatal(err)
	}
	return u
}

// turn lets a pod do the next piece of work, and says whether there was one.
func (w *world) turn(s *Service) bool {
	w.Helper()
	j, err := s.tables.claim(w.Context(), "a lease", w.at)
	if err != nil {
		w.Fatal(err)
	}
	if j != nil {
		s.work(w.Context(), j)
	}
	return j != nil
}

func (w *world) later(d time.Duration) { w.at = w.at.Add(d) }

func (w *world) now() Upload {
	w.Helper()
	all, err := w.s.Uploads(w.Context(), oneSpace, aBuild)
	if err != nil || len(all) != 1 {
		w.Fatalf("%+v, %v", all, err)
	}
	return all[0]
}

func (w *world) stands(want State, why Reason, words string) Upload {
	w.Helper()
	u := w.now()
	over := want == Ready || want == Failed
	if u.State != want || u.Reason != why || !strings.Contains(u.Message, words) || (u.EndedAt != nil) != over {
		w.Fatalf("it stands at %+v; want %s, %q and %q", u, want, why, words)
	}
	return u
}

const (
	reserving  = "POST/v1/buildUploads"
	sending    = "PUT/part/*/*"
	committing = "PATCH/v1/buildUploadFiles/*"
)

func (w *world) counted(want map[string]int) {
	w.Helper()
	for call, n := range want {
		if got := w.apple.counted(call); got != n {
			w.Errorf("%s: %d times, want %d", call, got, n)
		}
	}
}

func TestTheWholeWay(t *testing.T) {
	w := newWorld(t)
	if _, err := w.s.Send(t.Context(), oneSpace, person, aBuild, ""); code(err) != NoKey {
		t.Fatalf("without a key: %v", err)
	}
	info, err := w.s.SetKey(t.Context(), oneSpace, person, w.key)
	if err != nil || info.KeyID != anID || info.Kind != "team" {
		t.Fatalf("%+v, %v", info, err)
	}
	if u := w.send(aBuild); u.State != Uploading || u.BundleID != "org.example.Demo" || u.Version != "1.2" || u.BuildNumber != "57" || u.Bytes != int64(len(w.app)) {
		t.Fatalf("%+v", u)
	}
	if !w.turn(w.s) {
		t.Fatal("nobody takes it")
	}
	w.stands(Checking, "", "Apple is checking it")
	if got := w.apple.content(0); !bytes.Equal(got, w.app) {
		t.Fatalf("Apple has %d bytes, and not those of the app", len(got))
	}
	parts := len(w.apple.uploads[0].parts)
	if w.send(aBuild); w.turn(w.s) {
		t.Error("it is looked at too early, or begins again")
	}
	for range 3 {
		w.later(15 * time.Second)
		w.turn(w.s)
		w.stands(Checking, "", "Apple is checking it")
	}
	// The upload is through, and the build is not: Apple says nothing about testers yet.
	w.apple.set(0, func(u *atApple) { u.state = complete })
	w.later(15 * time.Second)
	w.turn(w.s)
	w.stands(Checking, "", "Apple is checking it")
	w.apple.set(0, func(u *atApple) { u.stands = "MISSING_EXPORT_COMPLIANCE" })
	w.later(15 * time.Second)
	w.turn(w.s)
	w.stands(Question, encryptionAsked, "whether your app uses encryption")
	w.apple.set(0, func(u *atApple) { u.stands = "READY_FOR_BETA_TESTING" })
	w.later(time.Minute)
	w.turn(w.s)
	w.stands(Ready, "", "is ready in TestFlight")
	if u := w.send(aBuild); u.State != Ready {
		t.Errorf("sent again: %+v", u)
	}
	w.later(48 * time.Hour)
	if w.turn(w.s) {
		t.Error("one that is over is taken again")
	}
	w.counted(map[string]int{reserving: 1, sending: parts, committing: 1})

	// What anybody could see of the key.
	var row string
	if err := w.pool.QueryRow(t.Context(), `SELECT (to_jsonb(k) - 'sealed')::text || (SELECT to_jsonb(u)::text FROM build_gateway_testflight u) FROM build_gateway_apple_keys k`).Scan(&row); err != nil {
		t.Fatal(err)
	}
	seen, err := json.Marshal([]any{info, w.now()})
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"the log": w.log.String(), "the database": row, "an answer": string(seen)} {
		for _, secret := range []string{anIssuer, w.key.private.D.String(), hidden, "Bearer"} {
			if strings.Contains(text, secret) {
				t.Errorf("%s has something of the key or of an address: %s", name, text)
			}
		}
	}
}

func code(err error) string {
	p, ok := errors.AsType[*Problem](err)
	if !ok {
		return ""
	}
	return p.Code
}

func TestACutInTheMiddle(t *testing.T) {
	for name, fault := range map[string]int{"the line breaks": cut, "Apple stumbles": http.StatusBadGateway} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.giveKey()
			w.send(aBuild)
			broken := false
			w.apple.first = func(r *http.Request) (int, string) {
				if strings.HasSuffix(r.URL.Path, "/part/0/2") && !broken {
					broken = true
					return fault, ""
				}
				return 0, ""
			}
			w.turn(w.s)
			if u := w.stands(Uploading, "", "We try again"); u.BytesSent != 2*partSize {
				t.Errorf("%+v", u)
			}
			if w.turn(w.s) {
				t.Error("there is no pause")
			}
			w.later(time.Minute)
			w.turn(w.pod()) // another one goes on
			w.stands(Checking, "", "")
			if !bytes.Equal(w.apple.content(0), w.app) {
				t.Error("Apple has something else than the app")
			}
			w.counted(map[string]int{reserving: 1, sending: len(w.apple.uploads[0].parts) + 1, committing: 1})
		})
	}
}

func TestOurStoreStopsInTheMiddle(t *testing.T) {
	w := newWorld(t)
	w.giveKey()
	w.send(aBuild)
	w.apple.after = func(r *http.Request) int { // when the place is made, and before a part is sent
		if strings.HasSuffix(r.URL.Path, "/buildUploadFiles") {
			w.shelf.files.FailReads(partSize+10, errors.New("the store has gone"))
		}
		return 0
	}
	w.turn(w.s)
	if u := w.stands(Uploading, "", "We try again"); u.BytesSent != partSize {
		t.Errorf("%+v", u)
	}
	w.shelf.files.FailReads(0, nil)
	w.later(time.Minute)
	w.turn(w.s)
	w.stands(Checking, "", "")
	w.counted(map[string]int{reserving: 1, committing: 1})
}

// Apple has the file, and nobody has heard it.
func TestALostAnswerSendsNothingTwice(t *testing.T) {
	for name, slow := range map[string]bool{"Apple shows it at once": false, "Apple shows it later": true} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.giveKey()
			w.send(aBuild)
			lost := false
			w.apple.after = func(r *http.Request) int {
				if r.Method == http.MethodPatch && !lost {
					lost = true
					return cut
				}
				return 0
			}
			if slow {
				w.apple.first = func(r *http.Request) (int, string) {
					if lost && r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/buildUploads/") {
						return http.StatusOK, `{"data":{"type":"buildUploads","id":"up-0","attributes":{"state":{"state":"AWAITING_UPLOAD"}}}}`
					}
					return 0, ""
				}
			}
			w.turn(w.s)
			w.stands(Uploading, "", "We try again")
			parts := w.apple.counted(sending)
			w.later(time.Minute)
			w.turn(w.pod())
			w.stands(Checking, "", "")
			w.counted(map[string]int{reserving: 1, sending: parts})
		})
	}
}

func TestWhatAppleRefuses(t *testing.T) {
	agreement := refusalOf("FORBIDDEN.REQUIRED_AGREEMENTS_MISSING_OR_EXPIRED", "A required agreement is missing or has expired.")
	for name, c := range map[string]struct {
		before func(w *world)
		apple  func(u *atApple) // when it has the file
		why    Reason
		words  string
	}{
		"no such app": {before: func(w *world) { delete(w.apple.apps, "org.example.Demo") }, why: noSuchApp, words: "no app with the identifier org.example.Demo"},
		"the number is used": {before: func(w *world) {
			w.apple.uploads = append(w.apple.uploads, &atApple{app: "4711", version: "1.2", build: "57", state: complete, parts: map[int][]byte{}})
		}, why: versionUsed, words: "Raise the build number"},
		"no agreement": {before: func(w *world) {
			w.apple.first = func(*http.Request) (int, string) { return http.StatusForbidden, agreement }
		}, why: agreementMissing, words: "The Account Holder accepts it"},
		"the key is revoked": {before: func(w *world) { delete(w.apple.keys, anID) }, why: keyRefused, words: "revoked"},
		"the key may not": {before: func(w *world) {
			w.apple.first = func(r *http.Request) (int, string) {
				if r.Method == http.MethodPost {
					return http.StatusForbidden, refusalOf("FORBIDDEN_ERROR", "The API key in use does not allow this request")
				}
				return 0, ""
			}
		}, why: keyRefused, words: "the role Developer"},
		"something else": {before: func(w *world) {
			w.apple.first = func(r *http.Request) (int, string) {
				if r.Method == http.MethodPost {
					return http.StatusConflict, refusalOf("ENTITY_ERROR.ATTRIBUTE.INVALID", "The version is not right.")
				}
				return 0, ""
			}
		}, why: appleRefused, words: "Apple says: It is not possible. The version is not right."},
		"the file is bad": {apple: func(u *atApple) {
			u.state, u.errors = broken, []remark{{"90713", "Missing Info.plist value.\nAdd CFBundleIconName."}}
		}, why: appleRefused, words: "Apple says: Missing Info.plist value. Add CFBundleIconName."},
		"the number is used, says Apple": {apple: func(u *atApple) { u.state, u.errors = broken, []remark{{"90189", "Redundant Binary Upload."}} }, why: versionUsed, words: "Raise the build number"},
		"the version is closed":          {apple: func(u *atApple) { u.state, u.errors = broken, []remark{{"90186", "Invalid Pre-Release Train."}} }, why: versionClosed, words: "Raise the version"},
		"it was ended there":             {apple: func(u *atApple) { u.state, u.stands = complete, "EXPIRED" }, why: withdrawn, words: "not open for testing"},
		"it cannot be processed":         {apple: func(u *atApple) { u.state, u.stands = complete, "PROCESSING_EXCEPTION" }, why: appleRefused, words: "Apple does not take"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.giveKey()
			w.send(aBuild)
			if c.before != nil {
				c.before(w)
			}
			w.turn(w.s)
			if c.apple != nil {
				w.stands(Checking, "", "")
				w.apple.set(0, c.apple)
				w.later(time.Minute)
				w.turn(w.s)
			}
			if u := w.stands(Failed, c.why, c.words); strings.ContainsAny(u.Message+u.AppleSays, "\n") {
				t.Errorf("more than one line: %q", u.Message)
			}
		})
	}
}

// Our first word that the file is whole never arrives, and Apple refuses the second: that looks like a lost answer, and is none.
func TestAppleNeverTookOurWord(t *testing.T) {
	w := newWorld(t)
	w.giveKey()
	w.send(aBuild)
	w.apple.first = func(r *http.Request) (int, string) {
		if r.Method != http.MethodPatch {
			return 0, ""
		}
		if w.apple.count[committing] == 1 {
			return cut, ""
		}
		return http.StatusConflict, refusalOf("STATE_ERROR", "Not now.")
	}
	w.turn(w.s)
	w.later(time.Minute)
	w.turn(w.s)
	w.later(unheard - time.Minute)
	w.turn(w.s)
	w.stands(Checking, "", "")
	w.later(longestWait)
	w.turn(w.s)
	w.stands(Failed, notTaken, "Send the app again")

	w.apple.first = nil
	w.send(aBuild)
	w.turn(w.s)
	w.stands(Checking, "", "")
	w.counted(map[string]int{reserving: 2})
}

func TestAfterARefusalItBeginsAgain(t *testing.T) {
	w := newWorld(t)
	w.giveKey()
	w.send(aBuild)
	w.turn(w.s)
	w.apple.set(0, func(u *atApple) { u.state = broken })
	w.later(time.Minute)
	w.turn(w.s)
	w.stands(Failed, appleRefused, "")
	if u := w.send(aBuild); u.State != Uploading || u.BytesSent != 0 {
		t.Fatalf("%+v", u)
	}
	w.turn(w.s)
	w.stands(Checking, "", "")
	w.counted(map[string]int{reserving: 2, committing: 2})
}

func TestAppleIsAwayForLong(t *testing.T) {
	w := newWorld(t)
	w.giveKey()
	w.send(aBuild)
	w.apple.first = func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/part/0/1") {
			return http.StatusServiceUnavailable, ""
		}
		return 0, ""
	}
	for n := 0; w.now().EndedAt == nil; n++ {
		if n > mostTries {
			t.Fatal("it never ends")
		}
		w.later(longestWait)
		w.turn(w.s)
	}
	w.stands(Failed, appleAway, "what Apple has already is not sent twice")
	w.apple.first = nil
	w.send(aBuild)
	w.turn(w.s)
	w.stands(Checking, "", "")
	if n := w.apple.counted(reserving); n != 1 {
		t.Errorf("%d reservations", n)
	}

	// A part that Apple never takes ends, too, although each new place takes the first one.
	w = newWorld(t)
	w.giveKey()
	w.send(aBuild)
	w.apple.first = func(r *http.Request) (int, string) {
		if strings.HasPrefix(r.URL.Path, "/part/") && strings.HasSuffix(r.URL.Path, "/1") {
			return http.StatusForbidden, ""
		}
		return 0, ""
	}
	for range mostTries {
		w.later(longestWait)
		w.turn(w.s)
	}
	w.stands(Failed, appleAway, "")
}

func TestAppleNeverFinishes(t *testing.T) {
	w := newWorld(t)
	w.giveKey()
	w.send(aBuild)
	w.turn(w.s)
	looks := 0
	for ; w.now().EndedAt == nil; looks++ {
		w.later(longestWait)
		w.turn(w.s)
	}
	w.stands(Failed, appleSlow, "Look in App Store Connect")
	if looks < 200 || looks > 400 {
		t.Errorf("%d looks", looks)
	}
	// The person looks again later, and Apple has finished.
	w.apple.set(0, func(u *atApple) { u.state, u.stands = complete, "IN_BETA_TESTING" })
	w.send(aBuild)
	w.turn(w.s)
	w.later(time.Minute)
	w.turn(w.s)
	w.stands(Ready, "", "")
	w.counted(map[string]int{reserving: 1, committing: 1})
}

// A key that may upload and may not see testers, or Apple says nothing yet. A question may be open then, so it is not ready.
func TestThroughWithoutAWordAboutTesters(t *testing.T) {
	w := newWorld(t)
	w.giveKey()
	w.send(aBuild)
	w.turn(w.s)
	w.apple.set(0, func(u *atApple) { u.state = complete })
	w.apple.first = func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/buildBetaDetail") {
			return http.StatusForbidden, refusalOf("FORBIDDEN_ERROR", "No.")
		}
		return 0, ""
	}
	w.later(time.Minute)
	w.turn(w.s)
	w.stands(Checking, "", "")
	w.later(silent)
	w.turn(w.s)
	u := w.stands(Question, testersUnseen, "whether your app uses encryption, answer it")
	if !strings.Contains(u.Message, "in App Store Connect, at this build under TestFlight") {
		t.Errorf("it does not say where: %q", u.Message)
	}
	w.later(time.Hour)
	w.turn(w.s)
	w.stands(Question, testersUnseen, "")
	w.apple.first = nil
	w.later(time.Hour)
	w.turn(w.s)
	w.stands(Checking, "", "Apple is checking it")
	w.apple.set(0, func(u *atApple) { u.stands = "READY_FOR_BETA_TESTING" })
	w.later(time.Hour)
	w.turn(w.s)
	w.stands(Ready, "", "")
}

// oddly lets Apple answer like this, once or always, when it is asked what ends with path.
func (w *world) oddly(path string, always bool, status int, body string) {
	done := false
	w.apple.first = func(r *http.Request) (int, string) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, path) && (always || !done) {
			done = true
			return status, body
		}
		return 0, ""
	}
}

var (
	unknownThere  = refusalOf("NOT_FOUND", "There is no resource with this id.")
	notAuthorized = refusalOf("NOT_AUTHORIZED", "Authentication credentials are missing or invalid.")
	needsPapers   = refusalOf("FORBIDDEN.REQUIRED_AGREEMENTS_MISSING_OR_EXPIRED", "A required agreement is missing or has expired.")
)

const anUpload, testersOf = "/v1/buildUploads/up-0", "/buildBetaDetail"

func TestAnOpenQuestionIsNeverReady(t *testing.T) {
	for name, answer := range map[string]struct {
		status int
		body   string
	}{
		"refused": {http.StatusNotFound, unknownThere},
		"empty":   {http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"build-0","attributes":{}}}`},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.giveKey()
			w.send(aBuild)
			w.turn(w.s)
			w.apple.set(0, func(u *atApple) { u.state, u.stands = complete, "MISSING_EXPORT_COMPLIANCE" })
			w.later(time.Minute)
			w.turn(w.s)
			w.stands(Question, encryptionAsked, "Answer it in App Store Connect, at this build under TestFlight")
			w.oddly(testersOf, true, answer.status, answer.body)
			for range 20 {
				w.later(silent)
				w.turn(w.s)
				w.stands(Question, encryptionAsked, "")
			}
			w.apple.first = nil
			w.apple.set(0, func(u *atApple) { u.stands = "IN_BETA_TESTING" }) // the person has answered
			w.later(silent)
			w.turn(w.s)
			w.stands(Ready, "", "")
		})
	}
}

// Apple, or something in between, says once what it does not mean.
func TestOneOddAnswerEndsNothing(t *testing.T) {
	for name, odd := range map[string]struct {
		path   string
		status int
		body   string
	}{
		"not there":                        {anUpload, http.StatusNotFound, unknownThere},
		"not you":                          {anUpload, http.StatusUnauthorized, notAuthorized},
		"not you, without a word":          {anUpload, http.StatusUnauthorized, ""},
		"no agreement":                     {anUpload, http.StatusForbidden, needsPapers},
		"a page of something in between":   {anUpload, http.StatusForbidden, "<html>Access Denied</html>"},
		"somewhere else":                   {anUpload, http.StatusFound, ""},
		"not changed":                      {anUpload, http.StatusNotModified, ""},
		"no agreement, about testers":      {testersOf, http.StatusForbidden, needsPapers},
		"not there, about testers":         {testersOf, http.StatusNotFound, unknownThere},
		"a page in between, about testers": {testersOf, http.StatusForbidden, "<html>Access Denied</html>"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.giveKey()
			w.send(aBuild)
			w.turn(w.s)
			w.apple.set(0, func(u *atApple) { u.state = complete })
			for range 3 * mostRefusals { // each time a good one comes between
				w.oddly(odd.path, false, odd.status, odd.body)
				for range 2 {
					w.later(longestWait)
					w.turn(w.s)
					w.stands(Checking, "", "Apple is checking it")
				}
			}
			w.apple.set(0, func(u *atApple) { u.stands = "READY_FOR_BETA_TESTING" })
			w.later(longestWait)
			w.turn(w.s)
			w.stands(Ready, "", "")
			w.counted(map[string]int{reserving: 1, committing: 1})
		})
	}
}

// The same when nobody has heard yet that Apple has the file: it is not sent a second time for that.
func TestOneOddAnswerAfterALostOneSendsNothingTwice(t *testing.T) {
	for name, odd := range map[string]struct {
		status int
		body   string
	}{"not there": {http.StatusNotFound, unknownThere}, "not you": {http.StatusUnauthorized, notAuthorized}} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.giveKey()
			w.send(aBuild)
			w.apple.after = func(r *http.Request) int {
				if r.Method == http.MethodPatch {
					return cut
				}
				return 0
			}
			w.turn(w.s)
			w.oddly(anUpload, false, odd.status, odd.body)
			w.later(time.Minute)
			w.turn(w.s)
			w.stands(Uploading, "", "We try again")
			w.later(time.Minute)
			w.turn(w.s)
			w.stands(Checking, "", "Apple is checking it")
			w.counted(map[string]int{reserving: 1, committing: 1})
		})
	}
}

func TestANoThatStaysEndsIt(t *testing.T) {
	for name, c := range map[string]struct {
		path   string
		status int
		body   string
		why    Reason
		words  string
	}{
		"not there":                   {anUpload, http.StatusNotFound, unknownThere, notShown, "Apple does not tell us any more how Version 1.2 (57) stands. Look in App Store Connect"},
		"the key is revoked":          {anUpload, http.StatusUnauthorized, notAuthorized, keyRefused, "Apple has the app, and we can no longer see how it stands, because Apple does not take your key any more"},
		"no agreement":                {anUpload, http.StatusForbidden, needsPapers, agreementMissing, "The Account Holder accepts it"},
		"no agreement, about testers": {testersOf, http.StatusForbidden, needsPapers, agreementMissing, "The Account Holder accepts it"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.giveKey()
			w.send(aBuild)
			w.turn(w.s)
			w.apple.set(0, func(u *atApple) { u.state = complete })
			w.oddly(c.path, true, c.status, c.body)
			began, looks := w.at, 0
			for ; w.now().EndedAt == nil && looks <= mostRefusals; w.later(time.Second) {
				if w.turn(w.s) {
					looks++
				}
			}
			w.stands(Failed, c.why, c.words)
			if took := w.at.Sub(began); looks != mostRefusals || took < 5*time.Minute || took > 10*time.Minute {
				t.Errorf("%d looks in %s", looks, took)
			}
			// Nothing is lost: whoever sends it again finds it at Apple.
			w.apple.first = nil
			w.apple.set(0, func(u *atApple) { u.stands = "IN_BETA_TESTING" })
			w.send(aBuild)
			w.turn(w.s)
			w.later(time.Minute)
			w.turn(w.s)
			w.stands(Ready, "", "")
			w.counted(map[string]int{reserving: 1, committing: 1})
		})
	}
}

func TestNobodyIsThereWhileAppleChecks(t *testing.T) {
	w := newWorld(t)
	w.giveKey()
	w.send(aBuild)
	w.turn(w.s)
	w.oddly(anUpload, true, http.StatusFound, "")
	began := w.at
	for w.now().EndedAt == nil && w.at.Sub(began) < 2*appleTakes {
		w.later(longestWait)
		w.turn(w.s)
	}
	w.stands(Failed, appleAway, "Apple has the app, and we can no longer see how it stands, because Apple did not answer for a long time")
	if took := w.at.Sub(began); took < appleTakes {
		t.Errorf("it has ended after %s", took)
	}
}

// What a person reads when it stops around the moment in which Apple hears that the file is whole.
func TestAppleHasTheAppOnlyWhenItSaysSo(t *testing.T) {
	refuses := func(body string) func(*world) {
		return func(w *world) {
			w.apple.first = func(r *http.Request) (int, string) {
				if r.Method == http.MethodPatch {
					return http.StatusForbidden, body
				}
				return 0, ""
			}
		}
	}
	for name, c := range map[string]struct {
		apple func(w *world)
		turns int
		then  func(w *world) error
		why   Reason
		words string
	}{
		"Apple refuses it, for an agreement": {refuses(needsPapers), 1, nil, agreementMissing, "The upload has stopped, because an agreement"},
		"Apple refuses it, for the key":      {refuses(refusalOf("FORBIDDEN_ERROR", "No.")), 1, nil, keyRefused, "The upload has stopped, because Apple does not take your key"},
		"it never arrives": {func(w *world) {
			w.apple.first = func(r *http.Request) (int, string) {
				if r.Method == http.MethodPatch {
					return cut, ""
				}
				return 0, ""
			}
		}, mostTries, nil, appleAway, "Apple may have the app already, and we cannot see how it stands, because Apple did not answer"},
		"it does not arrive, and then Apple refuses it": {func(w *world) {
			w.apple.first = func(r *http.Request) (int, string) {
				if r.Method != http.MethodPatch {
					return 0, ""
				}
				if w.apple.count[committing] == 1 {
					return cut, ""
				}
				return http.StatusConflict, refusalOf("STATE_ERROR", "Not now.")
			}
		}, 3, func(w *world) error {
			w.stands(Checking, "", "wait until Apple says that it has it")
			return w.s.RemoveKey(w.Context(), oneSpace)
		}, keyGone, "Apple may have the app already"},
		"Apple has taken it": {func(*world) {}, 1, func(w *world) error { return w.s.RemoveKey(w.Context(), oneSpace) }, keyGone, "Apple has the app, and we can no longer see how it stands, because your Apple key was deleted"},
		"its answer was lost": {func(w *world) {
			w.apple.after = func(r *http.Request) int {
				if r.Method == http.MethodPatch {
					return cut
				}
				return 0
			}
		}, 2, func(w *world) error { return w.s.RemoveKey(w.Context(), oneSpace) }, keyGone, "Apple has the app, and"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.giveKey()
			w.send(aBuild)
			c.apple(w)
			for range c.turns {
				w.turn(w.s)
				w.later(longestWait)
			}
			if c.then != nil {
				if err := c.then(w); err != nil {
					t.Fatal(err)
				}
			}
			w.stands(Failed, c.why, c.words)
			w.apple.first, w.apple.after = nil, nil
			w.giveKey()
			w.send(aBuild)
			w.turn(w.s)
			w.stands(Checking, "", "Apple is checking it")
			w.counted(map[string]int{reserving: 1, sending: len(w.apple.uploads[0].parts)})
		})
	}
}

func TestTheKeyIsTakenAwayInTheMiddle(t *testing.T) {
	for name, c := range map[string]struct {
		do   func(w *world) error
		left bool // the upload is still on the page
		why  Reason
	}{
		"deleted": {func(w *world) error { return w.s.RemoveKey(t.Context(), oneSpace) }, true, keyGone},
		"replaced": {func(w *world) error {
			return w.replaceKey()
		}, true, keyGone},
		"the person goes":    {func(w *world) error { return w.s.tables.EndPerson(t.Context(), strings.ToUpper(person)) }, true, senderGone},
		"the workspace goes": {func(w *world) error { return w.s.tables.EndWorkspace(t.Context(), oneSpace) }, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.giveKey()
			w.send(aBuild)
			var failed error
			w.apple.after = func(r *http.Request) int { return 0 }
			w.apple.first = func(r *http.Request) (int, string) {
				if strings.HasSuffix(r.URL.Path, "/part/0/1") {
					failed = c.do(w)
				}
				return 0, ""
			}
			w.turn(w.s)
			if failed != nil {
				t.Fatal(failed)
			}
			w.counted(map[string]int{committing: 0, sending: 2})
			all, err := w.s.Uploads(t.Context(), oneSpace, aBuild)
			if err != nil || (len(all) == 1) != c.left {
				t.Fatalf("%+v, %v", all, err)
			}
			if c.left && (all[0].State != Failed || all[0].Reason != c.why && all[0].Reason != keyGone) {
				t.Errorf("%+v", all[0])
			}
			w.later(time.Hour)
			if w.turn(w.s) {
				t.Error("it goes on")
			}
			var keys int
			if err := w.pool.QueryRow(t.Context(), `SELECT count(*) FROM build_gateway_apple_keys WHERE key_id = $1`, anID).Scan(&keys); err != nil || keys != 0 {
				t.Errorf("%d keys are left, %v", keys, err)
			}
		})
	}
}

func TestWhatAPersonLeavesBehind(t *testing.T) {
	w := newWorld(t)
	w.giveKey()
	w.send(aBuild)
	w.turn(w.s)
	w.apple.set(0, func(u *atApple) { u.state, u.stands = complete, "READY_FOR_BETA_TESTING" })
	w.later(time.Minute)
	w.turn(w.s)
	if err := w.s.tables.EndPerson(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	if k, err := w.s.Key(t.Context(), oneSpace); err != nil || k == nil {
		t.Fatalf("nobody has gone, and the key has: %v", err)
	}
	if err := w.s.tables.EndPerson(t.Context(), person); err != nil {
		t.Fatal(err)
	}
	if k, err := w.s.Key(t.Context(), oneSpace); err != nil || k != nil {
		t.Errorf("the key stays: %+v, %v", k, err)
	}
	w.stands(Ready, "", "")
	var named int
	if err := w.pool.QueryRow(t.Context(), `SELECT count(*) FROM build_gateway_testflight WHERE user_id <> ''`).Scan(&named); err != nil || named != 0 {
		t.Errorf("%d uploads name the person, %v", named, err)
	}
	if err := w.s.tables.Tidy(t.Context(), w.at.Add(keptFor+time.Hour)); err != nil {
		t.Fatal(err)
	}
	if all, err := w.s.Uploads(t.Context(), oneSpace, aBuild); err != nil || len(all) != 0 {
		t.Errorf("an old one stays: %+v, %v", all, err)
	}
}

func (w *world) hasKey(want string) {
	w.Helper()
	k, err := w.s.Key(w.Context(), oneSpace)
	if err != nil || (k == nil) != (want == "") || k != nil && k.KeyID != want {
		w.Errorf("the key is %+v, %v; want %q", k, err, want)
	}
}

// Apple takes some seconds to say whether a key is good. What happens to the key in them holds.
func TestAKeyThatGoesWhileAppleIsAskedStaysAway(t *testing.T) {
	for name, c := range map[string]struct {
		meanwhile func(w *world) error
		err       func(error) bool
		left      string
	}{
		"it is deleted": {func(w *world) error { return w.s.RemoveKey(w.Context(), oneSpace) },
			func(err error) bool { return code(err) == KeyChanged }, ""},
		"it is replaced": {(*world).replaceKey, func(err error) bool { return code(err) == KeyChanged }, "ZZZZZ12345"},
		"the person deletes the account": {func(w *world) error {
			return errors.Join(w.store.Close(w.Context(), person), w.s.tables.EndPerson(w.Context(), person))
		}, func(err error) bool { return errors.Is(err, builds.ErrWorkspaceClosed) }, ""},
		"the workspace is closed": {func(w *world) error {
			return errors.Join(w.store.Close(w.Context(), oneSpace), w.s.tables.EndWorkspace(w.Context(), oneSpace))
		}, func(err error) bool { return errors.Is(err, builds.ErrWorkspaceClosed) }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.giveKey()
			var failed error
			w.apple.first = func(*http.Request) (int, string) { failed = c.meanwhile(w); return 0, "" }
			_, err := w.s.SetKey(t.Context(), oneSpace, person, w.key)
			if failed != nil {
				t.Fatal(failed)
			}
			if !c.err(err) {
				t.Errorf("SetKey says %v", err)
			}
			w.hasKey(c.left)
		})
	}

	t.Run("there was none, and somebody else is faster", func(t *testing.T) {
		w := newWorld(t)
		w.apple.first = func(*http.Request) (int, string) {
			if err := w.replaceKey(); err != nil {
				t.Error(err)
			}
			return 0, ""
		}
		if _, err := w.s.SetKey(t.Context(), oneSpace, person, w.key); code(err) != KeyChanged {
			t.Errorf("SetKey says %v", err)
		}
		w.hasKey("ZZZZZ12345")
	})
}

// The older image writes down that an account is closed, and knows nothing of our tables.
func TestWhatAnOlderImageLeavesOfAClosedAccountGoes(t *testing.T) {
	for name, c := range map[string]struct {
		gone string
		left bool // the upload is still on the page
	}{"a workspace": {oneSpace, false}, "a person in the workspace of somebody else": {person, true}} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.giveKey()
			w.send(aBuild)
			w.turn(w.s)
			if err := w.s.tables.Tidy(t.Context(), w.at); err != nil {
				t.Fatal(err)
			}
			w.hasKey(anID)
			w.stands(Checking, "", "")
			if err := w.store.Close(t.Context(), strings.ToUpper(c.gone)); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := w.s.tables.Tidy(t.Context(), w.at); err != nil {
					t.Fatal(err)
				}
			}
			w.hasKey("")
			all, err := w.s.Uploads(t.Context(), oneSpace, aBuild)
			if err != nil || (len(all) == 1) != c.left || c.left && all[0].State != Failed {
				t.Errorf("%+v, %v", all, err)
			}
			var named int
			if err := w.pool.QueryRow(t.Context(), `SELECT count(*) FROM build_gateway_testflight WHERE user_id <> ''`).Scan(&named); err != nil || named != 0 {
				t.Errorf("%d uploads name the person, %v", named, err)
			}
		})
	}
}

func TestAClosedWorkspaceTakesNoKeyAndSendsNothing(t *testing.T) {
	w := newWorld(t)
	w.giveKey()
	if err := w.store.Close(t.Context(), oneSpace); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.SetKey(t.Context(), oneSpace, person, w.key); !errors.Is(err, builds.ErrWorkspaceClosed) {
		t.Errorf("a key: %v", err)
	}
	if _, err := w.s.Send(t.Context(), oneSpace, person, aBuild, ""); !errors.Is(err, builds.ErrWorkspaceClosed) {
		t.Errorf("an app: %v", err)
	}
}

func TestAKeyThatAppleDoesNotTakeIsNotKept(t *testing.T) {
	w := newWorld(t)
	w.giveKey()
	text, _ := newP8(t)
	other, err := NewKey("ZZZZZ12345", anIssuer, text)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.SetKey(t.Context(), oneSpace, person, other); code(err) != KeyRefused {
		t.Errorf("one that Apple does not know: %v", err)
	}
	w.apple.first = func(*http.Request) (int, string) { return http.StatusServiceUnavailable, "" }
	if _, err := w.s.SetKey(t.Context(), oneSpace, person, w.key); !errors.Is(err, ErrAway) {
		t.Errorf("Apple is away: %v", err)
	}
	w.apple.first = func(r *http.Request) (int, string) { <-r.Context().Done(); return cut, "" }
	w.s.check = 50 * time.Millisecond
	if _, err := w.s.SetKey(t.Context(), oneSpace, person, w.key); !errors.Is(err, ErrAway) {
		t.Errorf("Apple takes its time: %v", err)
	}
	if k, err := w.s.Key(t.Context(), oneSpace); err != nil || k.KeyID != anID {
		t.Errorf("the one before is gone: %+v, %v", k, err)
	}
}

func TestOnePodAtATime(t *testing.T) {
	w := newWorld(t)
	w.giveKey()
	w.send(aBuild)
	ctx := t.Context()
	one, err := w.s.tables.claim(ctx, "one", w.at)
	if err != nil || one == nil {
		t.Fatal(err)
	}
	if two, err := w.s.tables.claim(ctx, "two", w.at.Add(leaseLasts-time.Second)); err != nil || two != nil {
		t.Fatalf("two have it: %v", err)
	}
	w.later(leaseLasts + time.Second)
	if err := w.s.tables.extend(ctx, one, w.at); err != nil { // nobody else has taken it
		t.Fatal(err)
	}
	w.later(leaseLasts + time.Second)
	two, err := w.s.tables.claim(ctx, "two", w.at)
	if err != nil || two == nil {
		t.Fatal(err)
	}
	if err := w.s.tables.extend(ctx, one, w.at); !errors.Is(err, errLost) {
		t.Errorf("the first one still has it: %v", err)
	}
	// The first one was only slow. It tells Apple nothing any more.
	w.s.work(ctx, one)
	w.counted(map[string]int{sending: 0, committing: 0})
	w.s.work(ctx, two)
	w.stands(Checking, "", "")
}

// An upload lasts longer than a lease, so its worker has to say that it is still there, and has to stop when it is not its own.
func TestAWorkerHoldsItsLease(t *testing.T) {
	w := newWorld(t)
	w.at = time.Now()
	w.s.now, w.s.beat = time.Now, 5*time.Millisecond
	w.giveKey()
	w.send(aBuild)
	until := func() (at time.Time) {
		if err := w.pool.QueryRow(t.Context(), `SELECT busy_until FROM build_gateway_testflight`).Scan(&at); err != nil {
			t.Error(err)
		}
		return at
	}
	held, stopped := false, false
	w.apple.first = func(r *http.Request) (int, string) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/part/0/0"):
			before := until()
			for range 500 {
				if held = until().After(before); held {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		case strings.HasSuffix(r.URL.Path, "/part/0/1"):
			_, _ = io.Copy(io.Discard, r.Body) // only then the server hears that the other side has gone
			if err := w.s.RemoveKey(t.Context(), oneSpace); err != nil {
				t.Error(err)
			}
			select {
			case <-r.Context().Done():
				stopped = true
			case <-time.After(10 * time.Second):
			}
		}
		return 0, ""
	}
	if j, err := w.s.tables.claim(t.Context(), "a lease", time.Now()); err != nil || j == nil {
		t.Fatal(err)
	} else {
		w.s.work(t.Context(), j)
	}
	w.stands(Failed, keyGone, "was deleted or replaced here")
	w.counted(map[string]int{sending: 2, committing: 0})
	// Read after counted, which waits for the last answer.
	if !held || !stopped {
		t.Errorf("held: %v; stopped in the middle of a part: %v", held, stopped)
	}
}

// What Apple may say when an upload goes on that was cut.
func TestGoingOnWithOneThatWasCut(t *testing.T) {
	for name, c := range map[string]struct {
		lostAnswer bool // the cut was at the end, not at the third part
		before     func(w *world)
		state      State
		why        Reason
		places     int
	}{
		"Apple has given it up":     {before: func(w *world) { w.apple.set(0, func(u *atApple) { u.state = broken }) }, state: Checking, places: 2},
		"it is in another account":  {before: func(w *world) { w.apple.set(0, func(u *atApple) { u.gone = true }) }, state: Checking, places: 2},
		"Apple cuts it another way": {before: func(w *world) { w.apple.set(0, func(u *atApple) { u.cutInto = 700 }) }, state: Checking, places: 1},
		"the key was revoked":       {before: func(w *world) { delete(w.apple.keys, anID) }, state: Failed, why: keyRefused, places: 1},
		"whole, and Apple refuses it": {true, func(w *world) {
			w.apple.set(0, func(u *atApple) { u.state, u.errors = broken, []remark{{"90189", "No."}} })
		}, Failed, versionUsed, 1},
		"whole, and in another one":    {true, func(w *world) { w.apple.set(0, func(u *atApple) { u.gone = true }) }, Checking, "", 2},
		"whole, and Apple is finished": {true, func(w *world) { w.apple.set(0, func(u *atApple) { u.state = complete }) }, Checking, "", 1},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.giveKey()
			w.send(aBuild)
			w.apple.after = func(r *http.Request) int {
				if c.lostAnswer && r.Method == http.MethodPatch {
					return cut
				}
				return 0
			}
			w.apple.first = func(r *http.Request) (int, string) {
				if !c.lostAnswer && strings.HasSuffix(r.URL.Path, "/part/0/2") {
					return cut, ""
				}
				return 0, ""
			}
			w.turn(w.s)
			w.stands(Uploading, "", "We try again")
			w.apple.first, w.apple.after = nil, nil
			c.before(w)
			for range mostRefusals { // Apple has to stay with its no when the whole file may be there
				w.later(longestWait)
				w.turn(w.s)
			}
			w.stands(c.state, c.why, "")
			w.counted(map[string]int{reserving: c.places})
			if last := c.places - 1; c.state == Checking && !bytes.Equal(w.apple.content(last), w.app) {
				t.Error("Apple has something else than the app")
			}
		})
	}
}

func TestNotTooManyAtOnce(t *testing.T) {
	w := newWorld(t)
	w.giveKey()
	ids := []string{aBuild}
	for _, end := range []string{"b2", "b3", "b4"} {
		id := strings.TrimSuffix(aBuild, "b1") + end
		w.build(id, "1.2", "6"+end[1:])
		ids = append(ids, id)
	}
	for _, id := range ids[:mostOpen] {
		w.send(id)
	}
	if _, err := w.s.Send(t.Context(), oneSpace, person, ids[3], ""); code(err) != TooMany {
		t.Errorf("one more: %v", err)
	}
	w.send(aBuild) // the same one is no other one
	w.turn(w.s)
	w.send(ids[3])
}

func TestItRunsByItself(t *testing.T) {
	w := newWorld(t)
	w.at = time.Now()
	w.giveKey()
	w.s.Run(t.Context())
	w.send(aBuild)
	for range 100 {
		if w.now().State == Checking {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	w.stands(Checking, "", "")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	w.s.Close(ctx)
	if ctx.Err() != nil {
		t.Error("it does not stop")
	}
}

// What is refused before anything is written down.
func TestWhatIsNoAppForTestFlight(t *testing.T) {
	w := newWorld(t)
	w.giveKey()
	put := func(file []byte) func(*builds.Build) {
		return func(b *builds.Build) {
			if err := w.shelf.files.Put(t.Context(), "another", "", bytes.NewReader(file)); err != nil {
				t.Fatal(err)
			}
			b.Artifacts = []builds.Artifact{{Name: "Demo.ipa", Key: "another", SizeBytes: int64(len(file))}}
		}
	}
	for name, c := range map[string]struct {
		change func(b *builds.Build)
		file   string
		want   string
	}{
		"for Android":        {func(b *builds.Build) { b.Platform = builds.PlatformAndroid }, "", NoApp},
		"still running":      {func(b *builds.Build) { b.Status = builds.StatusRunning }, "", NotFinished},
		"failed":             {func(b *builds.Build) { b.Status = builds.StatusFailed }, "", NotFinished},
		"on any Mac":         {func(b *builds.Build) { b.HasSecrets = false }, "", NotTrusted},
		"no app at all":      {func(b *builds.Build) { b.Artifacts = nil }, "", NoApp},
		"no such file":       {func(*builds.Build) {}, "Other.ipa", NoApp},
		"no .ipa":            {func(b *builds.Build) { b.Artifacts[0].Name = "Demo.zip" }, "Demo.zip", NoApp},
		"two apps":           {func(b *builds.Build) { b.Artifacts = append(b.Artifacts, builds.Artifact{Name: "Other.ipa"}) }, "", SeveralApps},
		"not signed":         {put(apptest.StoreApp("org.example.Demo", "1.2", "57", nil, map[string][]byte{"embedded.mobileprovision": nil})), "", NotForStore},
		"for single iPhones": {put(apptest.StoreApp("org.example.Demo", "1.2", "57", []string{"ProvisionedDevices", "<array/>"}, nil)), "", NotForStore},
		"something else":     {put([]byte("no zip")), "", NoApp},
	} {
		good := *w.shelf.builds[aBuild]
		changed := good
		changed.Artifacts = append([]builds.Artifact(nil), good.Artifacts...)
		c.change(&changed)
		w.shelf.builds[aBuild] = &changed
		_, err := w.s.Send(t.Context(), oneSpace, person, aBuild, c.file)
		if p, ok := errors.AsType[*Problem](err); !ok || p.Code != c.want || !strings.HasSuffix(p.Message, ".") {
			t.Errorf("%s: %v", name, err)
		}
		w.shelf.builds[aBuild] = &good
	}
	if _, err := w.s.Send(t.Context(), otherSpace, person, aBuild, ""); !errors.Is(err, builds.ErrNotFound) {
		t.Errorf("the build of somebody else: %v", err)
	}
	if _, err := w.s.Uploads(t.Context(), otherSpace, aBuild); !errors.Is(err, builds.ErrNotFound) {
		t.Errorf("the uploads of somebody else: %v", err)
	}
	if w.turn(w.s) {
		t.Error("something was written down")
	}
}
