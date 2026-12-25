package server_test

import (
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
)

// The orders of docs/contracts/builds-v1.
func TestSubmit_OrdersOfTheContract(t *testing.T) {
	raw, err := os.ReadFile("../../../../../docs/contracts/builds-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Orders struct {
			Cases []struct {
				Name, Platform, Error string
				On                    bool
				Status                int
				Body                  json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	if len(c.Orders.Cases) == 0 {
		t.Fatal("the contract has no order")
	}
	for _, o := range c.Orders.Cases {
		t.Run(o.Name, func(t *testing.T) {
			ts, hooks := newTestServerWith(t, store.NewInMemory(nil), o.On)
			resp := doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-free", string(o.Body), nil)
			got := decodeBody[struct {
				Error   string
				BuildID string `json:"build_id"`
				Build   struct {
					Platform     string
					XcodeVersion *string `json:"xcode_version"`
				}
			}](t, resp)
			if resp.StatusCode != o.Status || got.Error != o.Error || got.Build.Platform != o.Platform {
				t.Fatalf("%d %+v, want %d %q %q", resp.StatusCode, got, o.Status, o.Error, o.Platform)
			}
			if o.Status != http.StatusAccepted {
				if n := len(hooks.disp.Submissions()); n != 0 {
					t.Errorf("%d submissions of an order that was refused", n)
				}
				return
			}
			if v := got.Build.XcodeVersion; v == nil || (*v == "") != (o.Platform == "android") {
				t.Errorf("the version of Xcode is %v", v)
			}
			var again struct{ Platform string }
			var all struct{ Builds []struct{ Platform string } }
			for path, into := range map[string]any{"/v1/builds/" + got.BuildID: &again, "/v1/builds": &all} {
				if err := json.NewDecoder(doReq(t, ts, http.MethodGet, path, "api-key-free", "", nil).Body).Decode(into); err != nil {
					t.Fatal(err)
				}
			}
			if again.Platform != o.Platform || len(all.Builds) != 1 || all.Builds[0].Platform != o.Platform {
				t.Errorf("read again: %+v, %+v", again, all)
			}
		})
	}
}
