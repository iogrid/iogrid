//go:build integration

package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

// Each act stands there before it happens, then how it ended, and nobody can take it out again.
func TestActs(t *testing.T) {
	const token = "the-service-token"
	svc, _, _ := newCallers(t)
	api := New(svc, svc.Store, nil)
	r := chi.NewRouter()
	api.MountActs(r, token, nil)
	call := func(with, method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+with)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s %s: %d %s, want %d", method, path, body, w.Code, w.Body, want)
		}
		return w.Body.String()
	}
	list := func(query string) (acts []store.Act, more bool) {
		t.Helper()
		var got struct {
			Acts []store.Act
			More bool
		}
		if err := json.Unmarshal([]byte(call(token, "GET", "/internal/v1/acts"+query, "", 200)), &got); err != nil {
			t.Fatal(err)
		}
		return got.Acts, got.More
	}
	by := uuid.New()
	begin := func(act, said string) string {
		t.Helper()
		var got struct{ ID int64 }
		body := fmt.Sprintf(`{"by":%q,"act":%q,"said":%s}`, by, act, said)
		if err := json.Unmarshal([]byte(call(token, "POST", "/internal/v1/acts", body, 201)), &got); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(got.ID)
	}

	if acts, more := list(""); len(acts) != 0 || more {
		t.Errorf("before the first: %v %v", acts, more)
	}
	first := begin("POST /credit/grants", `{"amount":"5"},"before":{"available":"1"}`)
	begin("GET /people", `{}`)
	call(token, "POST", "/internal/v1/acts/"+first+"/end", `{"status":200,"after":{"available":"6"}}`, 204)
	call(token, "POST", "/internal/v1/acts/"+first+"/end", `{"status":500}`, 204) // the first word stays
	acts, _ := list("")
	if len(acts) != 2 || acts[0].Act != "GET /people" || acts[0].Status != nil || acts[1].By != by ||
		acts[1].Status == nil || *acts[1].Status != 200 || string(acts[1].Said) != `{"amount": "5"}` && string(acts[1].Said) != `{"amount":"5"}` {
		t.Errorf("the list: %+v", acts)
	}
	flat := func(raw json.RawMessage) string { return strings.ReplaceAll(string(raw), " ", "") }
	if flat(acts[1].Before) != `{"available":"1"}` || flat(acts[1].After) != `{"available":"6"}` || acts[0].Before != nil || acts[0].After != nil {
		t.Errorf("how it stood: %s to %s, and with a look %s to %s", acts[1].Before, acts[1].After, acts[0].Before, acts[0].After)
	}

	for _, body := range []string{"", "{}", `{"by":"` + by.String() + `"}`, `{"act":"GET /people"}`, `{"by":"` + by.String() + `","act":"` + strings.Repeat("a", 301) + `"}`} {
		call(token, "POST", "/internal/v1/acts", body, 400)
	}
	call(token, "POST", "/internal/v1/acts/x/end", `{"status":200}`, 400)
	call(token, "POST", "/internal/v1/acts/"+first+"/end", `{}`, 400)
	call(token, "GET", "/internal/v1/acts?before=x", "", 400)
	call("another", "GET", "/internal/v1/acts", "", 401)
	call("another", "POST", "/internal/v1/acts", "{}", 401)

	for range actsShown {
		begin("GET /today", `{}`)
	}
	page, more := list("")
	if len(page) != actsShown || !more {
		t.Errorf("the first page: %d, more: %v", len(page), more)
	}
	if rest, more := list(fmt.Sprint("?before=", page[len(page)-1].ID)); len(rest) != 2 || more {
		t.Errorf("the rest: %d, more: %v", len(rest), more)
	}

	for _, sql := range []string{"DELETE FROM admin_acts", "UPDATE admin_acts SET act = act", "TRUNCATE admin_acts CASCADE", "DELETE FROM admin_act_ends", "UPDATE admin_act_ends SET status = 1"} {
		if _, err := svc.Store.Pool.Exec(context.Background(), sql); err == nil || !strings.Contains(err.Error(), "is only added to") {
			t.Errorf("%s: %v", sql, err)
		}
	}
}
