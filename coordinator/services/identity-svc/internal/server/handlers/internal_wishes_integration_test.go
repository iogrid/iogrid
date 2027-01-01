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

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

// What strangers leave, what they hear, and what an operator does with it.
func TestWishes(t *testing.T) {
	const token = "the-service-token"
	const ann, eve = "ann@example.org", "eve@example.org"
	svc, _, sender := newCallers(t)
	svc.MagicLinkPerIPPerHour = 1000
	svc.InvitedOnly = true
	if _, _, err := svc.Invite(context.Background(), ann); err != nil {
		t.Fatal(err)
	}
	api := New(svc, svc.Store, nil)
	r := chi.NewRouter()
	r.Post("/wishes", api.InternalWish(token, nil))
	r.Get("/wishes", api.InternalWishes(token, nil))
	r.Post("/wishes/mine", api.InternalWaitsFor(token, nil))
	r.Post("/wishes/take-back", api.InternalTakeWishBack(token, nil))
	r.Post("/wishes/invite", api.InternalInvite(token, nil))
	r.Post("/wishes/forget", api.InternalForgetWishes(token, nil))
	from := "203.0.113.7"
	step := func(what, method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Forwarded-For", from)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Errorf("%s: %d %s, want %d", what, w.Code, w.Body, want)
		}
		return w.Body.String()
	}
	wish := func(mail, what, wants string) string {
		return fmt.Sprintf(`{"mail":%q,"what":%q,"wants":%q}`, mail, what, wants)
	}
	list := func() (rows []string, all int) {
		t.Helper()
		var got struct {
			Wishes []store.Wish
			All    int
		}
		if err := json.Unmarshal([]byte(step("the list", "GET", "/wishes", "", 200)), &got); err != nil {
			t.Fatal(err)
		}
		for _, w := range got.Wishes {
			row := fmt.Sprint(w.Address, " ", w.What, " ", w.Wants, " ", w.Invited)
			if w.Account {
				row += " account"
			}
			rows = append(rows, row)
		}
		return rows, got.All
	}
	is := func(what string, want ...string) {
		t.Helper()
		if got, all := list(); strings.Join(got, "; ") != strings.Join(want, "; ") || all != len(want) {
			t.Errorf("%s: %d: %q, want %q", what, all, got, want)
		}
	}

	is("nobody has asked")
	for name, body := range map[string]string{
		"nothing": "", "no address": wish("nobody", "invitation", "phone"), "no wish": wish(eve, "", ""),
		"an invitation for something else": wish(eve, "invitation", "gold"), "a thing that nobody makes": wish(eve, "gold", ""),
		"a thing with an answer": wish(eve, "vpn", "phone"), "two addresses": wish("eve@example.org,ann@example.org", "vpn", ""),
	} {
		step(name, "POST", "/wishes", body, 400)
	}
	is("nothing of it is written down")

	// The guest, the stranger and who asks again hear the same.
	var first string
	for i, body := range []string{
		wish(ann, "vpn", ""), wish(eve, "vpn", ""), wish(eve, "invitation", "phone"), wish("Eve@Example.org", "invitation", "both"),
		wish(eve, "invitation", ""), // at the door, where nobody asks what for: the last word stays
	} {
		answer := step("a wish", "POST", "/wishes", body, 202)
		if i == 0 {
			first = answer
		} else if answer != first {
			t.Errorf("the answers are not the same: %q, %q", first, answer)
		}
	}
	is("one row for an address and a wish, the newest first, and who is invited comes last",
		"eve@example.org invitation both false", "eve@example.org vpn  false", "ann@example.org vpn  true")

	for range 2 {
		step("an invitation", "POST", "/wishes/invite", `{"mail":"eve@example.org","by":"an operator"}`, 204)
	}
	if invited, err := svc.Store.Invited(context.Background(), nil, eve); err != nil || !invited {
		t.Errorf("she is not on the list: %t, %v", invited, err)
	}
	is("now she is invited", "eve@example.org invitation both true", "eve@example.org vpn  true", "ann@example.org vpn  true")
	step("no address", "POST", "/wishes/invite", `{"mail":"nobody"}`, 400)

	// Whoever is signed in sees what they are told of, and takes back what is theirs, one by one.
	mine := func(what, mail, want string) {
		t.Helper()
		if got := strings.TrimSpace(step(what, "POST", "/wishes/mine", wish(mail, "", ""), 200)); got != `{"wishes":[`+want+`]}` {
			t.Errorf("%s: %s, want %s", what, got, want)
		}
	}
	step("one more", "POST", "/wishes", wish(eve, "box", ""), 202)
	mine("no invitation among them", "Eve@Example.org", `"box","vpn"`)
	mine("nobody knows this address", "new@example.org", "")
	if _, err := svc.Store.Pool.Exec(context.Background(), `INSERT INTO mails (kind, event, about, address, ends_at)
		SELECT 'opened', w || ' ' || a, w, a, now() + interval '1 day' FROM unnest(ARRAY['eve@example.org','ann@example.org']) a, unnest(ARRAY['box','vpn']) w`); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"no address": wish("nobody", "box", ""), "nothing": wish(eve, "", ""), "the invitation is no such wish": wish(eve, "invitation", ""),
	} {
		step(name, "POST", "/wishes/take-back", body, 400)
	}
	for range 2 {
		step("taken back", "POST", "/wishes/take-back", wish("EVE@example.org", "box", ""), 204)
	}
	mine("the other one stays", eve, `"vpn"`)
	mine("and so does that of somebody else", ann, `"vpn"`)
	var waiting string
	if err := svc.Store.Pool.QueryRow(context.Background(), `SELECT string_agg(event, ', ' ORDER BY event) FROM mails`).Scan(&waiting); err != nil ||
		waiting != "box ann@example.org, vpn ann@example.org, vpn eve@example.org" {
		t.Errorf("the mails that wait: %q, %v", waiting, err)
	}
	for _, sql := range []string{`DELETE FROM mails`, `UPDATE wishes SET told_at = now() WHERE address = 'eve@example.org'`} {
		if _, err := svc.Store.Pool.Exec(context.Background(), sql); err != nil {
			t.Fatal(err)
		}
	}
	mine("she was told, so nothing is left to tell", eve, "")

	for range 2 {
		step("forgotten", "POST", "/wishes/forget", `{"mail":"EVE@example.org"}`, 204)
	}
	is("only hers are gone", "ann@example.org vpn  true")
	if invited, _ := svc.Store.Invited(context.Background(), nil, eve); !invited {
		t.Error("with her wishes her invitation is gone")
	}

	// A guest who was taken off the list is no newcomer, and the operators see that.
	if _, _, err := svc.SignInUser(context.Background(), auth.SignIn{Kind: store.KindMagicLink, Email: ann}); err != nil {
		t.Fatal(err)
	}
	is("a guest who has signed in", "ann@example.org vpn  true account")
	if _, was, err := svc.Uninvite(context.Background(), ann); err != nil || !was {
		t.Fatal(was, err)
	}
	is("and was taken off the list", "ann@example.org vpn  false account")
	svc.Wait()
	if len(sender.Inbox) != 0 {
		t.Errorf("mails have left: %+v", sender.Inbox)
	}

	// The limits: a mailbox, however it is spelled, one caller, and all together.
	for i := range 20 {
		step("another spelling", "POST", "/wishes", wish(fmt.Sprintf("bob+%d@example.org", i), "gpu", ""), 202)
	}
	step("one spelling too many", "POST", "/wishes", wish("bob+20@example.org", "gpu", ""), 429)
	step("somebody else", "POST", "/wishes", wish(eve, "gpu", ""), 202)
	svc.MagicLinkPerIPPerHour = 1
	from = "203.0.113.8"
	step("another caller", "POST", "/wishes", wish("a@example.org", "gpu", ""), 202)
	step("and his second", "POST", "/wishes", wish("b@example.org", "gpu", ""), 429)
	svc.MagicLinkPerIPPerHour = 1000
	if _, err := svc.Store.Pool.Exec(context.Background(),
		`INSERT INTO wishes (address, what) SELECT 'x' || n || '@example.org', 'box' FROM generate_series(1, 500) n`); err != nil {
		t.Fatal(err)
	}
	for _, email := range []string{eve, "new@example.org"} {
		step("too many of all, with a row and without", "POST", "/wishes", wish(email, "gpu", ""), 429)
	}
	if got, all := list(); len(got) != 500 || all != 523 {
		t.Errorf("%d of %d are shown", len(got), all)
	}

	// Whoever asks after such an hour stands on top.
	if _, err := svc.Store.Pool.Exec(context.Background(), `UPDATE wishes SET asked_at = asked_at - interval '2 hours'`); err != nil {
		t.Fatal(err)
	}
	step("after the flood", "POST", "/wishes", wish("new@example.org", "invitation", "phone"), 202)
	if got, all := list(); all != 524 || got[0] != "new@example.org invitation phone false" {
		t.Errorf("of %d the first is %q", all, got[0])
	}
}
