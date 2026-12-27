package phones

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
)

// The data of a phone, between two openings and while it runs (docs/contracts/phones-v1). The machine fetches it before
// the phone starts, and saves it every few minutes and once more at the end.
//
// A save is a file of its own that nobody ever changes; the row of the phone says which one counts. First the file is
// in the store, then that row changes, in one step that looks once more whether the opening is still the newest one
// (compare-and-set with the number of the opening as fencing number). So a save that breaks off changes nothing, and
// an old machine cannot save over what a newer one has saved. The version before is kept. What no row
// names any more, sweepData deletes.

// Data is where and how the data of phones is kept.
type Data struct {
	Storage s3artifact.Storage
	// Secret is random text, of which the key comes that all keys of phones are wrapped with. Without it nobody can ever
	// read again what was saved, so it is no other key's, and never changes.
	Secret string
	// URL is this service for the machines, https://host.
	URL string
	// Platforms are those whose phones keep their data.
	Platforms []string
	// Most is how many bytes all phones together may have in the store. 0: the default.
	Most int64
	// Share is how many of them those of one workspace may have. 0: the default.
	Share int64
}

// shares are how much all phones may have, those of one workspace, and one package. A phone keeps two packages, so the largest has
// half of a share. And a workspace gets above its share with the phones that it has open (begin), so its share is a small part of
// all: else a few customers could close the door for all others.
func (d *Data) shares() (all, workspace, one int64) {
	all = cmp.Or(d.Most, mostStored)
	workspace = min(cmp.Or(d.Share, mostShare), all/2)
	return all, workspace, min(workspace/2, mostEver)
}

const (
	// mostStored fits beside the files of builds into a bucket of 6 GiB.
	mostStored = 1000 << 20
	mostShare  = 500 << 20
	// mostEver is the largest package of all: from the line of a home it takes seven minutes.
	mostEver = 1 << 30
	// saveEvery is how often a phone is saved while somebody uses it. So much is lost when its Mac vanishes.
	saveEvery = 5 * time.Minute
	// saveLimit bounds one transfer.
	saveLimit = 30 * time.Minute
	// silent is when a file that does not count, and that nobody has touched, is what a stopped pod has left.
	silent = 5 * time.Minute
	// Each transfer holds 8 MiB of memory.
	parallelSaves, savesPerSpace = 6, 3
)

var touchEvery = 30 * time.Second // a test shortens it

// Refusals for the machine. The words are those of the contract.
var (
	ErrKey          = &demos.Refusal{Code: "bad_key", Text: "the phone, the opening or the key is not that one, or the opening is over"}
	ErrKeySpent     = &demos.Refusal{Code: "key_spent", Text: "another program has begun with this key"}
	ErrSavedAlready = &demos.Refusal{Code: "saved_already", Text: "this opening has saved, so it fetches nothing any more"}
	ErrOldSave      = &demos.Refusal{Code: "old_save", Text: "a save with this number or a later one is there already"}
	ErrNotNewest    = &demos.Refusal{Code: "not_newest", Text: "the phone was opened again since then"}
	ErrGone         = &demos.Refusal{Code: "phone_gone", Text: "the phone was deleted"}
	ErrNoData       = &demos.Refusal{Code: "no_data", Text: "there is nothing to fetch"}
	ErrTooLarge     = &demos.Refusal{Code: "too_large", Text: "the package is larger than a phone's data may be"}
	ErrChecksum     = &demos.Refusal{Code: "checksum_mismatch", Text: "the package is not the one of this checksum"}
	ErrBrokeOff     = &demos.Refusal{Code: "transfer_broke_off", Text: "the package did not come whole, or came too slowly"}
	ErrHeader       = &demos.Refusal{Code: "invalid_header", Text: "a header is missing or not as the contract says"}
	ErrBody         = &demos.Refusal{Code: "invalid_body", Text: "the body is not as the contract says"}
	ErrLength       = &demos.Refusal{Code: "length_required", Text: "the package needs a Content-Length"}
	ErrStoreFull    = &demos.Refusal{Code: "store_full", Text: "there is no room for the data of phones at the moment"}
	ErrStoreAway    = &demos.Refusal{Code: "store_unavailable", Text: "the store for the data of phones does not work at the moment"}
	ErrManySaves    = &demos.Refusal{Code: "busy", Text: "too many phones are being saved at this moment"}
)

// Refusals for the owner.
var (
	// ErrDataAway: rather no phone than an empty one.
	ErrDataAway   = &demos.Refusal{Code: "data_unavailable", Text: "the data of this phone cannot be reached at the moment; it is safe, and nothing starts without it"}
	ErrUnreadable = &demos.Refusal{Code: "data_unreadable", Text: "what was saved last cannot be read; choose the version before, or try the same one again"}
	ErrNoVersion  = &demos.Refusal{Code: "no_such_version", Text: "this version of the phone's data is not there"}
	ErrMuchKept   = &demos.Refusal{Code: "too_much_kept", Text: "the phones of this workspace keep too much data; delete one first"}
)

// What a machine says when the end of its opening is in no save.
const (
	unreadable  = "unreadable"
	otherSystem = "other_system"
	// cutOff is our word for a machine that has vanished without any.
	cutOff = "cut_off"
)

var whys = map[string]bool{"": true, "too_large": true, "not_sent": true, "not_packed": true, unreadable: true, otherSystem: true}

const dataSchema = `
CREATE TABLE IF NOT EXISTS build_gateway_phone_openings (
    phone_id     TEXT NOT NULL,
    number       BIGINT NOT NULL,
    demo_id      TEXT NOT NULL,
    key_sha256   BYTEA,                     -- of the key that the machine has made itself. NULL: it has not begun
    with_version BIGINT NOT NULL DEFAULT 0, -- that it began with. 0: with nothing
    last_save    BIGINT NOT NULL DEFAULT 0, -- the number of its last save, what was in it, and which version it became
    last_sha256  BYTEA,
    last_version BIGINT NOT NULL DEFAULT 0,
    done_at      TIMESTAMPTZ,
    why          TEXT NOT NULL DEFAULT '',  -- its end is in no save
    PRIMARY KEY (phone_id, number)
);
CREATE TABLE IF NOT EXISTS build_gateway_phone_files (
    place            TEXT PRIMARY KEY,      -- in the store
    phone_id         TEXT NOT NULL,
    workspace_id     TEXT NOT NULL,
    bytes            BIGINT NOT NULL,       -- in the store
    touched_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    dying            BOOLEAN NOT NULL DEFAULT FALSE, -- it is being deleted, and can never count
    version          BIGINT,                -- NULL: it is on its way
    recipe           TEXT NOT NULL,
    platform_version TEXT NOT NULL,
    size             BIGINT NOT NULL,       -- of the package
    sha256           BYTEA NOT NULL,
    saved_at         TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_build_gateway_phone_files_version ON build_gateway_phone_files (phone_id, version) WHERE version IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_build_gateway_phone_files_phone ON build_gateway_phone_files (phone_id);
`

// Fits says whether the settings are those that the last phones were saved with. If not, nothing may be kept with them: some
// phones would need these then, and some the old ones. And with another store every phone would look damaged. A store that has
// the mark of this key is the right one, also when it has nothing of what the database names: then that was set back.
func (s *Service) Fits(ctx context.Context) error {
	if s.files == nil {
		return nil
	}
	found, err := s.pool.Query(ctx, `
SELECT p.id, p.data_key, f.place FROM build_gateway_phones p JOIN build_gateway_phone_files f ON f.phone_id = p.id AND f.version = p.version
 ORDER BY f.saved_at DESC LIMIT 10`)
	if err != nil {
		return err
	}
	type saved struct {
		Phone string
		Key   []byte
		Place string
	}
	last, err := pgx.CollectRows(found, pgx.RowToStructByPos[saved])
	if err != nil {
		return err
	}
	for _, p := range last {
		if _, err := s.wrap.open(p.Phone, p.Key); err != nil {
			return err
		}
	}
	marked, err := s.has(ctx, s.wrap.mark)
	some := len(last) == 0
	for _, p := range last {
		if some || err != nil {
			break
		}
		some, err = s.has(ctx, p.Place)
	}
	switch {
	case err != nil:
		return nil // it is away at the moment, and says nothing about what it has
	case !some && !marked:
		return errors.New("phones: the store has nothing of what was saved last; is it another one than before?")
	case !some:
		s.log.ErrorContext(ctx, "the store of the phones has nothing of what the database names as saved last; was the database set back?")
	case !marked:
		if err := s.files.Put(ctx, s.wrap.mark, "text/plain", strings.NewReader("Here lies the data of phones.\n")); err != nil {
			s.log.WarnContext(ctx, "the store of the phones has no mark yet, the next start tries again", "err", err)
		}
	}
	return nil
}

// has says whether the store has a file at this place.
func (s *Service) has(ctx context.Context, place string) (bool, error) {
	f, _, err := s.files.Open(ctx, place)
	if errors.Is(err, s3artifact.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, f.Close()
}

// keeps says whether a phone of this platform that stays has its data kept.
func (s *Service) keeps(platform string) bool { return s.files != nil && s.kept[platform] }

func (s *Service) platformsKept() []string { return platforms(s.keeps) }

func platforms(are func(string) bool) []string {
	some := []string{}
	for _, p := range []string{builds.PlatformAndroid, builds.PlatformIOS} {
		if are(p) {
			some = append(some, p)
		}
	}
	return some
}

// opening is one opening, with what its phone says at the same moment.
type opening struct {
	demo                      string
	key                       []byte
	with, lastSave, lastValue int64
	lastSum                   []byte
	done                      bool
	why                       string

	number, newest    int64
	gone              bool
	workspace         string
	version, versions int64
	wrapped           []byte
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// look reads an opening. ErrKey: there is none, or no phone.
func look(ctx context.Context, q querier, phone string, number int64) (*opening, error) {
	o := &opening{number: number}
	err := q.QueryRow(ctx, `
SELECT o.demo_id, o.key_sha256, o.with_version, o.last_save, o.last_sha256, o.last_version, o.done_at IS NOT NULL, o.why,
       p.opening, COALESCE(p.deleted_at < now() - $3::interval, FALSE), p.workspace_id, p.version, p.versions, p.data_key
  FROM build_gateway_phone_openings o JOIN build_gateway_phones p ON p.id = o.phone_id
 WHERE o.phone_id = $1 AND o.number = $2`, phone, number, KeepDeleted).Scan(&o.demo, &o.key, &o.with, &o.lastSave, &o.lastSum, &o.lastValue, &o.done, &o.why,
		&o.newest, &o.gone, &o.workspace, &o.version, &o.versions, &o.wrapped)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrKey
	}
	return o, err
}

// lookLocked is look while nobody else changes the phone, its openings or which of its files count. Two statements: what
// one that waits for a lock reads beside the locked row is from before it waited.
func lookLocked(ctx context.Context, tx pgx.Tx, phone string, number int64) (*opening, error) {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM build_gateway_phones WHERE id = $1 FOR UPDATE`, phone); err != nil {
		return nil, err
	}
	return look(ctx, tx, phone, number)
}

func sameKey(key string, hash []byte) bool {
	sum := sha256.Sum256([]byte(key))
	return len(hash) == len(sum) && subtle.ConstantTimeCompare(sum[:], hash) == 1
}

// may says whether whoever shows this key may still do something for this opening.
func (o *opening) may(key string) error {
	switch {
	case !sameKey(key, o.key):
		return ErrKey
	case o.gone:
		return ErrGone
	case o.number != o.newest:
		return ErrNotNewest
	case o.done:
		return ErrKey
	}
	return nil
}

// Package says what one version of the data is. Only the program of the machine knows what is in it.
type Package struct {
	Version int64     `json:"version"`
	Recipe  string    `json:"recipe"`
	System  string    `json:"platform_version"`
	Size    int64     `json:"size"`
	SHA256  string    `json:"sha256"`
	SavedAt time.Time `json:"saved_at"`

	place string
	bytes int64 // in the store
}

// packageOf reads one version of a phone.
func packageOf(ctx context.Context, q querier, phone string, version int64) (*Package, error) {
	p := &Package{Version: version}
	var sum []byte
	err := q.QueryRow(ctx, `
SELECT recipe, platform_version, size, sha256, saved_at, place, bytes FROM build_gateway_phone_files
 WHERE phone_id = $1 AND version = $2 AND NOT dying`, phone, version).Scan(&p.Recipe, &p.System, &p.Size, &sum, &p.SavedAt, &p.place, &p.bytes)
	p.SHA256 = hex.EncodeToString(sum)
	return p, err
}

// begin is what is done for the data when the phone is opened, in the transaction of that. It returns where the
// machine finds the data, "" for a phone whose data is not kept.
func (s *Service) begin(ctx context.Context, tx pgx.Tx, id, demo string, c Choice) (string, error) {
	var stays bool
	var platform, workspace string
	var before, number, version, previous int64
	var wrapped []byte
	err := tx.QueryRow(ctx, `
UPDATE build_gateway_phones SET opening = opening + 1, demo_id = $2, opened_at = now()
 WHERE id = $1 AND deleted_at IS NULL AND (stays OR opening = 0)
RETURNING stays, platform, workspace_id, opening - 1, opening, version, version_before, data_key`, id, demo).
		Scan(&stays, &platform, &workspace, &before, &number, &version, &previous, &wrapped)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNoPhone // since it was read it was deleted, or the one opening of a temporary one is over
	}
	if err != nil || !stays {
		return "", err
	}
	if !s.keeps(platform) {
		if version != 0 {
			return "", ErrDataAway
		}
		return "", nil
	}
	if wrapped != nil {
		if _, err := s.wrap.open(id, wrapped); err != nil {
			s.log.ErrorContext(ctx, "a phone is not opened, because its data cannot be read", "phone_id", id, "err", err)
			return "", ErrDataAway
		}
	}
	var why string
	err = tx.QueryRow(ctx, `SELECT why FROM build_gateway_phone_openings WHERE phone_id = $1 AND number = $2`, id, before).Scan(&why)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	switch {
	case c.Version == 0 && why == unreadable:
		return "", ErrUnreadable
	case c.Version == 0 || c.Version == version:
	case c.Version != previous || why != unreadable:
		return "", ErrNoVersion
	default:
		// He has chosen the version before. The other one stays beside it until the next save.
		if _, err := tx.Exec(ctx, `UPDATE build_gateway_phones SET version = version_before, version_before = version WHERE id = $1`, id); err != nil {
			return "", err
		}
	}
	// What is saved is taken above this limit too: it may cost comfort, never data. Then he has to delete a phone first.
	var kept int64
	if err := tx.QueryRow(ctx, `
SELECT COALESCE(sum(f.bytes), 0) FROM build_gateway_phone_files f JOIN build_gateway_phones p ON p.id = f.phone_id
 WHERE p.workspace_id = $1 AND p.deleted_at IS NULL AND f.version IN (p.version, p.version_before)`, workspace).Scan(&kept); err != nil {
		return "", err
	}
	if kept > s.share {
		return "", ErrMuchKept
	}
	// When there is no room for one more save like the last one, whatever he does in it would be lost, whoever has filled the store.
	var all, last int64
	if err := tx.QueryRow(ctx, `
SELECT COALESCE(sum(bytes), 0), COALESCE(sum(bytes) FILTER (WHERE phone_id = $1 AND version = (SELECT version FROM build_gateway_phones WHERE id = $1)), 0)
  FROM build_gateway_phone_files`, id).Scan(&all, &last); err != nil {
		return "", err
	}
	if all+max(last, sealedSize(1)) > s.most {
		s.log.ErrorContext(ctx, "the store for the data of phones is full, so a phone is not opened", "phone_id", id, "used_mb", all>>20, "limit_mb", s.most>>20)
		return "", ErrStoreFull
	}
	_, err = tx.Exec(ctx, `INSERT INTO build_gateway_phone_openings (phone_id, number, demo_id) VALUES ($1, $2, $3)`, id, number, demo)
	return s.dataURL + "/v1/phones/" + id + "/openings/" + strconv.FormatInt(number, 10), err
}

// Begun is the answer to a machine that begins.
type Begun struct {
	Opening   int64    `json:"opening"`
	Data      *Package `json:"data"` // nil: the phone starts empty
	SaveEvery int      `json:"save_every_seconds"`
	EndWithin int      `json:"end_within_seconds"`
	MostBytes int64    `json:"most_bytes"`
}

// Begin lets a program begin with an opening: once with the key of the order, and then with its own one, of which own is the
// SHA-256. The same call again gives the same answer. From now on the order of the opening goes on after the end of the
// visit, until the program is Done.
func (s *Service) Begin(ctx context.Context, phone string, number int64, key string, own []byte) (*Begun, error) {
	o, err := look(ctx, s.pool, phone, number)
	if err != nil {
		return nil, err
	}
	answer := &Begun{Opening: number, SaveEvery: int(saveEvery.Seconds()), EndWithin: int(s.demos.SaveWithin().Seconds()), MostBytes: s.each}
	err = s.demos.WithMachine(ctx, o.demo, func(tx pgx.Tx, m *demos.Machine) error {
		if !sameKey(key, m.Key) {
			return ErrKey
		}
		o, err := lookLocked(ctx, tx, phone, number)
		switch {
		case err != nil:
			return err
		case o.gone:
			return ErrGone
		case o.number != o.newest:
			return ErrNotNewest
		case o.done, o.key == nil && m.Ended:
			return ErrKey
		case o.key != nil && subtle.ConstantTimeCompare(o.key, own) != 1:
			return ErrKeySpent
		case o.lastSave > 0:
			return ErrSavedAlready
		case o.key == nil:
			o.with, m.Saves = o.version, true
			if _, err := tx.Exec(ctx, `
UPDATE build_gateway_phone_openings SET key_sha256 = $3, with_version = $4 WHERE phone_id = $1 AND number = $2`, phone, number, own, o.with); err != nil {
				return err
			}
		}
		if o.with == 0 {
			return nil // nothing was ever saved, and only then does it hear so
		}
		answer.Data, err = packageOf(ctx, tx, phone, o.with)
		if err != nil {
			return fmt.Errorf("version %d of phone %s: %w", o.with, phone, err)
		}
		return nil
	})
	if errors.Is(err, demos.ErrNoDemo) {
		err = ErrKey
	}
	if err != nil {
		return nil, err
	}
	return answer, nil
}

// Fetch gives the data that the opening began with. The caller closes it. What is damaged in the store gives an error in
// the middle, and the owner hears of it.
func (s *Service) Fetch(ctx context.Context, phone string, number int64, key string) (*Package, io.ReadCloser, error) {
	o, err := look(ctx, s.pool, phone, number)
	if err == nil {
		err = o.may(key)
	}
	switch {
	case err != nil:
		return nil, nil, err
	case o.lastSave > 0:
		return nil, nil, ErrSavedAlready
	case o.with == 0, o.why == unreadable:
		return nil, nil, ErrNoData
	}
	p, err := packageOf(ctx, s.pool, phone, o.with)
	if err != nil {
		return nil, nil, err
	}
	dataKey, err := s.wrap.open(phone, o.wrapped)
	if err != nil {
		return nil, nil, s.away(ctx, phone, err)
	}
	damaged := func(err error) error {
		if !errors.Is(err, errDamaged) && !errors.Is(err, s3artifact.ErrNotFound) {
			return s.away(ctx, phone, err)
		}
		s.log.ErrorContext(ctx, "the data of a phone is damaged in the store", "phone_id", phone, "version", p.Version, "place", p.place, "err", err)
		if _, err := s.pool.Exec(context.WithoutCancel(ctx), `
UPDATE build_gateway_phone_openings SET why = $3 WHERE phone_id = $1 AND number = $2 AND last_save = 0`, phone, number, unreadable); err != nil {
			return err
		}
		return ErrNoData
	}
	file, size, err := s.files.Open(ctx, p.place)
	if err != nil {
		return nil, nil, damaged(err)
	}
	if size != p.bytes {
		err = fmt.Errorf("%w: it has %d bytes, not %d", errDamaged, size, p.bytes)
	}
	var plain io.Reader
	if err == nil {
		plain, err = opened(dataKey, p.place, file)
	}
	if err == nil {
		// The first piece, before the answer has begun: a file that is not ours at all is refused in words.
		ahead := bufio.NewReaderSize(plain, pieceSize)
		_, err = ahead.Peek(1)
		plain = ahead
	}
	if err != nil {
		return nil, nil, errors.Join(damaged(err), file.Close())
	}
	return p, fetched{plain, file, damaged}, nil
}

type fetched struct {
	io.Reader
	io.Closer
	damaged func(error) error
}

func (f fetched) Read(p []byte) (int, error) {
	n, err := f.Reader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		err = f.damaged(err)
	}
	return n, err
}

// away writes down why the data cannot be reached, and returns what others may read about that.
func (s *Service) away(ctx context.Context, phone string, why error) error {
	s.log.ErrorContext(ctx, "the data of a phone cannot be reached", "phone_id", phone, "err", why)
	return ErrStoreAway
}

// has says whether this save is there already. The same number with something else in it, or an older one, is refused. So is
// every save of a machine that could not get the data: it would come over it before its owner has chosen.
func (o *opening) has(number int64, sum []byte) (bool, error) {
	switch {
	case o.why == unreadable:
		return false, ErrUnreadable
	case number > o.lastSave:
		return false, nil
	case number == o.lastSave && subtle.ConstantTimeCompare(sum, o.lastSum) == 1:
		return true, nil
	}
	return false, ErrOldSave
}

// Incoming is a package on its way in.
type Incoming struct {
	// Number counts the saves of this opening.
	Number              int64
	Recipe, System, Sum string // Sum is the SHA-256 in hex
	Size                int64
}

// Save takes the data of a phone, and returns which version it is. Nothing counts before all of it is in the store and the
// opening is still the newest.
func (s *Service) Save(ctx context.Context, phone string, number int64, key string, in Incoming, body io.Reader) (int64, error) {
	o, err := look(ctx, s.pool, phone, number)
	if err == nil {
		err = o.may(key)
	}
	if err != nil {
		return 0, err
	}
	sum, _ := hex.DecodeString(in.Sum) // Check looks at it
	from, err := builds.Check(body, in.Sum, in.Size)
	if err != nil {
		return 0, ErrHeader
	}
	if in.Size > s.each {
		return 0, ErrTooLarge
	}
	if !s.places.Take(o.workspace) {
		return 0, ErrManySaves
	}
	defer s.places.Release(o.workspace)

	place := "phones/" + phone + "/" + rand.Text()
	var there bool
	var dataKey []byte
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if o, err = lookLocked(ctx, tx, phone, number); err != nil {
			return err
		}
		if err := o.may(key); err != nil {
			return err
		}
		if there, err = o.has(in.Number, sum); there || err != nil {
			return err
		}
		if dataKey, err = s.keyOf(ctx, tx, phone, o.wrapped); err != nil {
			return err
		}
		return s.reserve(ctx, tx, phone, o.workspace, place, in, sum)
	})
	if err != nil {
		return 0, err
	}
	if there {
		// The answer was lost. Whoever sends hears nothing before he has sent all of it.
		_, _ = io.Copy(io.Discard, from)
		return o.lastValue, nil
	}

	// If the machine goes away, the context of the request ends, but the store has to be told to drop what it has got.
	long, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveLimit)
	defer cancel()
	stop := s.alive(place)
	defer stop()
	if err := s.store(long, phone, dataKey, place, in.Size, from); err != nil {
		s.drop(long, place)
		return 0, err
	}
	version, err := s.count(long, phone, number, key, in, sum, place)
	var no *demos.Refusal
	switch {
	case errors.As(err, &no):
		s.drop(long, place) // it can never count
		return 0, err
	case err != nil:
		return 0, err // perhaps it counts all the same: then the next try hears so, else sweepData deletes it
	}
	s.log.InfoContext(ctx, "phone saved", "phone_id", phone, "opening", number, "save", in.Number, "version", version, "bytes", in.Size)
	return version, nil
}

// keyOf gives the key of a phone, and makes it for the first save. The phone is locked.
func (s *Service) keyOf(ctx context.Context, tx pgx.Tx, phone string, wrapped []byte) ([]byte, error) {
	if wrapped != nil {
		key, err := s.wrap.open(phone, wrapped)
		if err != nil {
			return nil, s.away(ctx, phone, err)
		}
		return key, nil
	}
	key, wrapped := s.wrap.newKey(phone)
	_, err := tx.Exec(ctx, `UPDATE build_gateway_phones SET data_key = $2 WHERE id = $1`, phone, wrapped)
	return key, err
}

// reserve counts the file before its first byte comes. What else of this phone is on its way is an earlier try of the same machine
// that has broken off, whether we know it already or not.
func (s *Service) reserve(ctx context.Context, tx pgx.Tx, phone, workspace, place string, in Incoming, sum []byte) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('phone-files', 0))`); err != nil {
		return err
	}
	var all int64
	if err := tx.QueryRow(ctx, `
SELECT COALESCE(sum(bytes), 0) FROM build_gateway_phone_files WHERE NOT (phone_id = $1 AND version IS NULL)`, phone).Scan(&all); err != nil {
		return err
	}
	bytes := sealedSize(in.Size)
	switch {
	case all+bytes > s.most:
		s.log.ErrorContext(ctx, "the store for the data of phones is full, so a phone is not saved", "phone_id", phone, "used_mb", all>>20, "limit_mb", s.most>>20)
		return ErrStoreFull
	case all+bytes > s.most/10*8:
		s.log.WarnContext(ctx, "the store for the data of phones is nearly full", "used_mb", (all+bytes)>>20, "limit_mb", s.most>>20)
	}
	_, err := tx.Exec(ctx, `
INSERT INTO build_gateway_phone_files (place, phone_id, workspace_id, bytes, recipe, platform_version, size, sha256) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		place, phone, workspace, bytes, in.Recipe, in.System, in.Size, sum)
	return err
}

// store brings the package into the store. After an error nothing of it is there.
func (s *Service) store(ctx context.Context, phone string, key []byte, place string, size int64, from *builds.Checked) error {
	file, err := sealed(key, place, from)
	if err != nil {
		return err
	}
	err = s.files.Put(ctx, place, "application/octet-stream", file)
	switch no := from.Refused(); {
	case errors.Is(no, builds.ErrChecksum):
		return ErrChecksum
	case no != nil:
		return ErrBrokeOff
	case errors.Is(err, s3artifact.ErrFull):
		s.log.ErrorContext(ctx, "the object store takes nothing more, although there should be room for the data of phones", "err", err)
		return ErrStoreFull
	case err != nil:
		return s.away(ctx, phone, err)
	case !from.Whole() || from.Size() != size:
		return s.away(ctx, phone, errors.New("the store took only a part of a package"))
	}
	return nil
}

// count makes the file the newest version of its phone.
func (s *Service) count(ctx context.Context, phone string, number int64, key string, in Incoming, sum []byte, place string) (version int64, err error) {
	return version, pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		o, err := lookLocked(ctx, tx, phone, number)
		if err != nil {
			return err
		}
		if err := o.may(key); err != nil {
			return err
		}
		if there, err := o.has(in.Number, sum); err != nil {
			return err
		} else if there {
			version = o.lastValue // the same package came twice at a time; sweepData takes this one
			return nil
		}
		version = o.versions + 1
		tag, err := tx.Exec(ctx, `
UPDATE build_gateway_phone_files SET version = $2, saved_at = now() WHERE place = $1 AND version IS NULL AND NOT dying`, place, version)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrBrokeOff // for so long did nothing come that sweepData has taken it
		}
		if _, err := tx.Exec(ctx, `
UPDATE build_gateway_phones SET version_before = version, version = $2, versions = $2 WHERE id = $1`, phone, version); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
UPDATE build_gateway_phone_openings SET last_save = $3, last_sha256 = $4, last_version = $5 WHERE phone_id = $1 AND number = $2`,
			phone, number, in.Number, sum, version)
		return err
	})
}

// alive says until stop is called that a file is on its way, so that no pod takes it for one that a stopped pod has left.
func (s *Service) alive(place string) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	tick := time.NewTicker(touchEvery)
	go func() {
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if _, err := s.pool.Exec(ctx, `UPDATE build_gateway_phone_files SET touched_at = now() WHERE place = $1`, place); err != nil && ctx.Err() == nil {
					s.log.WarnContext(ctx, "a save could not be marked as alive", "place", place, "err", err)
				}
			}
		}
	}()
	return cancel
}

// Done takes the word of a machine that its phone is off, and that nothing more comes. why says that the end of the opening is in
// no save, and apps what happened to an app of the phone (demos.AppsDone). The owner may open the phone again at once.
func (s *Service) Done(ctx context.Context, phone string, number int64, key string, last int64, why string, apps map[string]string) error {
	if last < 0 || !whys[why] {
		return ErrBody
	}
	o, err := look(ctx, s.pool, phone, number)
	if err != nil {
		return err
	}
	var let []string
	err = s.demos.WithMachine(ctx, o.demo, func(tx pgx.Tx, m *demos.Machine) error {
		// Once without the lock of the phone: that comes after the one of its apps, as everywhere.
		if o, err = look(ctx, tx, phone, number); err != nil {
			return err
		}
		if o.done && sameKey(key, o.key) {
			return nil // the answer was lost
		}
		if err := o.may(key); err != nil {
			return err
		}
		if let, err = s.demos.AppsDone(ctx, tx, m, apps, s.oldest(ctx, phone, true)); err != nil {
			return err
		}
		if o, err = lookLocked(ctx, tx, phone, number); err != nil {
			return err
		}
		if err := o.may(key); err != nil {
			return err
		}
		m.Saves = false
		_, err := tx.Exec(ctx, `
UPDATE build_gateway_phone_openings SET done_at = now(), why = CASE WHEN $3 = '' THEN why ELSE $3 END WHERE phone_id = $1 AND number = $2`, phone, number, why)
		return err
	})
	if errors.Is(err, demos.ErrNoDemo) {
		err = ErrKey
	}
	if err != nil || o.done {
		return err
	}
	for _, build := range let {
		if err := s.demos.KeepApp(ctx, build); err != nil && !errors.Is(err, demos.ErrAppGone) {
			s.log.WarnContext(ctx, "the file of a removed app is kept too long", "phone_id", phone, "build_id", build, "err", err)
		}
	}
	switch {
	case why == unreadable, why == otherSystem:
		s.log.ErrorContext(ctx, "a phone could not be opened with its data", "phone_id", phone, "opening", number, "why", why, "version", o.with)
	case why != "":
		s.log.WarnContext(ctx, "the end of an opening is in no save", "phone_id", phone, "opening", number, "why", why)
	case last != o.lastSave:
		s.log.ErrorContext(ctx, "a machine and we do not agree about its last save", "phone_id", phone, "opening", number, "its", last, "ours", o.lastSave)
	}
	return nil
}

// Came takes the word of the machine about its apps, once they are on the phone: refused are those that the phone did not take, and why.
func (s *Service) Came(ctx context.Context, phone string, number int64, key string, refused map[string]string) error {
	o, err := look(ctx, s.pool, phone, number)
	if err != nil {
		return err
	}
	err = s.demos.WithMachine(ctx, o.demo, func(tx pgx.Tx, m *demos.Machine) error {
		// Without the lock of the phone, as in Done. Whoever is not the newest any more changes nothing: it says which builds it means.
		if o, err = look(ctx, tx, phone, number); err != nil {
			return err
		}
		if err := o.may(key); err != nil {
			return err
		}
		return s.demos.AppsCame(ctx, tx, m, refused, s.oldest(ctx, phone, true))
	})
	if errors.Is(err, demos.ErrNoDemo) {
		err = ErrKey
	}
	return err
}

// drop deletes the file of a save that was refused, so nothing else will ever make it count. What does not work now
// sweepData does. The file goes first, also when sweepData has taken its row already.
func (s *Service) drop(ctx context.Context, place string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sweepWait)
	defer cancel()
	err := s.files.DeletePrefix(ctx, place)
	if err == nil {
		_, err = s.pool.Exec(ctx, `DELETE FROM build_gateway_phone_files WHERE place = $1 AND version IS NULL`, place)
	}
	if err != nil {
		s.log.WarnContext(ctx, "a file of a phone is not deleted yet", "place", place, "err", err)
	}
}

// sweepData deletes what no row names any more: older versions, the files of phones that are gone, and what a stopped pod has
// left. A file is marked first, while its phone is locked: from then on it cannot count any more.
func (s *Service) sweepData(ctx context.Context) error {
	if s.files == nil {
		return nil
	}
	found, err := s.pool.Query(ctx, `
SELECT f.phone_id, f.place FROM build_gateway_phone_files f LEFT JOIN build_gateway_phones p ON p.id = f.phone_id
 WHERE f.dying OR p.id IS NULL OR f.version NOT IN (p.version, p.version_before) OR f.version IS NULL AND f.touched_at < now() - $1::interval
 ORDER BY f.touched_at LIMIT 1000`, silent)
	if err != nil {
		return err
	}
	type file struct{ Phone, Place string }
	due, err := pgx.CollectRows(found, pgx.RowToStructByPos[file])
	if err != nil {
		return err
	}
	var failed error
	for _, f := range due {
		if ctx.Err() != nil {
			return errors.Join(failed, ctx.Err())
		}
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			var version, before int64
			err := tx.QueryRow(ctx, `SELECT version, version_before FROM build_gateway_phones WHERE id = $1 FOR UPDATE`, f.Phone).Scan(&version, &before)
			gone := errors.Is(err, pgx.ErrNoRows)
			if err != nil && !gone {
				return err
			}
			_, err = tx.Exec(ctx, `
UPDATE build_gateway_phone_files SET dying = TRUE
 WHERE place = $1 AND ($2 OR version NOT IN ($3, $4) OR version IS NULL AND touched_at < now() - $5::interval)`, f.Place, gone, version, before, silent)
			return err
		})
		if err == nil {
			err = s.remove(ctx, f.Place)
		}
		failed = errors.Join(failed, err)
	}
	return failed
}

// remove deletes a file that is marked.
func (s *Service) remove(ctx context.Context, place string) error {
	var dying bool
	err := s.pool.QueryRow(ctx, `SELECT dying FROM build_gateway_phone_files WHERE place = $1`, place).Scan(&dying)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !dying {
		return nil // another pod was first, or it counts by now
	}
	if err == nil {
		err = s.files.DeletePrefix(ctx, place)
	}
	if err != nil {
		return fmt.Errorf("delete %s: %w", place, err)
	}
	_, err = s.pool.Exec(ctx, `DELETE FROM build_gateway_phone_files WHERE place = $1 AND dying`, place)
	return err
}
