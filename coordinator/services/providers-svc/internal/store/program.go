package store

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Version is a version of iogridd as we give it out: three numbers.
type Version [3]int

// ParseVersion reads "0.1.8", and nothing else.
func ParseVersion(s string) (v Version, ok bool) {
	parts := strings.Split(s, ".")
	if len(parts) != len(v) {
		return Version{}, false
	}
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 16)
		if err != nil || part != strconv.FormatUint(n, 10) {
			return Version{}, false
		}
		v[i] = int(n)
	}
	return v, true
}

// Compare is negative when v is older than w.
func (v Version) Compare(w Version) int { return slices.Compare(v[:], w[:]) }

// The ways of a ProgramOrder, from the weakest to the strongest.
const (
	WayOffer = "offer" // its owner decides
	WaySelf  = "self"  // it comes by itself
	WayMust  = "must"  // from Due on the machine gets no order without it
)

// ProgramOrder is what we want of a version of iogridd (docs/adr/0012). The newest one of a
// version and a way counts.
type ProgramOrder struct {
	At     time.Time `json:"at"`
	By     string    `json:"by"` // the user id of an administrator
	Reason string    `json:"reason"`

	Version string `json:"version"`
	Way     string `json:"way"`
	// Share of 100 machines, always the same ones; Machines come before them, by their id.
	Share    int      `json:"share"`
	Machines []string `json:"machines"`
	// EverySystem: also Linux and Windows. Where nothing comes by itself, the owner runs the command of
	// the installer.
	EverySystem bool `json:"every_system"`
	// Due and Now are for WayMust. Now: then it waits for no customer.
	Due *time.Time `json:"due,omitempty"`
	Now bool       `json:"now,omitempty"`
	// What is new, for the owner.
	What string `json:"what"`
	// Insist: there was something against this order, and its administrator wanted it all the same.
	Insist bool `json:"insist,omitempty"`
}

// ProgramWord is what the program of a machine says of itself. It can say what it wants: this is
// for the owner and for us, and what a machine may see does not hang on it.
type ProgramWord struct {
	Version string `json:"version"`
	// Can: it gets a new version without its owner.
	Can    bool   `json:"can"`
	State  string `json:"state"` // current, offered, fetching, waiting, installing, failed
	Wanted string `json:"wanted"`
	// Customers who are in the way.
	Customers int    `json:"customers"`
	Why       string `json:"why"`
	// Asked: its owner has said yes to this version at the machine.
	Asked string `json:"asked,omitempty"`
}

// Program is a machine with the last word of its program.
type Program struct {
	ProviderID  string
	Name        string
	OwnerUserID string
	Platform    Platform
	Status      Status
	SeenAt      time.Time

	Word ProgramWord
	// SaidAt is zero for a program from before this question; Word.Version is then the one with
	// which the machine was added. ChangedAt: since then it is in this state.
	SaidAt    time.Time
	ChangedAt time.Time
	// Pressed is the version that its owner wants, and Always: he wants each one.
	Pressed string
	Always  bool
	// PausedAt is zero when its owner has not paused it on the website, see Provider.Paused.
	PausedAt time.Time
	// SameAs is nil when its owner is not asked whether it is a machine from before.
	SameAs *SameAs
	// OldKeySeenAt is when another computer has said last that it is this one, see Store.OldKeySeen. Zero: never.
	OldKeySeenAt time.Time
	// HeldAt and HeldWhy: an administrator has stopped it, see Provider.Held. HeldHere: in this account, so
	// the reason is about this owner and not about one before.
	HeldAt   time.Time
	HeldWhy  string
	HeldHere bool
	// AddedAt is when its key came into this account for the first time, and Address where it is seen.
	AddedAt time.Time
	Address string
}

// changes reports whether a word is more than a sign of life.
func (w ProgramWord) changes(old ProgramWord) bool {
	return w.Version != old.Version || w.State != old.State || w.Wanted != old.Wanted
}

func (m *memStore) AddProgramOrder(_ context.Context, o ProgramOrder) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	o.At = time.Now().UTC()
	m.programOrders = slices.Insert(m.programOrders, 0, o)
	return nil
}

func (m *memStore) ProgramOrders(context.Context) ([]ProgramOrder, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.programOrders), nil
}

// program fills what stands in the row of the machine.
func (m *memStore) program(p *Provider) Program {
	out := m.programs[p.ID]
	out.ProviderID, out.Name, out.OwnerUserID = p.ID, p.DisplayName, p.OwnerUserID
	out.Platform, out.Status, out.SeenAt, out.PausedAt = p.HostInfo.Platform, p.Status, p.LastSeenAt, p.PausedAt
	out.OldKeySeenAt = p.oldKeySeenAt
	held := m.held[string(p.PublicKey)]
	out.HeldAt, out.HeldWhy, out.HeldHere = p.HeldAt, held.reason, held.as == p.ID
	out.AddedAt, out.Address = p.RegisteredAt, p.NetworkInfo.PublicIP
	if out.SaidAt.IsZero() {
		out.Word.Version = p.HostInfo.DaemonVersion
	}
	if old := m.providers[p.sameAs]; old != nil && !old.Removed() && asks(p.RegisteredAt, old.LastSeenAt, time.Now()) {
		out.SameAs = &SameAs{ID: old.ID, Name: old.DisplayName, SeenAt: old.LastSeenAt}
	}
	return out
}

func (m *memStore) ProgramSays(_ context.Context, id string, w ProgramWord) (Program, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.providers[id]
	if !ok {
		return Program{}, ErrNotFound
	}
	now, out := time.Now().UTC(), m.programs[id]
	if out.SaidAt.IsZero() || w.changes(out.Word) {
		out.ChangedAt = now
	}
	out.SaidAt = now
	if w.Asked != "" {
		out.Pressed = w.Asked
	}
	w.Asked = ""
	out.Word = w
	m.programs[id] = out
	return m.program(p), nil
}

func (m *memStore) ProgramWanted(_ context.Context, id, owner string, version *string, always *bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.providers[id]
	if !ok || p.OwnerUserID != owner || p.Removed() {
		return ErrNotFound
	}
	it := m.programs[id]
	if version != nil {
		it.Pressed = *version
	}
	if always != nil {
		it.Always = *always
	}
	m.programs[id] = it
	return nil
}

func (m *memStore) Program(_ context.Context, id string) (Program, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.providers[id]
	if !ok {
		return Program{}, ErrNotFound
	}
	return m.program(p), nil
}

func (m *memStore) Programs(_ context.Context, owner string) ([]Program, error) {
	return m.those(func(p *Provider) bool { return !p.Removed() && (owner == "" || p.OwnerUserID == owner) }), nil
}

func (m *memStore) StoppedPrograms(context.Context) ([]Program, error) {
	return m.those((*Provider).Held), nil
}

func (m *memStore) those(which func(*Provider) bool) []Program {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Program
	for _, p := range m.providers {
		if which(p) {
			out = append(out, m.program(p))
		}
	}
	slices.SortFunc(out, func(a, b Program) int { return cmp.Compare(a.ProviderID, b.ProviderID) })
	return out
}

func (p *pgStore) AddProgramOrder(ctx context.Context, o ProgramOrder) error {
	if _, err := p.pool.Exec(ctx, `
		INSERT INTO program_orders (ordered_by, reason, version, way, share, machines, every_system, due, at_once, what, insisted)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		o.By, o.Reason, o.Version, o.Way, o.Share, emptyStrings(o.Machines), o.EverySystem, o.Due, o.Now, o.What, o.Insist); err != nil {
		return fmt.Errorf("order a version: %w", err)
	}
	return nil
}

func (p *pgStore) ProgramOrders(ctx context.Context) ([]ProgramOrder, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT ordered_at, ordered_by::text, reason, version, way, share, machines::text[], every_system, due, at_once, what, insisted
		  FROM program_orders ORDER BY id DESC`)
	if err != nil {
		return nil, fmt.Errorf("read the orders for versions: %w", err)
	}
	defer rows.Close()
	var out []ProgramOrder
	for rows.Next() {
		var o ProgramOrder
		if err := rows.Scan(&o.At, &o.By, &o.Reason, &o.Version, &o.Way, &o.Share, &o.Machines, &o.EverySystem, &o.Due, &o.Now, &o.What, &o.Insist); err != nil {
			return nil, fmt.Errorf("read an order for a version: %w", err)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (p *pgStore) ProgramSays(ctx context.Context, idStr string, w ProgramWord) (Program, error) {
	id, err := parseUUID("id", idStr)
	if err != nil {
		return Program{}, ErrNotFound
	}
	if _, err := p.pool.Exec(ctx, `
		INSERT INTO programs AS old (provider_id, said_at, changed_at, version, can, state, wanted, customers, why, pressed)
		VALUES ($1, NOW(), NOW(), $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (provider_id) DO UPDATE SET
			said_at = EXCLUDED.said_at,
			changed_at = CASE WHEN old.said_at IS NOT NULL AND (old.version, old.state, old.wanted) = (EXCLUDED.version, EXCLUDED.state, EXCLUDED.wanted)
			                  THEN old.changed_at ELSE EXCLUDED.changed_at END,
			version = EXCLUDED.version, can = EXCLUDED.can, state = EXCLUDED.state, wanted = EXCLUDED.wanted,
			customers = EXCLUDED.customers, why = EXCLUDED.why,
			pressed = CASE WHEN EXCLUDED.pressed <> '' THEN EXCLUDED.pressed ELSE old.pressed END`,
		id, w.Version, w.Can, w.State, w.Wanted, w.Customers, w.Why, w.Asked); err != nil {
		return Program{}, fmt.Errorf("keep what a program says: %w", err)
	}
	return p.Program(ctx, idStr)
}

func (p *pgStore) ProgramWanted(ctx context.Context, idStr, ownerStr string, version *string, always *bool) error {
	id, err := parseUUID("id", idStr)
	if err != nil {
		return ErrNotFound
	}
	owner, err := parseUUID("owner", ownerStr)
	if err != nil {
		return ErrNotFound
	}
	done, err := p.pool.Exec(ctx, `
		INSERT INTO programs AS old (provider_id, pressed, always)
		SELECT id, COALESCE($3, ''), COALESCE($4, FALSE) FROM providers WHERE id = $1 AND owner_user_id = $2 AND removed_at IS NULL
		ON CONFLICT (provider_id) DO UPDATE SET pressed = COALESCE($3, old.pressed), always = COALESCE($4, old.always)`,
		id, owner, version, always)
	if err != nil {
		return fmt.Errorf("keep what an owner wants of the program: %w", err)
	}
	if done.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

const selectPrograms = `
	SELECT p.id::text, p.display_name, p.owner_user_id::text, COALESCE(p.platform, ''), p.status, p.last_seen_at,
	       CASE WHEN g.said_at IS NULL THEN COALESCE(p.daemon_version, '') ELSE g.version END,
	       COALESCE(g.can, FALSE), COALESCE(g.state, ''), COALESCE(g.wanted, ''), COALESCE(g.customers, 0), COALESCE(g.why, ''),
	       g.said_at, g.changed_at, COALESCE(g.pressed, ''), COALESCE(g.always, FALSE), p.paused_at,
	       p.registered_at, COALESCE(o.id::text, ''), COALESCE(o.display_name, ''), o.last_seen_at, p.old_key_seen_at,
	       h.held_at, COALESCE(h.reason, ''), h.provider_id IS NOT DISTINCT FROM p.id, COALESCE(host(p.public_ip), '')
	  FROM providers p LEFT JOIN programs g ON g.provider_id = p.id LEFT JOIN held_computers h ON h.public_key = p.public_key
	  LEFT JOIN providers o ON o.id = p.maybe_same_as AND o.owner_user_id = p.owner_user_id AND o.removed_at IS NULL `

func (p *pgStore) Program(ctx context.Context, idStr string) (Program, error) {
	id, err := parseUUID("id", idStr)
	if err != nil {
		return Program{}, ErrNotFound
	}
	out, err := p.selectPrograms(ctx, `WHERE p.id = $1`, id)
	if err == nil && len(out) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return Program{}, err
	}
	return out[0], nil
}

func (p *pgStore) Programs(ctx context.Context, owner string) ([]Program, error) {
	if owner == "" {
		return p.selectPrograms(ctx, `WHERE p.removed_at IS NULL ORDER BY p.id`)
	}
	id, err := parseUUID("owner", owner)
	if err != nil {
		return nil, err
	}
	return p.selectPrograms(ctx, `WHERE p.removed_at IS NULL AND p.owner_user_id = $1 ORDER BY p.id`, id)
}

func (p *pgStore) StoppedPrograms(ctx context.Context) ([]Program, error) {
	return p.selectPrograms(ctx, `WHERE h.held_at IS NOT NULL ORDER BY p.id`)
}

func (p *pgStore) selectPrograms(ctx context.Context, which string, args ...any) ([]Program, error) {
	rows, err := p.pool.Query(ctx, selectPrograms+which, args...)
	if err != nil {
		return nil, fmt.Errorf("read the versions of the machines: %w", err)
	}
	defer rows.Close()
	var out []Program
	for rows.Next() {
		var it Program
		var platform, status string
		var seen, said, changed, paused, oldSeen, oldKeySeen, held *time.Time
		var registered time.Time
		var old SameAs
		if err := rows.Scan(&it.ProviderID, &it.Name, &it.OwnerUserID, &platform, &status, &seen,
			&it.Word.Version, &it.Word.Can, &it.Word.State, &it.Word.Wanted, &it.Word.Customers, &it.Word.Why,
			&said, &changed, &it.Pressed, &it.Always, &paused, &registered, &old.ID, &old.Name, &oldSeen, &oldKeySeen, &held, &it.HeldWhy, &it.HeldHere, &it.Address); err != nil {
			return nil, fmt.Errorf("read the version of a machine: %w", err)
		}
		it.Platform, it.Status, it.AddedAt = Platform(platform), Status(status), registered.UTC()
		for at, to := range map[*time.Time]*time.Time{seen: &it.SeenAt, said: &it.SaidAt, changed: &it.ChangedAt, paused: &it.PausedAt, oldKeySeen: &it.OldKeySeenAt, held: &it.HeldAt} {
			if at != nil {
				*to = at.UTC()
			}
		}
		if oldSeen != nil && asks(registered, *oldSeen, time.Now()) {
			old.SeenAt = oldSeen.UTC()
			it.SameAs = &old
		}
		out = append(out, it)
	}
	return out, rows.Err()
}
