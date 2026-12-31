package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// A computer that is set up again has a new key, and it is still the same one for its owner (#1075).
//
// The program sends a mark of the hardware when it pairs. Among the machines of ONE owner, and only in a pairing with
// one of his codes, the same mark lets the new program go on with the entry that is there. What belongs to the
// computer and its owner stays: the id, the name, the history, what it has earned, what he has set on the website, his
// pause with it, that an administrator has stopped it (Provider.Held), and its limit (Provider.OnlyKinds).
// What belongs to the program that was there ends: its key, each yes that was given at the computer, and the yes of
// ioGrid to private apps. All of this ends for what comes after: what that program had done by then stays as good as it
// was, see programBefore.
//
// Two computers can have one mark, for example two copies of one disk. So this happens without a question only where
// nothing speaks against it, see sameComputer. In every other case, and for a computer without a mark, its owner is
// asked, see SameAs.

// HardwareMark is the mark as a program has sent it: a hash over the number of the hardware. It shows itself in no
// log and in no answer, and it is not stored: see of.
type HardwareMark string

var markForm = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ReadHardwareMark reads what a program has sent. Whatever does not look like a mark is none: it must not stand in the
// way of a pairing.
func ReadHardwareMark(s string) HardwareMark {
	if !markForm.MatchString(s) {
		return ""
	}
	return HardwareMark(s)
}

// String, GoString and MarshalText keep it out of whatever is printed.
func (m HardwareMark) String() string {
	if m == "" {
		return "no mark"
	}
	return "a mark"
}

func (m HardwareMark) GoString() string             { return m.String() }
func (m HardwareMark) MarshalText() ([]byte, error) { return []byte(m.String()), nil }

// of is what is stored: the mark, bound to its owner. So the entries of two owners never show that they are one computer.
func (m HardwareMark) of(owner string) []byte {
	if m == "" {
		return nil
	}
	sum := sha256.Sum256([]byte("iogrid computer of an owner 1\n" + owner + "\n" + string(m)))
	return sum[:]
}

const (
	// speaks is how long a program that runs is silent at most. It says something every five seconds, and when it
	// has lost us it waits up to a minute before it comes again (daemon/crates/transport/src/lib.rs).
	speaks = 90 * time.Second
	// silent is how long a machine has not been heard when its owner is asked about it.
	silent = 5 * time.Minute
	// changesOver is how long the program from before may still speak after the new one is there. One that speaks
	// later runs next to the new one: these are two computers.
	changesOver = 2 * time.Minute

	// bySetUp stands in an audit entry where else the administrator stands, and SetUpAgain is the reason: the mark was
	// for the program that was there before. The website has words of its own for this reason
	// (web/src/lib/home/macs.ts).
	bySetUp    = "setup"
	SetUpAgain = "it was set up again, so ioGrid has to look at it once more"
)

// ErrAnotherComputer is returned when an owner says that two machines are one, and both are at work.
var ErrAnotherComputer = errors.New("store: the machine from before is still at work")

// lastPairing tells when a machine was paired last, and whether another owner has an entry with the same key.
type lastPairing func(q *Provider) (at time.Time, elsewhere bool, err error)

// programBefore is a program that had an entry until the computer was set up again. What it has done by EndedAt was
// done by a computer that ioGrid had looked at, or not, and that does not change any more.
type programBefore struct {
	Key     []byte    `json:"key"`
	EndedAt time.Time `json:"ended_at"`
	// TrustedFrom is since when it was trusted when it ended (Provider.Trusted); zero: it was not.
	TrustedFrom time.Time `json:"trusted_from"`
	// Earned: what had been earned until then was good to be paid (Store.Earns).
	Earned bool `json:"earned"`
}

// Period is a time in which a machine was a trusted one: what was begun and finished in it stays good.
type Period struct {
	From  time.Time `json:"from"`
	Until time.Time `json:"until"`
}

// TrustedBefore are the times in which programs from before were trusted. A no of ioGrid ends them, and so does the
// owner who removes the machine; that it was set up again does not.
func (p *Provider) TrustedBefore() (out []Period) {
	for _, b := range p.before {
		if !b.TrustedFrom.IsZero() && !p.Stopped() {
			out = append(out, Period{From: b.TrustedFrom, Until: b.EndedAt})
		}
	}
	return out
}

// EarnedUntil says until when all that the machine has earned is good to be paid, although Earns says no now: it was
// good when the program ended that had earned it. Zero: nothing is.
func (p *Provider) EarnedUntil() (at time.Time) {
	for _, b := range p.before {
		if b.Earned && !p.Stopped() && b.EndedAt.After(at) {
			at = b.EndedAt
		}
	}
	return at
}

func withoutTrust(before []programBefore) []programBefore {
	out := slices.Clone(before)
	for i := range out {
		out[i].TrustedFrom = time.Time{}
	}
	return out
}

// ends is what stays known of the program that has p now, when it ends at now.
func ends(p *Provider, earned bool, now time.Time) []programBefore {
	b := programBefore{Key: p.PublicKey, EndedAt: now, Earned: earned}
	if p.Trusted() {
		b.TrustedFrom = p.BuildTrust.At
	}
	return append(slices.Clone(p.before), b)
}

// sameComputer finds the entry with which p goes on without a question: the same hardware, set up again. nil: there is
// none, and maybeSame says of which one the owner is asked.
//
// Nothing may speak against it, for a copy of a disk has the same mark, and to take the entry of a computer that works
// throws it out:
//
//   - It is the only entry of the owner with this mark, also among those that he has removed. One that he has removed
//     comes back like this, as it does with its old key: the website has promised him that.
//   - It has the name that the computer says.
//   - It is silent. Whoever was only paired, and has never spoken since, is silent: of two pairings at once one entry
//     is left.
//   - Nobody knows of a second computer: its owner has never said no to this question, and no old key was heard next to
//     the new one (OldKeySeen).
//   - Its key is not at another owner too: who may ask for the check of that key is read from its entries
//     (ErrPairedAway).
//
// Where one of them is stopped by ioGrid, the computer stays stopped: ErrBlocked, as for its old key.
func sameComputer(p *Provider, owned []*Provider, now time.Time, last lastPairing) (*Provider, error) {
	if len(p.mark) == 0 {
		return nil, nil
	}
	var it *Provider
	only := true
	for _, q := range owned {
		if !bytes.Equal(q.mark, p.mark) {
			continue
		}
		if q.Stopped() {
			return nil, ErrBlocked
		}
		only, it = it == nil, q
	}
	if it == nil || !only || it.twoComputers || it.had(p.PublicKey) || !sameName(p, it) {
		return nil, nil
	}
	at, elsewhere, err := last(it)
	if err != nil {
		return nil, err
	}
	if elsewhere || !it.Removed() && it.LastSeenAt.After(at) && now.Sub(it.LastSeenAt) < speaks {
		return nil, nil
	}
	return it, nil
}

func (m *memStore) StoppedComputer(_ context.Context, ownerUserID string, publicKey []byte, mark HardwareMark) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	stopped := false
	for _, q := range m.providers {
		if q.OwnerUserID == ownerUserID && bytes.Equal(q.PublicKey, publicKey) {
			return false, nil
		}
		stopped = stopped || mark != "" && q.OwnerUserID == ownerUserID && bytes.Equal(q.mark, mark.of(ownerUserID)) && q.Stopped()
	}
	return stopped, nil
}

func (p *pgStore) StoppedComputer(ctx context.Context, ownerUserID string, publicKey []byte, mark HardwareMark) (stopped bool, err error) {
	owner, err := parseUUID("ownerUserID", ownerUserID)
	if err != nil || mark == "" {
		return false, err
	}
	err = p.pool.QueryRow(ctx, `
		SELECT COALESCE(bool_or(computer_mark = $3 AND status IN ('suspended', 'deactivated')) AND NOT bool_or(public_key = $2), FALSE)
		  FROM providers WHERE owner_user_id = $1`, owner, publicKey, mark.of(owner.String())).Scan(&stopped)
	if err != nil {
		return false, fmt.Errorf("look for a stopped machine with this mark: %w", err)
	}
	return stopped, nil
}

// had reports whether an earlier program of this entry had the key.
func (p *Provider) had(key []byte) bool {
	return slices.ContainsFunc(p.before, func(b programBefore) bool { return bytes.Equal(b.Key, key) })
}

// besides is for a new entry p next to others with its mark: what the page has said about an old key is done with it.
func besides(p *Provider, owned []*Provider) {
	for _, q := range owned {
		if len(p.mark) > 0 && bytes.Equal(q.mark, p.mark) {
			q.oldKeySeenAt = time.Time{}
		}
	}
}

// setUpAgain takes from p what belonged to the program that was there before, and returns the audit entries. was is
// the entry until now, p the one that goes on, and earned what Earns said of was.
func setUpAgain(p, was *Provider, earned bool) []AuditEvent {
	// Each yes that was given at the computer. The new program asks there again, and says what it was told.
	p.Capabilities = Capability{}
	p.HostInfo.DaemonVersion = ""
	p.SetUpAt = p.LastSeenAt // which is the time of this pairing
	p.BuildTrust, p.Check = was.BuildTrust, was.Check
	p.before = ends(was, earned, p.SetUpAt)
	events := []AuditEvent{{
		ID:         uuid.NewString(),
		ProviderID: p.ID,
		Kind:       "EVENT_KIND_SCHEDULER_TRANSITION",
		OccurredAt: time.Now().UTC().Truncate(time.Microsecond),
		Metadata:   map[string]string{"transition": "set_up_again"},
	}}
	if !was.BuildTrust.At.IsZero() || was.Check.Open() {
		event, _ := markTrust(p, false, bySetUp, SetUpAgain)
		events = append(events, event)
	}
	return events
}

// takeOver stores that: the row was belongs to the key of p from now on.
func takeOver(ctx context.Context, tx pgx.Tx, p, was *Provider) ([]AuditEvent, error) {
	id, err := parseUUID("id", was.ID)
	if err != nil {
		return nil, err
	}
	// A yes of ioGrid that is given at this moment holds the lock, and we see it. One that comes later waits for us.
	if was, err = lockProvider(ctx, tx, id); err != nil {
		return nil, fmt.Errorf("lock the entry of a machine that was set up again: %w", err)
	}
	earned, err := earnsNow(ctx, tx, id, was)
	if err != nil {
		return nil, err
	}
	events := setUpAgain(p, was, earned)
	if err := saveBefore(ctx, tx, p); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE providers
		   SET public_key = $2, set_up_at = $3, build_trusted_at = NULL, build_trusted_by = NULL, build_trusted_key = NULL
		 WHERE id = $1`, id, p.PublicKey, p.SetUpAt); err != nil {
		return nil, fmt.Errorf("give the entry to the new key: %w", err)
	}
	if p.Check != was.Check {
		if err := saveAnswer(ctx, tx, p, ""); err != nil {
			return nil, fmt.Errorf("answer the question for the check: %w", err)
		}
	}
	// What the program before said of itself, and has shown of itself. What its owner wants on the website stays.
	if _, err := tx.Exec(ctx, `
		UPDATE programs
		   SET said_at = NULL, changed_at = NULL, version = '', can = FALSE, state = '', wanted = '', customers = 0, why = '', pressed = ''
		 WHERE provider_id = $1`, id); err != nil {
		return nil, fmt.Errorf("forget the program from before: %w", err)
	}
	for _, table := range []string{"proofs", "room_challenges", "ai_computers"} {
		if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE provider_id = $1`, id); err != nil {
			return nil, fmt.Errorf("forget what the program from before has said and proved: %w", err)
		}
	}
	for i := range events {
		if _, err := insertAuditEvent(ctx, tx, &events[i]); err != nil {
			return nil, fmt.Errorf("audit that a machine was set up again: %w", err)
		}
	}
	return events, nil
}

// lastPairingIn reads it within tx.
func lastPairingIn(ctx context.Context, tx pgx.Tx) lastPairing {
	return func(q *Provider) (at time.Time, elsewhere bool, err error) {
		var last *time.Time
		err = tx.QueryRow(ctx, `
			SELECT (SELECT MAX(consumed_at) FROM pairing_tokens WHERE consumed_by = $1),
			       EXISTS (SELECT 1 FROM providers WHERE public_key = $2 AND owner_user_id <> $3)`,
			q.ID, q.PublicKey, q.OwnerUserID).Scan(&last, &elsewhere)
		if err != nil {
			return at, false, fmt.Errorf("when a machine was paired last: %w", err)
		}
		if last != nil {
			at = *last
		}
		return at, elsewhere, nil
	}
}

// lastPairing is the same here. The caller holds the lock.
func (m *memStore) lastPairing(q *Provider) (at time.Time, elsewhere bool, err error) {
	for _, t := range m.tokens {
		if t.ConsumedBy == q.ID && t.ConsumedAt != nil && t.ConsumedAt.After(at) {
			at = *t.ConsumedAt
		}
	}
	for _, o := range m.providers {
		elsewhere = elsewhere || o.OwnerUserID != q.OwnerUserID && bytes.Equal(o.PublicKey, q.PublicKey)
	}
	return at, elsewhere, nil
}

// SameAs is the machine of which its owner is asked whether the new one is it.
type SameAs struct {
	ID     string
	Name   string
	SeenAt time.Time
}

var numbered = regexp.MustCompile(` \(\d+\)$`)

// plainName is a name without the number that mergePaired gives to the second one.
func plainName(name string) string { return numbered.ReplaceAllString(name, "") }

// sameName reports whether two entries have one name. A computer that does not say its name has none.
func sameName(p, q *Provider) bool {
	return p.DisplayName != "" && plainName(p.DisplayName) == plainName(q.DisplayName)
}

// maybeSame returns the id of the entry of which the owner of the new machine p is asked. It is one that has the same
// mark, and if there is none, one without a mark and with the same name. Nothing happens before he has answered. Of
// several it is one with the same name, then one that is silent, then the one that was heard last. One that he has
// removed is not asked about: it stands on his page no more.
func maybeSame(p *Provider, owned []*Provider, now time.Time) string {
	var best *Provider
	var most int
	for _, q := range owned {
		mark, name := len(p.mark) > 0 && bytes.Equal(q.mark, p.mark), sameName(p, q)
		if q.Removed() || q.Stopped() || !mark && (len(q.mark) > 0 || !name) {
			continue
		}
		rank := 0
		for _, speaksFor := range []bool{mark, name, now.Sub(q.LastSeenAt) >= speaks} {
			rank *= 2
			if speaksFor {
				rank++
			}
		}
		if best == nil || rank > most || rank == most && q.LastSeenAt.After(best.LastSeenAt) {
			best, most = q, rank
		}
	}
	if best == nil {
		return ""
	}
	return best.ID
}

// asks reports whether an owner is still asked if a machine that was added at registered is the one that was last
// heard at seen: that one is silent, and has been since.
func asks(registered, seen, now time.Time) bool {
	return now.Sub(seen) >= silent && seen.Before(registered.Add(changesOver))
}

// heir checks that the owner of next is asked whether it is the machine old. done: he has said yes already.
func heir(next, old *Provider, owner string, now time.Time) (done bool, err error) {
	switch {
	case next.OwnerUserID != owner || old.OwnerUserID != owner || next.Removed() || next.sameAs != old.ID:
		return false, ErrNotFound
	case old.Removed():
		return true, nil
	case !asks(next.RegisteredAt, old.LastSeenAt, now):
		return false, ErrAnotherComputer
	}
	return false, nil
}

// goOn gives to next what it takes over from the entry was, when their owner has said that they are one computer. Its
// name is the one that the computer says now, and without a number when the old entry had it without. What he had
// paused stays paused. was no longer counts as an entry with this mark: next time there is one, and nobody has to be
// asked.
func goOn(next, was *Provider) {
	if sameName(next, was) {
		next.DisplayName = was.DisplayName
	}
	next.IsPrimary = next.IsPrimary || was.IsPrimary
	next.twoComputers = next.twoComputers || was.twoComputers
	if !next.Paused() {
		next.PausedAt = was.PausedAt
	}
	was.mark = nil
}

func (m *memStore) SameComputer(ctx context.Context, ownerUserID, id, old string) error {
	m.mu.Lock()
	next, was := m.providers[id], m.providers[old]
	if next == nil || was == nil {
		m.mu.Unlock()
		return ErrNotFound
	}
	if done, err := heir(next, was, ownerUserID, time.Now()); done || err != nil {
		m.mu.Unlock()
		return err
	}
	var events []AuditEvent
	if was.Held() {
		events = m.holdToo(next, was)
	}
	m.limitPaired(next, next.OnlyKinds.And(was.OnlyKinds))
	goOn(next, was)
	before := ends(was, was.Trusted(), time.Now().UTC())
	events = append(events, remove(was))
	was.before = before
	m.mu.Unlock()
	var err error
	for _, e := range events {
		err = errors.Join(err, m.AppendAuditEvent(ctx, e))
	}
	return err
}

func (m *memStore) OtherComputer(_ context.Context, ownerUserID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.providers[id]
	if !ok || p.OwnerUserID != ownerUserID || p.Removed() {
		return ErrNotFound
	}
	if q := m.providers[p.sameAs]; q != nil && (len(p.mark) == 0 || len(q.mark) == 0 || bytes.Equal(p.mark, q.mark)) {
		p.twoComputers, q.twoComputers = true, true
	}
	p.sameAs = ""
	return nil
}

func (p *pgStore) SameComputer(ctx context.Context, ownerUserID, idStr, oldStr string) error {
	id, err := parseUUID("id", idStr)
	if err != nil {
		return ErrNotFound
	}
	var next *Provider
	var before []programBefore
	var held []AuditEvent
	err = p.removeProvider(ctx, ownerUserID, oldStr, func(tx pgx.Tx, old *Provider) (done bool, err error) {
		if next, err = lockProvider(ctx, tx, id); err != nil {
			return false, err
		}
		if done, err = heir(next, old, old.OwnerUserID, time.Now()); done || err != nil {
			return done, err
		}
		goOn(next, old)
		before = ends(old, old.Trusted(), time.Now().UTC())
		if old.Held() {
			if held, err = holdToo(ctx, tx, next, old); err != nil {
				return false, err
			}
		}
		return false, limitPaired(ctx, tx, next, old.OnlyKinds)
	}, func(tx pgx.Tx, old *Provider, _ bool) error {
		if _, err := tx.Exec(ctx, `UPDATE providers SET display_name = $2, is_primary = $3, two_computers = $4, paused_at = $5 WHERE id = $1`,
			id, next.DisplayName, next.IsPrimary, next.twoComputers, nullTime(next.PausedAt)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE providers SET computer_mark = NULL WHERE id = $1`, old.ID); err != nil {
			return err
		}
		old.before = before
		return saveBefore(ctx, tx, old)
	})
	if err != nil {
		return err
	}
	for _, e := range held {
		p.publishAuditEvent(e)
	}
	return nil
}

func (p *pgStore) OtherComputer(ctx context.Context, ownerUserID, idStr string) error {
	id, err := parseUUID("id", idStr)
	if err != nil {
		return ErrNotFound
	}
	owner, err := parseUUID("ownerUserID", ownerUserID)
	if err != nil {
		return ErrNotFound
	}
	err = pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if err := lockOwner(ctx, tx, owner); err != nil { // a pairing at this moment sees his no, or he sees its entry
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE providers q SET two_computers = TRUE
			  FROM providers it JOIN providers o ON o.id = it.maybe_same_as
			 WHERE it.id = $1 AND it.owner_user_id = $2 AND it.removed_at IS NULL
			   AND q.owner_user_id = $2 AND q.id IN (it.id, o.id) AND (o.computer_mark = it.computer_mark) IS NOT FALSE`, id, owner); err != nil {
			return err
		}
		done, err := tx.Exec(ctx, `
			UPDATE providers SET maybe_same_as = NULL WHERE id = $1 AND owner_user_id = $2 AND removed_at IS NULL`, id, owner)
		if err == nil && done.RowsAffected() == 0 {
			err = ErrNotFound
		}
		return err
	})
	if err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("keep that two machines are two: %w", err)
	}
	return err
}

// KeysBefore are the keys of the last five programs that had this entry before the one that has it now. One that ends
// just now is not among them: it speaks a last time when the new one is there already.
func (p *Provider) KeysBefore(now time.Time) (keys [][]byte) {
	for _, b := range slices.Backward(p.before) {
		if len(keys) < 5 && now.Sub(b.EndedAt) > changesOver && !bytes.Equal(b.Key, p.PublicKey) {
			keys = append(keys, b.Key)
		}
	}
	return keys
}

func (m *memStore) OldKeySeen(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.providers[id]
	if !ok || p.Removed() {
		return ErrNotFound
	}
	p.twoComputers, p.oldKeySeenAt = true, time.Now().UTC()
	return nil
}

func (p *pgStore) OldKeySeen(ctx context.Context, idStr string) error {
	id, err := parseUUID("id", idStr)
	if err != nil {
		return ErrNotFound
	}
	// It comes every few seconds, and once a minute is enough to know.
	if _, err := p.pool.Exec(ctx, `
		UPDATE providers SET two_computers = TRUE, old_key_seen_at = NOW()
		 WHERE id = $1 AND removed_at IS NULL AND (old_key_seen_at IS NULL OR old_key_seen_at < NOW() - INTERVAL '1 minute')`, id); err != nil {
		return fmt.Errorf("keep that an old key was heard: %w", err)
	}
	return nil
}

// saveBefore stores p.before. The caller holds the lock of the row.
func saveBefore(ctx context.Context, tx pgx.Tx, p *Provider) error {
	if _, err := tx.Exec(ctx, `DELETE FROM programs_before WHERE provider_id = $1`, p.ID); err != nil {
		return fmt.Errorf("keep the programs from before: %w", err)
	}
	for _, b := range p.before {
		if _, err := tx.Exec(ctx, `
			INSERT INTO programs_before (provider_id, ended_at, public_key, trusted_from, earned) VALUES ($1, $2, $3, $4, $5)`,
			p.ID, b.EndedAt, b.Key, nullTime(b.TrustedFrom), b.Earned); err != nil {
			return fmt.Errorf("keep the programs from before: %w", err)
		}
	}
	return nil
}

// selectBefore is the column with the programs from before of a machine, for scanBefore.
const selectBefore = `(SELECT jsonb_agg(jsonb_build_object('key', translate(encode(b.public_key, 'base64'), E'\n', ''), 'ended_at', b.ended_at,
	'trusted_from', b.trusted_from, 'earned', b.earned) ORDER BY b.id)
	FROM programs_before b WHERE b.provider_id = providers.id)`

func scanBefore(raw []byte) (out []programBefore, err error) {
	if raw == nil {
		return nil, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil { // null leaves a time zero
		return nil, fmt.Errorf("read the programs from before: %w", err)
	}
	for i := range out {
		out[i].EndedAt, out[i].TrustedFrom = out[i].EndedAt.UTC(), out[i].TrustedFrom.UTC()
	}
	return out, nil
}
