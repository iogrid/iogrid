package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
)

// Every address of an exit is in use. Who asks gets another exit of the same place, or is told to choose another place.
func TestRequestMobileSession_AFullExitIsPassedOver(t *testing.T) {
	st := &failingStore{Memory: store.NewMemory().(*store.Memory)}
	fill := func(exit uuid.UUID) {
		t.Helper()
		for {
			_, err := st.Memory.CreateMobileSession(t.Context(), &store.Session{ID: uuid.New(), CustomerID: uuid.New(), PrimaryProvider: exit, CurrentProvider: exit, CustomerWgPublicKey: uuid.NewString()})
			if errors.Is(err, store.ErrFull) {
				return
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	first, second, abroad := seedReadyProvider(t, st, "de-frankfurt"), seedReadyProvider(t, st, "de-frankfurt"), seedReadyProvider(t, st, "it-milan")
	fill(first)
	// The full one has the fewest connections by our count, so it is chosen first.
	for range 5 {
		for region, exclude := range map[string]uuid.UUID{"de-frankfurt": first, "it-milan": uuid.Nil} {
			if _, err := st.SelectAlternateProvider(t.Context(), region, "", []uuid.UUID{exclude}); err != nil {
				t.Fatal(err)
			}
		}
	}
	srv := mountMobile(t, st, nil)
	ask := func(region string) (*http.Response, []byte) {
		t.Helper()
		return postMobile(t, srv.URL, map[string]any{"customer_id": uuid.NewString(), "client_public_key": "CLIENTPUBKEY1111AAAA2222BBBB3333CCCC4444DDA=", "region": region}, nil)
	}
	// gets asks for a place and wants a connection to the exit, in its own place.
	gets := func(asked string, exit uuid.UUID, region string) {
		t.Helper()
		resp, body := ask(asked)
		var said struct {
			ID     uuid.UUID `json:"session_id"`
			Region string    `json:"region"`
			IP     string    `json:"inner_ip"`
		}
		if err := json.Unmarshal(body, &said); err != nil || resp.StatusCode != http.StatusCreated || said.Region != region || said.IP == "" {
			t.Fatalf("%s: %d %s, %v", asked, resp.StatusCode, body, err)
		}
		if s, err := st.GetSession(t.Context(), said.ID); err != nil || s.CurrentProvider != exit || s.PrimaryProvider != exit || s.Region != region {
			t.Errorf("%s: %+v, %v; want the exit %v", asked, s, err, exit)
		}
	}

	gets("de-frankfurt", second, "de-frankfurt")
	if len(st.refused) != 0 {
		t.Errorf("counted as refused: %q", st.refused)
	}

	fill(second)
	before := outcomeCount(t, store.RefusedFull)
	resp, body := ask("de-frankfurt")
	if resp.StatusCode != http.StatusServiceUnavailable || codeOf(body) != "no_provider" || resp.Header.Get("Retry-After") == "" ||
		!strings.Contains(string(body), `"error":"no_peer_available"`) || !strings.Contains(string(body), "choose another place") {
		t.Errorf("when all are full: %d %s", resp.StatusCode, body)
	}
	if got := outcomeCount(t, store.RefusedFull) - before; got != 1 || !slices.Equal(st.refused, []string{"de-frankfurt " + store.RefusedFull}) {
		t.Errorf("counted %v times, as refused: %q", got, st.refused)
	}

	gets("auto", abroad, "it-milan")
}

func TestNoteAddressesLeft_AnExitThatHasGoneHasNoNumber(t *testing.T) {
	gone, full := store.Left{ID: uuid.New(), Region: "it-milan", Addresses: 7}, store.Left{ID: uuid.New(), Region: "de-frankfurt"}
	NoteAddressesLeft([]store.Left{gone, full})
	if got := testutil.ToFloat64(AddressesLeft.WithLabelValues(gone.ID.String(), gone.Region)); got != 7 {
		t.Errorf("%v left, want 7", got)
	}
	NoteAddressesLeft([]store.Left{full})
	if n := testutil.CollectAndCount(AddressesLeft); n != 1 {
		t.Errorf("%d exits have a number, want the one that is there", n)
	}
	if got := testutil.ToFloat64(AddressesLeft.WithLabelValues(full.ID.String(), full.Region)); got != 0 {
		t.Errorf("%v left, want 0", got)
	}
}
