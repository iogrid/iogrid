//go:build integration

package builds

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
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
	Last               struct{ Reason string }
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

// newPhone sends the app from the owner's own device, and makes a phone with it.
func (w *world) newPhone(t *testing.T) *owned {
	t.Helper()
	project, _ := w.newApp(t)
	file := filepath.Join(project.dir, "unsigned.apk")
	app, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var upload struct{ URL, Permit string }
	w.asOwner(t, "POST", "/apps", fmt.Sprintf(`{"file_name":"Shop.apk","bytes":%d,"user":%q}`, len(app), w.customer.id), 201, &upload)
	// The browser knows this service by its public name, and here that is the front.
	_, path, _ := strings.Cut(strings.TrimPrefix(upload.URL, "https://"), "/")
	code, body := call(t, w.client, "PUT", w.front.build+"/"+path, upload.Permit, string(app))
	var sent struct {
		BuildID string `json:"build_id"`
	}
	if err := json.Unmarshal([]byte(body), &sent); code != 201 || err != nil {
		t.Fatalf("the app: %d %s", code, body)
	}
	p := &owned{w: w, t: t}
	w.asOwner(t, "POST", "", fmt.Sprintf(`{"build_id":%q,"name":"Corner shop","user":%q}`, sent.BuildID, w.customer.id), 201, p)
	if !p.Keeps || p.State != "paused" {
		t.Fatalf("a new phone: %+v", p)
	}
	return p
}

func (p *owned) look() *owned {
	p.t.Helper()
	p.Trouble, p.Last.Reason = "", ""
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

// tells reads the log of the last opening up to these words. As long as the order runs, the log has no end.
func (p *owned) tells(what string) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(p.ctx, 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", p.w.front.build+"/v1/builds/"+p.order+"/logs", nil)
	if err != nil {
		p.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+p.w.apiKey)
	resp, err := p.w.client.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var log strings.Builder
	for lines := bufio.NewScanner(resp.Body); lines.Scan(); {
		if strings.Contains(lines.Text(), what) {
			return
		}
		log.WriteString(lines.Text() + "\n")
	}
	p.t.Fatalf("the log does not say %q: %d\n%s", what, resp.StatusCode, &log)
}

func (p *owned) pauses() {
	p.t.Helper()
	p.w.asOwner(p.t, "POST", "/"+p.ID+"/pause", "", 204, nil)
	if reason := p.ends(); reason != "paused" {
		p.t.Errorf("the page hears %q", reason)
	}
	eventually(p.t, "all to be saved", func() bool { return p.look().State == "paused" })
}

// He closes his phone and opens it on another Mac, and everything is there. That Mac vanishes, and he goes on from the last
// save. Then what was saved last is broken, and he takes the version before. The app and the data go through the public edge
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
	p.types(3)
	p.pauses()
	if p.Trouble != "" || p.Last.Reason != "paused" || p.Data.Version < 2 {
		t.Fatalf("after the first time: %+v", p)
	}
	w.paid(t, p.order, first)
	first.nothingLeft(t, p.ViewerKey)

	// Next week, on another Mac.
	first.trusted(t, false)
	second.trusted(t, true)
	p.opens("")
	p.tells("goes on after 3 events")
	p.types(2)
	saved, lost := p.Data.Version, p.order
	second.switchOff()
	eventually(t, "the phone to miss its Mac", func() bool { return p.look().State == "saving" })
	if p.Last.Reason != "device_lost" {
		t.Errorf("it ended with %q", p.Last.Reason)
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
	eventually(t, "the end of the lost order", func() bool { s := w.build(t, lost).Status; return s != "running" && s != "dispatched" })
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
	p.pauses()
	if p.Trouble != "" {
		t.Errorf("after the version before: %+v", p)
	}

	w.asOwner(t, "DELETE", "/"+p.ID, "", 204, nil)
	first.nothingLeft(t, p.ViewerKey)
	for _, s := range w.services() {
		s.nothingLeft(t, p.ViewerKey, "private ")
	}
}
