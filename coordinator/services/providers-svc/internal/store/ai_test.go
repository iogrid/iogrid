package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestMemStore_AI(t *testing.T) { testAI(t, NewInMemory()) }

// testAI is the contract of the store about native AI. The Postgres store runs it too, see
// store_pg_test.go.
func testAI(t *testing.T, s Store) {
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	mac := &Provider{OwnerUserID: uuid.NewString(), DisplayName: "mac", HostInfo: HostInfo{Platform: PlatformMacOS}}
	check(s.CreateProvider(ctx, mac))
	of := func() (out []AIComputer) {
		all, err := s.AIComputers(ctx)
		check(err)
		for _, c := range all {
			if c.ProviderID == mac.ID {
				out = append(out, c)
			}
		}
		return out
	}

	first := AIReport{
		Version: "0.1.9", Chip: "Apple M1", MacOS: "15.7", Cores: 8, FastCores: 4, GraphicsCores: 8, MemoryMiB: 8192, GraphicsMiB: 5461,
		Models: []string{"whisper-small.en"}, Missing: []string{"a sentence"},
		Measured: []AIMeasured{
			{Model: "whisper-small.en", LoadedMS: 900, MiddleMS: 700, SlowMS: 800, FirstMS: 690, Work: 20000,
				LongMS: 4000, LongWork: 120000, LongestSoundS: 900, WrongPercent: new(0)},
			{Model: "whisper-small.en", Neural: true, Why: "a reason"},
		},
	}
	check(s.AISays(ctx, mac.ID, first))
	second := first
	second.Version, second.Measured = "0.1.10", nil
	check(s.AISays(ctx, mac.ID, second))
	second.Models = nil
	check(s.AISays(ctx, mac.ID, second)) // again: one row for each version
	all := of()
	if len(all) != 2 || all[0].Name != "mac" || all[0].SaidAt.IsZero() ||
		!reflect.DeepEqual(all[0].AIReport, second) || !reflect.DeepEqual(all[1].AIReport, first) {
		t.Errorf("%+v", all)
	}

	// Each time another version: only the newest ones stay.
	for i := range keptReports + 5 {
		second.Version = fmt.Sprintf("9.9.%d", i)
		check(s.AISays(ctx, mac.ID, second))
	}
	if all = of(); len(all) != keptReports || all[0].Version != "9.9.14" || all[keptReports-1].Version != "9.9.5" {
		t.Errorf("%d reports are kept: %+v", len(all), all)
	}

	// Which listeners a machine shall have: its own list, or that of all.
	listens := func(when string, want ...string) {
		t.Helper()
		got, err := s.AIListeners(ctx, mac.ID)
		check(err)
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", when, got, want)
		}
	}
	listens("nobody has said anything")
	check(s.SetAIListeners(ctx, "", []string{"a"}))
	listens("all", "a")
	check(s.SetAIListeners(ctx, mac.ID, []string{"b"}))
	check(s.SetAIListeners(ctx, mac.ID, []string{"c", "b"}))
	check(s.SetAIListeners(ctx, "", []string{"d"}))
	listens("its own", "c", "b")
	check(s.SetAIListeners(ctx, mac.ID, nil))
	listens("its own is gone", "d")
	check(s.SetAIListeners(ctx, "", nil))
	listens("both are gone")
	if err := s.SetAIListeners(ctx, uuid.NewString(), []string{"a"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("a list for nobody: %v", err)
	}

	if err := s.AISays(ctx, uuid.NewString(), first); !errors.Is(err, ErrNotFound) {
		t.Errorf("of nobody: %v", err)
	}
	if err := s.AISays(ctx, "no id", first); !errors.Is(err, ErrNotFound) {
		t.Errorf("no id: %v", err)
	}
}
