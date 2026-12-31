//go:build integration

package store

import (
	"testing"
	"time"
)

func TestRefusals_ByDayPlaceAndReason(t *testing.T) {
	tr, p, _, _ := traffic(t)
	ctx, today := t.Context(), time.Now().UTC().Truncate(24*time.Hour)
	if _, err := p.pool.Exec(ctx, `INSERT INTO vpn_refusals VALUES ($1, $3, $4, 9), ($2, $3, $4, 9)`, today.AddDate(0, 0, -6), today.AddDate(0, 0, -7), "de-frankfurt", RefusedShareUsed); err != nil {
		t.Fatal(err)
	}
	for _, r := range [][2]string{{"de-frankfurt", RefusedNoComputer}, {"de-frankfurt", RefusedNoComputer}, {"de-frankfurt", RefusedFault}, {"somewhere; DROP TABLE", RefusedNoComputer}, {"nowhere", RefusedNoComputer}} {
		if err := p.CountRefusal(ctx, r[0], r[1]); err != nil {
			t.Fatal(err)
		}
	}
	got, err := tr.Refusals(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	want := []Refusal{
		{today.AddDate(0, 0, -6), "de-frankfurt", RefusedShareUsed, 9},
		{today, "", RefusedNoComputer, 2},
		{today, "de-frankfurt", RefusedFault, 1},
		{today, "de-frankfurt", RefusedNoComputer, 2},
	}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if !got[i].Day.Equal(want[i].Day) || got[i].Region != want[i].Region || got[i].Why != want[i].Why || got[i].Times != want[i].Times {
			t.Errorf("%d: %+v; want %+v", i, got[i], want[i])
		}
	}
}
