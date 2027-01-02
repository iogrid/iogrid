//go:build integration

package startup

import (
	"encoding/base64"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

const gigabyte = 1 << 30

// says asks a service and returns the body of its answer.
func says(t *testing.T, r *run, method, path, header, value, body string, want int) []byte {
	t.Helper()
	status, answer := tries(t, r, method, path, header, value, body)
	if status != want {
		t.Fatalf("%s %s: %d, want %d: %s\n%s", method, path, status, want, answer, &r.out)
	}
	return answer
}

func tries(t *testing.T, r *run, method, path, header, value, body string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, "http://"+r.health+path, strings.NewReader(body))
	if err != nil {
		t.Error(err)
		return 0, nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(header, value)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		return 0, nil
	}
	defer func() { _ = resp.Body.Close() }()
	answer, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, answer
}

// inARound waits for what vpn-svc does once a minute. It can take two: a round looks at the connections in no order, so
// one of them may have been looked at before another has used up the balance.
func inARound(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(150 * time.Second); !ok(); time.Sleep(time.Second) {
		if time.Now().After(end) {
			t.Fatalf("no round brought this: %s", what)
		}
	}
}

// signedIn is a device of somebody who signed in.
type signedIn struct {
	ID, Key  string
	Customer string `json:"customer_id"`
	session  string
}

type vpnBalance struct {
	Available string
	Price     string `json:"price_per_gb"`
	Gift      string
}

// TestASignedInDevicePaysByTheGigabyte goes the whole way with the real programs: somebody new signs in, gets the gift
// once, and pays with it for what the computer that gives the VPN has measured, until nothing is left.
func TestASignedInDevicePaysByTheGigabyte(t *testing.T) {
	t.Parallel()
	host, port, mails := mailbox(t)
	p := startPeople(t, "account", func(a *all) {
		env := a.runs["identity-svc"].env
		maps.Copy(env, map[string]string{"SMTP_HOST": host, "SMTP_PORT": port, "SMTP_STARTTLS": "false"})
		delete(env, "SMTP_USERNAME_FILE")
		delete(env, "SMTP_PASSWORD_FILE")
	})
	// It waits for minutes, and all services together have many connections to Postgres, which the other tests need.
	for name, r := range p.runs {
		if !slices.Contains([]string{"identity-svc", "gateway-bff", "billing-svc", "vpn-svc", "providers-svc"}, name) {
			r.stop(t)
		}
	}
	vpn, billing := p.runs["vpn-svc"], p.runs["billing-svc"]
	person := "Bearer " + signIn(t, p.identity, mails, "new@example.org")
	balance := func() (b vpnBalance) {
		t.Helper()
		into(t, says(t, p.bff, "GET", "/api/v1/vpn/balance", "Authorization", person, "", 200), &b)
		return b
	}

	// Two devices at the same moment: each asks for the gift.
	devices := make([]signedIn, 2)
	var both sync.WaitGroup
	for i, name := range []string{"Phone", "Laptop"} {
		both.Go(func() {
			status, answer := tries(t, p.bff, "POST", "/api/v1/vpn/devices", "Authorization", person, `{"name":"`+name+`"}`)
			if status != 201 {
				t.Errorf("%s: %d %s", name, status, answer)
				return
			}
			into(t, answer, &devices[i])
		})
	}
	both.Wait()
	phone, laptop := &devices[0], &devices[1]
	if phone.Key == "" || phone.Key == laptop.Key || phone.Customer == "" || phone.Customer != laptop.Customer {
		t.Fatal("two devices of one person have a key each and the same customer")
	}
	if b := balance(); b != (vpnBalance{"2000000000", "1000000000", "given"}) {
		t.Fatalf("after two devices at once: %+v", b)
	}
	if n := billing.query(t, `SELECT count(*) FROM credit_entry WHERE kind = 'grant' AND workspace_id = $1`, phone.Customer)[0][0]; n != int64(1) {
		t.Errorf("%v gifts", n)
	}
	p.as(t, other, "POST", "/api/v1/vpn/devices", `{"name":"Phone"}`, 409) // owns no workspace

	// A computer that gives the VPN.
	computer := func(method, path, body string, want int) []byte {
		t.Helper()
		return says(t, vpn, method, "/v1/vpn/providers/"+somebody+path, "Authorization", "Bearer "+p.token, body, want)
	}
	computer("POST", "/register", `{"region":"ch-zurich","wg_public_key":"`+publicKey(9)+`"}`, 200)
	computer("POST", "/candidates", `{"candidates":[{"foundation":"1","transport":"udp","candidate_type":"srflx","connection_address":"93.184.215.14","connection_port":51820}]}`, 201)
	measured := map[string]int64{}
	run := uuid.NewString()
	report := func() {
		t.Helper()
		computer("POST", "/health", `{"status":"healthy"}`, 200)
		var all []string
		for session, n := range measured {
			all = append(all, fmt.Sprintf(`{"session_id":%q,"bytes_in":%d,"bytes_out":%d,"handshake_age_s":5}`, session, n/4, n-n/4))
		}
		computer("POST", "/traffic", `{"run":"`+run+`","sessions":[`+strings.Join(all, ",")+`]}`, 200)
	}
	connect := func(d *signedIn, number byte, want int) []byte {
		t.Helper()
		return says(t, vpn, "POST", "/v1/vpn/sessions/mobile", "Accept", "*/*", fmt.Sprintf(
			`{"customer_id":%q,"api_key":%q,"region":"ch-zurich","client_public_key":%q}`, d.Customer, d.Key, publicKey(number)), want)
	}
	connects := func(d *signedIn, number byte) {
		t.Helper()
		var got struct {
			Session string `json:"session_id"`
			Balance vpnBalance
		}
		into(t, connect(d, number, 201), &got)
		if d.session = got.Session; got.Balance.Available != balance().Available || got.Balance.Price != "1000000000" {
			t.Errorf("a device that connects is told %+v", got.Balance)
		}
	}
	endOf := func(d *signedIn) string {
		t.Helper()
		return fmt.Sprint(vpn.query(t, `SELECT CASE WHEN terminated_at IS NULL THEN '' ELSE coalesce(exit_reason, 'ended') END FROM vpn_sessions WHERE id = $1`, d.session)[0][0])
	}
	// An hour goes by: of a count is taken what a line carries in the time since the one before.
	anHour := func() {
		t.Helper()
		vpn.query(t, `UPDATE vpn_sessions SET created_at = created_at - interval '1 hour' WHERE key_id IS NOT NULL`)
		vpn.query(t, `UPDATE vpn_traffic SET last_at = last_at - interval '1 hour'`)
	}
	report()
	connects(phone, 1)
	connects(laptop, 2)

	// The laptop is signed out, and the same gigabyte of the phone is told twice.
	says(t, p.bff, "DELETE", "/api/v1/vpn/devices/"+laptop.ID, "Authorization", person, "", 204)
	measured[phone.session] = gigabyte
	anHour()
	report()
	report()
	inARound(t, "one gigabyte is paid and the laptop is off", func() bool {
		return balance().Available == "1000000000" && endOf(laptop) == "key_ended"
	})
	connect(laptop, 2, 401)
	if end := endOf(phone); end != "" {
		t.Errorf("the phone is off: %s", end)
	}

	// Another device has the same balance, and pays half a gigabyte. The phone's is told once more.
	tablet := &signedIn{}
	into(t, says(t, p.bff, "POST", "/api/v1/vpn/devices", "Authorization", person, `{"name":"Tablet"}`, 201), tablet)
	connects(tablet, 3)
	measured[tablet.session] = gigabyte / 2
	anHour()
	report()
	inARound(t, "half a gigabyte is paid", func() bool { return balance().Available != "1000000000" })
	if b := balance(); b != (vpnBalance{"500000000", "1000000000", "given"}) {
		t.Fatalf("after half a gigabyte more: %+v", b)
	}

	// More than is left: all of it goes, nothing is owed, and both are off.
	measured[phone.session] = 3 * gigabyte
	anHour()
	report()
	inARound(t, "nothing is left and both are off", func() bool {
		return balance().Available == "0" && endOf(phone) == "balance_empty" && endOf(tablet) == "balance_empty"
	})
	var told struct {
		Ended   string
		Balance vpnBalance
	}
	into(t, says(t, vpn, "GET", "/v1/vpn/sessions/"+phone.session, "X-API-Key", phone.Key, "", 200), &told)
	if told.Ended != "balance_empty" || told.Balance.Available != "0" {
		t.Errorf("the phone is told %+v", told)
	}
	for number, d := range []*signedIn{phone, tablet} {
		var refused struct{ Code string }
		into(t, connect(d, byte(4+number), 402), &refused)
		if refused.Code != "balance_empty" {
			t.Errorf("without a balance: %q", refused.Code)
		}
	}
	entries := billing.query(t, `SELECT sum(available)::bigint, count(*) - count(DISTINCT created_at) FROM credit_entry WHERE kind = 'vpn_gb' AND workspace_id = $1`, phone.Customer)[0]
	if entries[0] != int64(-2000000000) || entries[1] != int64(0) {
		t.Errorf("the entries: %v paid, %v days with a second entry", entries[0], entries[1])
	}
	if b := balance(); b.Available != "0" || b.Gift != "given" { // asked once more, and not given once more
		t.Errorf("at the end: %+v", b)
	}
}

func publicKey(number byte) string {
	key := make([]byte, 32)
	key[0] = number
	return base64.StdEncoding.EncodeToString(key)
}
