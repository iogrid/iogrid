package store

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

// The store writes field by field what a restarted pod needs to charge a build: the time the
// close is due, the Mac that is paid for and the hold.
func TestEncode_WhatTheChargeNeedsSurvives(t *testing.T) {
	due, done := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC), time.Date(2026, 12, 23, 13, 0, 0, 0, time.UTC)
	hold := builds.Hold{
		Open: true,
		Hold: credit.Hold{
			Price: credit.Grid / 2, Reserved: 5 * credit.Grid, ReservedMinutes: 10, Charged: credit.Grid, ChargedMinutes: 2,
			EarnedMinutes: 1, RefundedAmount: credit.Grid / 4,
			PhoneID: "phone-1", LowPrice: credit.Grid / 100, ReservedLow: 4, ChargedLow: 1, EarnedLow: 1,
		},
		APIKey: "key-1", AskedAt: due, End: builds.EndCharged,
		Slice: 3, NoAnswerSince: &due, Refused: credit.Insufficient, CountsFrom: &due, CountsUntil: &done, AwaySeconds: new(90), Owner: "owner-1",
	}
	for v, i := reflect.ValueOf(hold), 0; i < v.NumField(); i++ {
		if v.Field(i).IsZero() {
			t.Errorf("this test does not fill %s", v.Type().Field(i).Name)
		}
	}
	for v, i := reflect.ValueOf(hold.Hold), 0; i < v.NumField(); i++ {
		if v.Field(i).IsZero() {
			t.Errorf("this test does not fill the %s of the credit", v.Type().Field(i).Name)
		}
	}
	in := &builds.Build{
		ID: "b1", WorkspaceID: "ws1", ProviderID: "mac-1", Status: builds.StatusSucceeded,
		StartedAt: &due, FinishedAt: &done, SettleDue: &due, SettledAt: &done, WithdrawDue: true, Hold: &hold,
	}
	record, _, column, err := encode(in)
	if err != nil {
		t.Fatal(err)
	}
	var p persistedBuild
	if err := json.Unmarshal(record, &p); err != nil {
		t.Fatal(err)
	}
	out := p.toBuild()
	if out.ProviderID != in.ProviderID || !out.StartedAt.Equal(due) || !out.FinishedAt.Equal(done) ||
		out.SettleDue == nil || !out.SettleDue.Equal(due) || out.SettledAt == nil || !out.SettledAt.Equal(done) || !out.WithdrawDue {
		t.Errorf("read back: %+v", out)
	}
	var h persistedHold
	if err := json.Unmarshal(column, &h); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(builds.Hold(h), hold) {
		t.Errorf("written %+v\nread    %+v", hold, h)
	}
	// One that was ordered before orders took credit has no hold, and must not get one.
	in.Hold = nil
	if _, _, column, err := encode(in); err != nil || column != nil {
		t.Errorf("without a hold: %s, %v", column, err)
	}
}
