package ledger

import (
	"context"

	"github.com/iogrid/iogrid/coordinator/shared/programprice"
)

// What a hold is for. A phone in the browser is a build without a time limit. "ai" is the third kind.
const (
	Build   = "build"
	Program = "program"
)

// ProgramPrices are the prices of a program's minute, 0 for one that has no row.
func (l *Ledger) ProgramPrices(ctx context.Context) (programprice.Prices, error) {
	return programPrices(ctx, l.pool)
}

func programPrices(ctx context.Context, q querier) (p programprice.Prices, err error) {
	err = q.QueryRow(ctx, `
		SELECT coalesce(max(amount) FILTER (WHERE item = 'program_minute'), 0),
		       coalesce(max(amount) FILTER (WHERE item = 'program_stay_minute'), 0),
		       coalesce(max(amount) FILTER (WHERE item = 'program_card_minute'), 0)
		  FROM price`).Scan(&p.Ends, &p.Stays, &p.Card)
	return p, err
}

// programMinute is what a minute of a program of this size costs, nil when that is not known.
func programMinute(ctx context.Context, q querier, size programprice.Size) (*int64, error) {
	p, err := programPrices(ctx, q)
	if err != nil {
		return nil, err
	}
	if minute := p.Minute(size); minute > 0 {
		return &minute, nil
	}
	return nil, nil
}
