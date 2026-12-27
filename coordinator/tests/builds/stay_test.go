//go:build integration

package builds

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// owned is a phone that stays, as its owner sees it on "My phones".
type owned struct {
	w     *world
	t     *testing.T
	order string // of the last opening
	*visit

	ID, State, Trouble string
	Keeps              bool `json:"keeps_data"`
	Data, Before       struct{ Version int64 }
	Last               struct {
		Reason string
		Away   bool
	}
}

// asOwner calls build-gateway as gateway-bff does for somebody who is signed in, and is a member of the workspace.
func (w *world) asOwner(t *testing.T, method, path, body string, want int, out any) string {
	t.Helper()
	code, answer := call(t, http.DefaultClient, method, w.gateway.url()+"/internal/v1/workspaces/"+workspace+"/phones"+path, w.serviceToken, body)
	if code != want {
		t.Fatalf("%s /phones%s: %d %s, want %d", method, path, code, answer, want)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(answer), out); err != nil {
			t.Fatal(err)
		}
	}
	return answer
}

// sends an app with this name and identifier from the owner's own device. It returns the build that it is in.
func (w *world) sends(t *testing.T, name, id string) string {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command(filepath.Join(w.bin, "make-apk"), dir, name, id, "1.4.0", "0").CombinedOutput(); err != nil {
		t.Fatalf("make-apk: %v\n%s", err, out)
	}
	app, err := os.ReadFile(filepath.Join(dir, "unsigned.apk"))
	if err != nil {
		t.Fatal(err)
	}
	var upload struct{ URL, Permit string }
	w.asOwner(t, "POST", "/apps", fmt.Sprintf(`{"file_name":%q,"bytes":%d,"user":%q}`, name+".apk", len(app), w.customer.id), 201, &upload)
	// The browser knows this service by its public name, and here that is the front.
	_, path, _ := strings.Cut(strings.TrimPrefix(upload.URL, "https://"), "/")
	code, body := call(t, w.client, "PUT", w.front.build+"/"+path, upload.Permit, string(app))
	var sent struct {
		BuildID string `json:"build_id"`
	}
	if err := json.Unmarshal([]byte(body), &sent); code != 201 || err != nil {
		t.Fatalf("the app: %d %s", code, body)
	}
	return sent.BuildID
}

// newPhone makes a phone with an app from the owner's own device.
func (w *world) newPhone(t *testing.T) *owned {
	t.Helper()
	p := &owned{w: w, t: t}
	w.asOwner(t, "POST", "", fmt.Sprintf(`{"build_id":%q,"name":"Corner shop","user":%q}`, w.sends(t, "Shop", "com.example.shop"), w.customer.id), 201, p)
	if !p.Keeps || p.State != "paused" {
		t.Fatalf("a new phone: %+v", p)
	}
	return p
}

func (p *owned) look() *owned {
	p.t.Helper()
	p.Trouble, p.Last.Reason, p.Last.Away = "", "", false
	p.w.asOwner(p.t, "GET", "/"+p.ID, "", 200, p)
	return p
}

// opens it, and waits for the app. how is what the owner has chosen.
func (p *owned) opens(how string) {
	p.t.Helper()
	p.begins(how)
	p.until("the app", func(_ bool, m map[string]any) bool { return m["t"] == "hello" })
}

func (p *owned) begins(how string) {
	p.t.Helper()
	var started struct {
		ID        string
		ViewerKey string `json:"viewer_key"`
	}
	p.w.asOwner(p.t, "POST", "/"+p.ID+"/open", fmt.Sprintf(`{"user":%q%s}`, p.w.customer.id, how), 201, &started)
	p.visit = p.w.watch(p.t, started.ID, started.ViewerKey)
	eventually(p.t, "its order", func() bool {
		return p.w.gateway.db.QueryRow(p.ctx, `SELECT order_id FROM build_gateway_demos WHERE id = $1 AND order_id IS NOT NULL`, started.ID).Scan(&p.order) == nil
	})
}

// types does so many things in it, and waits until that is saved.
func (p *owned) types(things int) {
	p.t.Helper()
	before := p.look().Data.Version
	for range things {
		p.say(map[string]any{"t": "text", "text": "private " + random()})
	}
	eventually(p.t, "a save while it runs", func() bool { return p.look().Data.Version > before })
}

// tells waits for these words in the log of the last opening. No key reads it (ADR 0013), so it comes from the table.
func (p *owned) tells(what string) {
	p.t.Helper()
	var log string
	deadline := time.Now().Add(90 * time.Second)
	for ; time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if err := p.w.gateway.db.QueryRow(p.ctx, `SELECT COALESCE(string_agg(text, E'\n' ORDER BY seq), '') FROM build_gateway_logs WHERE build_id = $1`,
			p.order).Scan(&log); err != nil {
			p.t.Fatal(err)
		}
		if strings.Contains(log, what) {
			return
		}
	}
	p.t.Fatalf("the log does not say %q:\n%s", what, log)
}

// comesBack is his page after the relay fell over: he finds the same phone.
func (p *owned) comesBack() {
	p.t.Helper()
	eventually(p.t, "his page to be back", func() bool {
		if p.comes() != nil {
			return false
		}
		_, raw, err := p.conn.Read(p.ctx)
		return err == nil && strings.Contains(string(raw), `"state":"running"`)
	})
	p.until("the app again", func(_ bool, m map[string]any) bool { return m["t"] == "hello" })
}

func (p *owned) pauses() {
	p.t.Helper()
	p.w.asOwner(p.t, "POST", "/"+p.ID+"/pause", "", 204, nil)
	if reason := p.ends(); reason != "paused" {
		p.t.Errorf("the page hears %q", reason)
	}
	eventually(p.t, "all to be saved", func() bool { return p.look().State == "paused" })
}

// He closes his phone and opens it on another Mac, and everything is there. That Mac vanishes, he closes the phone, and goes on
// from the last save. Then what was saved last is broken, and he takes the version before. The app and the data go through the public edge
// and lie in a real store, and the program of the device speaks to the service with its own code.
func phoneKeepsItsData(t *testing.T, w *world) {
	first, second := w.androidMac(t, 1), w.androidMac(t, 1)
	first.trust(t)
	second.trust(t)
	second.trusted(t, false)
	first.start(t)
	second.start(t)
	p := w.newPhone(t)

	p.opens("")
	p.tells("a new phone")
	for _, method := range []string{"GET", "DELETE"} { // a key does not reach it as a build either
		if code, body := w.ask(t, w.apiKey, method, "/"+p.order, ""); code != 404 {
			t.Errorf("%s of the order of a person's phone: %d %s", method, code, body)
		}
	}
	p.types(3)
	p.pauses()
	if p.Trouble != "" || p.Last.Reason != "paused" || p.Data.Version < 2 {
		t.Fatalf("after the first time: %+v", p)
	}
	w.paid(t, p.order, first)
	// His Mac saves after the pause, and he pays until the pause at the most. When we end the order before his Mac has reported, it
	// counts only until the last sign of life of that Mac (cancelWorkload in workloads-svc), and that can be before the pause.
	var status string
	var after float64
	if err := w.gateway.db.QueryRow(p.ctx, `
SELECT b.status, EXTRACT(EPOCH FROM (b.credit->>'counts_until')::timestamptz - d.ended_at)::float8
  FROM build_gateway_builds b JOIN build_gateway_demos d ON d.order_id = b.id WHERE b.id = $1`, p.order).Scan(&status, &after); err != nil || after > 0 {
		t.Errorf("he pays until %.3f s after the pause; the order is %s, %v", after, status, err)
	}
	first.nothingLeft(t, p.ViewerKey)

	// Next week, on another Mac.
	first.trusted(t, false)
	second.trusted(t, true)
	p.opens("")
	p.tells("goes on after 3 events")
	p.types(1)
	w.demos.kill() // the relay falls over, and what he did before that is not forgotten
	w.demos.start(t, w.bin)
	p.comesBack()
	p.types(1)
	saved, lost := p.Data.Version, p.order
	second.switchOff()
	p.until("that the line of the phone is away", func(_ bool, m map[string]any) bool { return m["t"] == "state" && m["state"] == "reconnecting" })
	p.say(map[string]any{"t": "end"}) // in his page
	if reason := p.ends(); reason != "ended_by_visitor" {
		t.Errorf("the page hears %q", reason)
	}
	if p.look().State != "saving" || !p.Last.Away {
		t.Errorf("nobody knows whether that Mac still saves: %+v", p)
	}
	if body := w.asOwner(t, "POST", "/"+p.ID+"/open", "", 409, nil); !strings.Contains(body, `"saving"`) {
		t.Errorf("open while its Mac may come back: %s", body)
	}

	// He does not want to wait.
	first.trusted(t, true)
	p.opens(`,"now":true`)
	p.tells("goes on after 5 events")
	if p.look().Data.Version != saved {
		t.Errorf("it went on with version %d, and %d was saved", p.Data.Version, saved)
	}
	// The other Mac comes back: its order ends, and nothing of the phone is there.
	second.start(t)
	eventually(t, "the end of the lost order", func() bool { s := w.opening(t, lost).Status; return s != "running" && s != "dispatched" })
	second.nothingLeft(t, p.ViewerKey)
	p.types(1)
	p.pauses()
	if p.Trouble != "" {
		t.Errorf("after the second time: %+v", p)
	}

	// What lies there is not what was saved.
	good := p.Before.Version
	if _, err := w.gateway.db.Exec(p.ctx, `UPDATE build_gateway_phone_files SET sha256 = sha256(sha256) WHERE phone_id = $1 AND version = $2`, p.ID, p.Data.Version); err != nil {
		t.Fatal(err)
	}
	p.begins("")
	eventually(t, "the phone to say so", func() bool { return p.look().Trouble == "unreadable" && p.State == "paused" })
	if body := w.asOwner(t, "POST", "/"+p.ID+"/open", "", 409, nil); !strings.Contains(body, `"data_unreadable"`) {
		t.Errorf("open without a choice: %s", body)
	}
	p.opens(fmt.Sprintf(`,"version":%d`, good))
	p.tells("goes on after 6 events")
	p.types(1)
	// He pauses it while the relay is away. The phone hears of it when it asks again, and is saved like at any other end.
	before := p.Data.Version
	w.demos.kill()
	w.asOwner(t, "POST", "/"+p.ID+"/pause", "", 204, nil)
	w.demos.start(t, w.bin)
	eventually(t, "all to be saved after a pause without a relay", func() bool { return p.look().State == "paused" })
	if p.Trouble != "" || p.Data.Version <= before || p.Last.Reason != "paused" {
		t.Errorf("after the version before: %+v, version %d was there", p, before)
	}

	w.asOwner(t, "DELETE", "/"+p.ID, "", 204, nil)
	first.nothingLeft(t, p.ViewerKey)
	for _, s := range w.services() {
		s.nothingLeft(t, p.ViewerKey, "private ")
	}
}
