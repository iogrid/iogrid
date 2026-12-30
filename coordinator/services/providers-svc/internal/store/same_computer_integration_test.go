//go:build integration

package store

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPgStore_SameComputer(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	testSameComputer(t, NewPostgres(pool))
}

// One computer is set up several times at once, for example because its owner starts the command twice: one entry is
// left, no pairing is lost, and exactly one of the keys has the entry.
func TestSameComputer_AtOnce(t *testing.T) {
	both(t, func(a contract) {
		ctx := context.Background()
		for round := range 40 {
			owner, mark := uuid.NewString(), hardware(uuid.NewString())
			if round%2 == 1 { // there is one already, and it is silent
				p := &Provider{DisplayName: "studio", PublicKey: []byte(uuid.NewString()), Hardware: mark}
				if err := a.s.Pair(ctx, a.token(owner), p); err != nil {
					a.Fatal(err)
				}
			}
			const n = 6
			var wg sync.WaitGroup
			codes, keys, ids := make([]string, n), make([][]byte, n), make([]string, n)
			for i := range n {
				codes[i], keys[i] = a.token(owner), []byte(uuid.NewString())
			}
			for i := range n {
				wg.Go(func() {
					p := &Provider{DisplayName: "studio", PublicKey: keys[i], Hardware: mark}
					if err := a.s.Pair(ctx, codes[i], p); err != nil {
						a.Errorf("pairing %d: %v", i, err)
					}
					ids[i] = p.ID
				})
			}
			wg.Wait()
			rows, _, err := a.s.ListProviders(ctx, ListOptions{OwnerUserID: owner, Removed: true})
			if err != nil || len(rows) != 1 || rows[0].DisplayName != "studio" || !rows[0].IsPrimary {
				a.Fatalf("round %d: %d entries, %+v, %v", round, len(rows), rows, err)
			}
			has := 0
			for i := range n {
				if ids[i] != rows[0].ID {
					a.Errorf("round %d: pairing %d got the entry %s, and there is %s", round, i, ids[i], rows[0].ID)
				}
				if bytes.Equal(keys[i], rows[0].PublicKey) {
					has++
				}
				if pt, err := a.s.GetPairing(ctx, owner, PairingID(codes[i])); err != nil || pt.ConsumedBy != rows[0].ID {
					a.Errorf("round %d: code %d: %+v, %v", round, i, pt, err)
				}
			}
			if has != 1 {
				a.Errorf("round %d: %d of the keys have the entry", round, has)
			}
		}
	})
}

// The program from before writes while the computer is set up again. When it comes first it is at work, and there are
// two entries. When the pairing comes first, nothing of the old yes is on the entry. Never is one lost.
func TestSameComputer_OldProgramAtTheSameMoment(t *testing.T) {
	both(t, func(a contract) {
		ctx, outcomes := context.Background(), map[int]int{}
		for range 60 {
			owner, mark := uuid.NewString(), hardware(uuid.NewString())
			first := &Provider{DisplayName: "studio", PublicKey: []byte(uuid.NewString()), Hardware: mark}
			if err := a.s.Pair(ctx, a.token(owner), first); err != nil {
				a.Fatal(err)
			}
			code, key := a.token(owner), []byte(uuid.NewString())
			old := a.get(first.ID)
			old.Capabilities.IOSBuildEnabled = true
			var wg sync.WaitGroup
			wg.Go(func() {
				if err := a.s.Pair(ctx, code, &Provider{DisplayName: "studio", PublicKey: key, Hardware: mark}); err != nil {
					a.Error(err)
				}
			})
			wg.Go(func() {
				if err := a.s.UpdateProvider(ctx, old); err != nil && !errors.Is(err, ErrNotFound) {
					a.Error(err)
				}
			})
			wg.Go(func() {
				if _, err := a.s.SetBuildTrust(ctx, first.ID, true, uuid.NewString(), "yes", time.Time{}); err != nil {
					a.Error(err)
				}
			})
			wg.Wait()
			rows, _, err := a.s.ListProviders(ctx, ListOptions{OwnerUserID: owner, Removed: true})
			if err != nil {
				a.Fatal(err)
			}
			withKey := 0
			for _, p := range rows {
				if !bytes.Equal(p.PublicKey, key) {
					continue
				}
				withKey++
				if p.Capabilities.IOSBuildEnabled || p.Trusted() && !bytes.Equal(p.BuildTrust.Key, key) || (p.ID == first.ID) != (len(rows) == 1) {
					a.Fatalf("a yes of the program from before, or a lost entry: %+v", rows)
				}
			}
			if withKey != 1 {
				a.Fatalf("%d entries have the new key: %+v", withKey, rows)
			}
			outcomes[len(rows)]++
		}
		a.Logf("entries after it: %v", outcomes)
	})
}

// What the database holds: the mark of one computer has another value for each owner, never the one that the program
// has sent, and nothing of it is left of an owner who has deleted the account. The proofs of the program from before
// go with its key.
func TestSameComputer_WhatIsStored(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx, a := context.Background(), contract{t, NewPostgres(pool)}
	mark := hardware("one computer")
	pair := func(owner string) *Provider {
		t.Helper()
		p := &Provider{DisplayName: "studio", PublicKey: []byte(uuid.NewString()), Hardware: mark}
		if err := a.s.Pair(ctx, a.token(owner), p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	stored := func(id string) (out string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT COALESCE(encode(computer_mark, 'hex'), '') FROM providers WHERE id = $1`, id).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	ownerA := uuid.NewString()
	first, theirs := pair(ownerA), pair(uuid.NewString())
	one, two := stored(first.ID), stored(theirs.ID)
	if len(one) != 64 || one == two || one == string(mark) || two == string(mark) {
		t.Errorf("stored: %s and %s", one, two)
	}

	for _, sql := range []string{
		`INSERT INTO proofs (provider_id, kind, level, shown_at) VALUES ($1, 'a kind', 'sealed', NOW())`,
		`INSERT INTO room_challenges (provider_id, run, sha256, made_at) VALUES ($1, 'a run', '\x00', NOW())`,
		`INSERT INTO ai_computers (provider_id, version, said_at, report) VALUES ($1, 'a version', NOW(), '{}')`,
	} {
		for _, p := range []*Provider{first, theirs} {
			if _, err := pool.Exec(ctx, sql, p.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if again := pair(ownerA); again.ID != first.ID {
		t.Fatal("not the same entry")
	}
	for _, table := range []string{"proofs", "room_challenges", "ai_computers"} {
		var mine, others int
		if err := pool.QueryRow(ctx, fmt.Sprintf(`SELECT COUNT(*) FILTER (WHERE provider_id = $1), COUNT(*) FILTER (WHERE provider_id = $2) FROM %s`, table),
			first.ID, theirs.ID).Scan(&mine, &others); err != nil || mine != 0 || others != 1 {
			t.Errorf("%s: %d of the program from before, %d of the other owner, %v", table, mine, others, err)
		}
	}

	if err := a.s.OldKeySeen(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.(Leaver).EndOwner(ctx, ownerA); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := pool.QueryRow(ctx, `
		SELECT (SELECT COUNT(*) FROM programs_before WHERE provider_id = $1 AND public_key <> '')
		     + (SELECT COUNT(*) FROM providers WHERE id = $1 AND (computer_mark IS NOT NULL OR two_computers OR old_key_seen_at IS NOT NULL))`,
		first.ID).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d rows still tell of the computers of an owner who has left, %v", left, err)
	}
	if stored(theirs.ID) != two {
		t.Error("the mark at the other owner has gone")
	}
}

// Entries from before this migration have no mark, and an image from before it, after a step back, writes none.
func TestSameComputer_EntriesFromBefore(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx, a := context.Background(), contract{t, NewPostgres(pool)}
	owner := uuid.NewString()
	first := a.mac(owner, uuid.NewString())
	if _, err := pool.Exec(ctx, `UPDATE providers SET last_seen_at = $2, registered_at = $2 WHERE id = $1`, first.ID, time.Now().Add(-240*time.Hour)); err != nil {
		t.Fatal(err)
	}
	second := &Provider{DisplayName: "mac", PublicKey: []byte(uuid.NewString()), Hardware: hardware(uuid.NewString())}
	if err := a.s.Pair(ctx, a.token(owner), second); err != nil {
		t.Fatal(err)
	}
	it, err := a.s.Program(ctx, second.ID)
	if err != nil || second.ID == first.ID || it.SameAs == nil || it.SameAs.ID != first.ID {
		t.Errorf("a computer from before: %+v, %v", it, err)
	}
	if raw := hex.EncodeToString(a.get(first.ID).mark); raw != "" {
		t.Errorf("a mark out of nothing: %s", raw)
	}
}
