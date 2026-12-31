package store

import (
	"bytes"
	"context"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

// cut takes from p what its limit does not allow. Every provider that the store gives out has
// passed here, so nobody who reads one has to know that there are limits.
func (p *Provider) cut() {
	if p.OnlyKinds == nil {
		return
	}
	can := &p.Capabilities
	can.SupportedTypes = slices.DeleteFunc(slices.Clone(can.SupportedTypes), func(kind string) bool { return !p.OnlyKinds.Allows(kind) })
	can.GPUEnabled = can.GPUEnabled && p.OnlyKinds.Allows(providerauth.KindGPU)
	can.IOSBuildEnabled = can.IOSBuildEnabled && p.OnlyKinds.Allows(providerauth.KindIOSBuild)
	can.AndroidBuildEnabled = can.AndroidBuildEnabled && p.OnlyKinds.Allows(providerauth.KindAndroidBuild)
	if !p.OnlyKinds.Allows(providerauth.KindProgram) {
		can.ProgramEnabled, can.InternetEnabled, p.HostInfo.Cards = false, false, nil
	}
}

// sameMachine: the limit belongs to the machine, that is to its key, and not to an entry in one
// account. Otherwise it would pair with a second account and be free of it.
func (p *Provider) sameMachine(q *Provider) bool {
	return p.ID == q.ID || len(p.PublicKey) > 0 && bytes.Equal(p.PublicKey, q.PublicKey)
}

// limitBefore is the limit that goes along with p when it is a computer that was set up again: the one of every entry
// of its owner with its mark. When that is so is as with a hold, see heldBefore.
func limitBefore(p, was *Provider, owned []*Provider) (limit providerauth.Limit) {
	if len(p.mark) == 0 || was != nil && bytes.Equal(was.PublicKey, p.PublicKey) {
		return nil
	}
	for _, q := range owned {
		if bytes.Equal(q.mark, p.mark) {
			limit = limit.And(q.OnlyKinds)
		}
	}
	return limit
}

// selectOnlyKinds is the limit of a row of providers. All entries of one machine have the same. A
// providers-svc from before there were limits makes one without it when the machine pairs there for
// another account, so then it is that of the others.
const selectOnlyKinds = `
	COALESCE(only_kinds, (
		SELECT q.only_kinds FROM providers q WHERE q.public_key = providers.public_key AND q.only_kinds IS NOT NULL LIMIT 1))`

// limitPaired gives p, which pairs now with a code of this limit, the limit that it has from now
// on: the one of the code, and each that it had before. That is also the one of an entry whose program
// had this key once: nobody gets rid of it by going back to that. The caller holds the lock.
func (m *memStore) limitPaired(p *Provider, code providerauth.Limit) {
	p.OnlyKinds = code
	for _, q := range m.providers {
		if p.sameMachine(q) || q.had(p.PublicKey) {
			p.OnlyKinds = p.OnlyKinds.And(q.OnlyKinds)
		}
	}
	p.cut()
	for _, q := range m.providers {
		if p.sameMachine(q) {
			q.OnlyKinds = p.OnlyKinds
			q.cut()
		}
	}
}

// limitPaired is the same with the database. The caller holds the lock of the machine's key, or of its entry: what
// another account gets for this key at the same moment has the limit by selectOnlyKinds.
func limitPaired(ctx context.Context, tx pgx.Tx, p *Provider, code providerauth.Limit) error {
	rows, err := tx.Query(ctx, `
		SELECT only_kinds FROM providers
		 WHERE (id = $1 OR public_key = $2 OR id IN (SELECT provider_id FROM programs_before WHERE public_key = $2))
		   AND only_kinds IS NOT NULL`, p.ID, p.PublicKey)
	if err != nil {
		return fmt.Errorf("read the limit of the machine: %w", err)
	}
	before, err := pgx.CollectRows(rows, pgx.RowTo[[]string])
	if err != nil {
		return fmt.Errorf("read the limit of the machine: %w", err)
	}
	p.OnlyKinds = code
	for _, limit := range before {
		p.OnlyKinds = p.OnlyKinds.And(limit)
	}
	p.cut()
	if p.OnlyKinds == nil {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		UPDATE providers SET only_kinds = $3 WHERE id = $1 OR public_key = $2`, p.ID, p.PublicKey, []string(p.OnlyKinds)); err != nil {
		return fmt.Errorf("limit the machine: %w", err)
	}
	return nil
}
