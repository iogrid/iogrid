package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
)

const (
	owner    = "99999999-9999-4999-8999-999999999999" // whom pair gives the machine
	stranger = "77777777-7777-4777-8777-777777777777"
)

func TestOwnerAsksForTheCheck(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	id, cred := pair(t, base, st, "mac")
	url := base + "/internal/v1/providers/" + id + "/build-check"
	question := func(by, terms string) string { return `{"by":"` + by + `","terms_version":"` + terms + `"}` }
	ask := func(when, token, body string, want int, code string) {
		t.Helper()
		if got, answer := call(t, http.MethodPost, url, token, body); got != want || !strings.Contains(answer, code) {
			t.Errorf("%s: %d %s, want %d %s", when, got, answer, want, code)
		}
	}
	ask("nobody", "", question(owner, "2026-12-26"), http.StatusUnauthorized, "")
	ask("the program itself", cred, question(owner, "2026-12-26"), http.StatusUnauthorized, "")
	ask("he takes no builds", svcToken, question(owner, "2026-12-26"), http.StatusConflict, "no_builds")
	if code, body := call(t, http.MethodPost, base+"/api/v1/providers/"+id+"/capabilities", cred,
		`{"supported_types":["IOS_BUILD"],"ios_build_enabled":true,"host_macos_version":15}`); code != http.StatusOK {
		t.Fatalf("yes to builds: %d %s", code, body)
	}
	for _, bad := range []string{"", "{}", question(owner, ""), question(owner, "the newest"), question("me", "2026-12-26")} {
		ask("bad: "+bad, svcToken, bad, http.StatusBadRequest, "invalid_argument")
	}
	ask("a stranger", svcToken, question(stranger, "2026-12-26"), http.StatusNotFound, "not_found")
	ask("the owner", svcToken, question(strings.ToUpper(owner), "2026-12-26"), http.StatusNoContent, "")

	// What the website and the administrator's site read.
	list := func(body string) map[string]any {
		t.Helper()
		code, answer := call(t, http.MethodPost, base+"/iogrid.providers.v1.ProviderRegistrationService/ListProviders", svcToken, body)
		var out struct {
			Providers []map[string]any `json:"providers"`
		}
		if err := json.Unmarshal([]byte(answer), &out); code != http.StatusOK || err != nil {
			t.Fatalf("list: %d %s", code, answer)
		}
		if len(out.Providers) == 0 {
			return nil
		}
		return out.Providers[0]
	}
	mine := `{"ownerUserId":{"value":"` + owner + `"}}`
	check, _ := list(mine)["buildCheck"].(map[string]any)
	if check["askedAt"] == nil || check["answeredAt"] != nil || check["checked"] != nil || check["termsVersion"] != "2026-12-26" {
		t.Errorf("asked: %v", check)
	}
	if code, body := call(t, http.MethodPut, base+"/internal/v1/providers/"+id+"/build-trust", svcToken,
		`{"trusted":false,"by":"88888888-8888-4888-8888-888888888888","reason":"the disk is full"}`); code != http.StatusOK {
		t.Fatalf("no: %d %s", code, body)
	}
	check, _ = list(mine)["buildCheck"].(map[string]any)
	if check["answeredAt"] == nil || check["checked"] != nil || check["reason"] != "the disk is full" {
		t.Errorf("answered: %v", check)
	}
}

// Nothing but the owner's own yes to the terms that name programs opens a computer for them.
func TestOwnerAnswersTheTerms(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	id, cred := pair(t, base, st, "mac")
	url := base + "/internal/v1/owners/" + owner + "/terms"
	is := func(when, terms string, programs bool) {
		t.Helper()
		if code, answer := call(t, http.MethodGet, url, svcToken, ""); code != http.StatusOK || strings.TrimSpace(answer) != terms {
			t.Errorf("%s: %d %s, want %s", when, code, answer, terms)
		}
		code, answer := call(t, http.MethodGet, base+"/internal/v1/providers/"+id+"/build-trust", svcToken, "")
		if want := fmt.Sprintf(`"programs":%v`, programs); code != http.StatusOK || !strings.Contains(answer, want) {
			t.Errorf("%s: %d %s, want %s", when, code, answer, want)
		}
	}
	answers := func(when, url, token, body string, want int) {
		t.Helper()
		if code, answer := call(t, http.MethodPost, url, token, body); code != want {
			t.Errorf("%s: %d %s, want %d", when, code, answer, want)
		}
	}
	is("nobody asked", `{"accepted":"","answered":""}`, false)
	yes := `{"version":"` + store.TermsForPrograms + `","yes":true}`
	answers("nobody", url, "", yes, http.StatusUnauthorized)
	answers("the program itself", url, cred, yes, http.StatusUnauthorized)
	for _, bad := range []string{"", "{}", `{"version":"2026-12-28"}`, `{"yes":true}`, `{"version":"the newest","yes":true}`, `{"version":"2026-12-28","yes":"yes"}`} {
		answers("bad: "+bad, url, svcToken, bad, http.StatusBadRequest)
	}
	answers("nobody's", base+"/internal/v1/owners/me/terms", svcToken, yes, http.StatusBadRequest)
	is("after all that", `{"accepted":"","answered":""}`, false)
	answers("another one", base+"/internal/v1/owners/"+stranger+"/terms", svcToken, yes, http.StatusNoContent)
	answers("the terms from before", url, svcToken, `{"version":"2026-12-26","yes":true}`, http.StatusNoContent)
	is("the terms from before", `{"accepted":"2026-12-26","answered":"2026-12-26"}`, false)
	answers("no", url, svcToken, strings.Replace(yes, "true", "false", 1), http.StatusNoContent)
	is("no", `{"accepted":"2026-12-26","answered":"2026-12-28"}`, false)
	answers("yes", url, svcToken, yes, http.StatusNoContent)
	is("yes", `{"accepted":"2026-12-28","answered":"2026-12-28"}`, true)
}

func TestOwnerRemovesAMachine(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	id, cred := pair(t, base, st, "mac")
	url := base + "/internal/v1/providers/" + id
	remove := func(when, token, body string, want int) {
		t.Helper()
		if code, answer := call(t, http.MethodPost, url+"/removal", token, body); code != want {
			t.Errorf("%s: %d %s, want %d", when, code, answer, want)
		}
	}
	by := func(who string) string { return `{"by":"` + who + `"}` }
	remove("nobody", "", by(owner), http.StatusUnauthorized)
	remove("the program itself", cred, by(owner), http.StatusUnauthorized)
	remove("without a name", svcToken, `{}`, http.StatusBadRequest)
	remove("a stranger", svcToken, by(stranger), http.StatusNotFound)
	if code, body := call(t, http.MethodGet, url+"/public-key", svcToken, ""); code != http.StatusOK {
		t.Fatalf("its key before: %d %s", code, body)
	}
	remove("the owner", svcToken, by(owner), http.StatusNoContent)
	remove("the owner again", svcToken, by(owner), http.StatusNoContent)

	if code, _ := call(t, http.MethodPost, base+"/api/v1/providers/"+id+"/capabilities", cred, `{}`); code != http.StatusUnauthorized {
		t.Errorf("its program reports in: %d, want 401", code)
	}
	// The other services refuse a key that does not come with 200; one of them wants to know whose it was.
	if code, body := call(t, http.MethodGet, url+"/public-key", svcToken, ""); code != http.StatusGone || !strings.Contains(body, "public_key") {
		t.Errorf("its key: %d %s, want 410", code, body)
	}
	if code, body := call(t, http.MethodGet, url+"/build-trust", svcToken, ""); code != http.StatusOK ||
		!strings.Contains(body, `"trusted":false`) || !strings.Contains(body, `"removed":true`) {
		t.Errorf("its mark: %d %s", code, body)
	}
	list := func(body string) string {
		_, answer := call(t, http.MethodPost, base+"/iogrid.providers.v1.ProviderRegistrationService/ListProviders", svcToken, body)
		return answer
	}
	if got := list(`{"ownerUserId":{"value":"` + owner + `"}}`); strings.Contains(got, id) {
		t.Errorf("his list still has it: %s", got)
	}
	if got := list(`{}`); !strings.Contains(got, id) || !strings.Contains(got, "removedAt") {
		t.Errorf("the administrator's list: %s", got)
	}

	// ioGrid stops it after that: then nobody gets the key any more.
	if err := st.DeactivateProvider(context.Background(), id, "test"); err != nil {
		t.Fatal(err)
	}
	if code, _ := call(t, http.MethodGet, url+"/public-key", svcToken, ""); code != http.StatusNotFound {
		t.Errorf("key of a stopped one: %d, want 404", code)
	}
	if p, err := st.GetProvider(context.Background(), id); err != nil || p.Status != store.StatusDeactivated || !p.Removed() {
		t.Errorf("stopped after the removal: %+v, %v", p, err)
	}
}
