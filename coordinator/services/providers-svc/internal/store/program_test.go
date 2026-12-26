package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestMemStore_Programs(t *testing.T) { testPrograms(t, NewInMemory()) }

// testPrograms is the contract of the store about versions. The Postgres store runs it too, see
// store_pg_test.go.
func testPrograms(t *testing.T, s Store) {
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	owner := uuid.NewString()
	mac := &Provider{OwnerUserID: owner, DisplayName: "mac", HostInfo: HostInfo{Platform: PlatformMacOS, DaemonVersion: "0.1.6"}}
	check(s.CreateProvider(ctx, mac))
	check(s.CreateProvider(ctx, &Provider{OwnerUserID: uuid.NewString(), DisplayName: "of another"}))

	// It has said nothing yet: the version is the one with which it was added.
	it, err := s.Program(ctx, mac.ID)
	check(err)
	if it.Word.Version != "0.1.6" || !it.SaidAt.IsZero() || it.Name != "mac" || it.OwnerUserID != owner || it.Platform != PlatformMacOS || it.SeenAt.IsZero() {
		t.Errorf("before its first word: %+v", it)
	}
	check(s.ProgramWanted(ctx, mac.ID, owner, nil, new(true)))
	if it, err = s.Program(ctx, mac.ID); err != nil || !it.Always || it.Word.Version != "0.1.6" {
		t.Errorf("its owner was faster: %+v, %v", it, err)
	}

	word := ProgramWord{Version: "0.1.7", Can: true, State: "offered", Wanted: "0.1.8"}
	it, err = s.ProgramSays(ctx, mac.ID, word)
	check(err)
	if it.Word != word || time.Since(it.SaidAt).Abs() > time.Minute || !it.Always || it.Pressed != "" {
		t.Errorf("its first word: %+v", it)
	}
	since := it.ChangedAt
	word.Customers, word.Why = 2, "a reason"
	if it, err = s.ProgramSays(ctx, mac.ID, word); err != nil || !it.ChangedAt.Equal(since) || it.Word != word {
		t.Errorf("a sign of life: %+v, %v, want it since %v", it, err, since)
	}
	time.Sleep(2 * time.Millisecond)
	word.State, word.Asked = "fetching", "0.1.8"
	it, err = s.ProgramSays(ctx, mac.ID, word)
	check(err)
	if !it.ChangedAt.After(since) || it.Pressed != "0.1.8" || it.Word.Asked != "" {
		t.Errorf("the owner has said yes at the Mac: %+v", it)
	}
	word.Asked = "" // it has started again, and does not know
	if it, err = s.ProgramSays(ctx, mac.ID, word); err != nil || it.Pressed != "0.1.8" {
		t.Errorf("his yes is forgotten: %+v, %v", it, err)
	}
	check(s.ProgramWanted(ctx, mac.ID, owner, new("0.1.9"), nil))
	if it, err = s.Program(ctx, mac.ID); err != nil || it.Pressed != "0.1.9" || !it.Always || it.Word.State != "fetching" {
		t.Errorf("his yes on the page: %+v, %v", it, err)
	}

	stranger := uuid.NewString()
	for _, id := range []string{stranger, "no id"} {
		if _, err := s.ProgramSays(ctx, id, word); err == nil {
			t.Errorf("a machine %q was heard", id)
		}
		if _, err := s.Program(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("a machine %q: %v", id, err)
		}
	}
	if err := s.ProgramWanted(ctx, mac.ID, stranger, new("0.1.9"), nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("a stranger presses: %v", err)
	}

	names := func(owner string) (out []string) {
		t.Helper()
		all, err := s.Programs(ctx, owner)
		check(err)
		for _, p := range all {
			out = append(out, p.Name)
		}
		slices.Sort(out)
		return out
	}
	if got := names(""); !slices.Contains(got, "mac") || !slices.Contains(got, "of another") {
		t.Errorf("all: %v", got)
	}
	if got := names(owner); !slices.Equal(got, []string{"mac"}) {
		t.Errorf("his: %v", got)
	}
	check(s.RemoveProvider(ctx, owner, mac.ID))
	if got := names(owner); got != nil {
		t.Errorf("after the removal: %v", got)
	}
	if err := s.ProgramWanted(ctx, mac.ID, owner, new("0.1.9"), nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("he presses for a removed one: %v", err)
	}

	due := time.Now().UTC().Truncate(time.Second)
	first := ProgramOrder{By: owner, Reason: "try it", Version: "0.1.8", Way: WaySelf, Machines: []string{mac.ID}, What: "New."}
	second := ProgramOrder{By: owner, Reason: "all", Version: "0.1.8", Way: WayMust, Share: 100, EverySystem: true, Due: &due, Now: true, What: "New.", Insist: true}
	check(s.AddProgramOrder(ctx, first))
	check(s.AddProgramOrder(ctx, second))
	orders, err := s.ProgramOrders(ctx)
	check(err)
	if len(orders) != 2 || orders[0].Way != WayMust || !orders[0].Due.Equal(due) || !orders[0].Now || !orders[0].EverySystem || orders[0].Share != 100 || !orders[0].Insist || orders[1].Insist ||
		!slices.Equal(orders[1].Machines, first.Machines) || orders[1].Reason != "try it" || orders[1].By != owner || time.Since(orders[1].At).Abs() > time.Minute {
		t.Errorf("orders: %+v", orders)
	}
}

func TestParseVersion(t *testing.T) {
	v := func(s string) Version {
		t.Helper()
		out, ok := ParseVersion(s)
		if !ok {
			t.Fatalf("%q is a version", s)
		}
		return out
	}
	if v("0.1.10").Compare(v("0.1.9")) <= 0 || v("1.0.0").Compare(v("0.99.99")) <= 0 || v("0.1.8").Compare(v("0.1.8")) != 0 {
		t.Error("the order is wrong")
	}
	for _, s := range []string{"", "0.1", "0.1.8.1", "v0.1.8", "0.1.08", "0.1.8-rc1", "0.1.+8", " 0.1.8", "0.1.99999"} {
		if _, ok := ParseVersion(s); ok {
			t.Errorf("%q is no version", s)
		}
	}
}
