//go:build integration

package builds

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const website = "https://iogrid.org"

// The databases are away for much longer than a lease (30 s), and after it long enough for a renewal and a few rounds of
// build-gateway, which could end the phone.
const (
	databasesAway = 2 * time.Minute
	databasesBack = 15 * time.Second
)

// kit makes what BUILD_GATEWAY_DEMO_KIT names: here the made-up device, which plays a
// recording (demo-device/internal/made-up-device).
func (w *world) kit(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	recording, err := os.ReadFile("../../services/demo-gateway/testdata/recording.bin")
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(filepath.Join(w.bin, "made-up-device"))
	if err != nil {
		t.Fatal(err)
	}
	// Our public edge has a certificate that nobody else knows.
	script := "#!/usr/bin/env bash\nexport SSL_CERT_FILE='" + w.ca + "'\nexec \"$(dirname \"$0\")/made-up-device\"\n"
	for name, content := range map[string][]byte{"run.sh": []byte(script), "recording.bin": recording, "made-up-device": program} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(w.bin, "demo-kit.tar.gz")
	if out, err := exec.Command("tar", "-czf", file, "-C", dir, ".").CombinedOutput(); err != nil {
		t.Fatalf("tar: %v\n%s", err, out)
	}
	return file
}

// ofVisitor is a call from the page of a demo: no login, only the website's name.
func (w *world) ofVisitor(t *testing.T, path, key, body string, out any) (code int, answer string) {
	t.Helper()
	req, err := http.NewRequest("POST", w.front.build+"/v1/demos"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", website)
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := w.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var raw json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode < 300 {
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != website {
			t.Errorf("Access-Control-Allow-Origin of %s = %q", path, got)
		}
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatal(err)
		}
	}
	return resp.StatusCode, string(raw)
}

// A stranger tries an app in the browser (docs/adr/0006): the maker builds it and makes a
// link, the demo runs as an order on a trusted Mac in a virtual machine of its own, and what
// the stranger does and types goes through the public edge to the app and stays nowhere.
func demo(t *testing.T, w *world) {
	m := w.mac(t, 1)
	m.trust(t)
	m.start(t)
	dir := t.TempDir()
	write(t, dir, "Shop/main.swift", "the app")
	r := w.tool(t, dir, nil, "--result", "build/*.app", "--command",
		"mkdir -p build/Shop.app; echo '<plist>iPhoneSimulator</plist>' > build/Shop.app/Info.plist; echo app > build/Shop.app/Shop")
	r.exits(t, 0)
	shows(t, w, m, r.id(t), "ios")
}

// visit is one try of an app, as the page in his browser has it.
type visit struct {
	t             *testing.T
	ctx           context.Context
	client        *http.Client
	conn          *websocket.Conn
	address       string
	ID, ViewerKey string
}

// visit starts a try with the reference of a link and connects the page to it.
func (w *world) visit(t *testing.T, reference string) *visit {
	t.Helper()
	var started struct {
		ID        string
		ViewerKey string `json:"viewer_key"`
	}
	if code, body := w.ofVisitor(t, "", "", `{"reference":"`+reference+`"}`, &started); code != 201 {
		t.Fatalf("start: %d %s", code, body)
	}
	return w.watch(t, started.ID, started.ViewerKey)
}

// watch connects a page to a phone with the key for it.
func (w *world) watch(t *testing.T, id, key string) *visit {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Minute)
	t.Cleanup(cancel)
	v := &visit{t: t, ctx: ctx, client: w.client, ID: id, ViewerKey: key,
		address: strings.Replace(w.front.build, "https://", "wss://", 1) + "/v1/demos/" + id}
	if err := v.comes(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = v.conn.CloseNow() })
	return v
}

// comes connects the page to its phone, also again.
func (v *visit) comes() error {
	conn, _, err := websocket.Dial(v.ctx, v.address+"/view", &websocket.DialOptions{
		HTTPClient: v.client, HTTPHeader: http.Header{"Origin": {website}}, Subprotocols: []string{"iogrid-demo.v1"}})
	if err != nil {
		return err
	}
	conn.SetReadLimit(2 << 20)
	v.conn = conn
	return conn.Write(v.ctx, websocket.MessageText, []byte(`{"t":"view","key":"`+v.ViewerKey+`"}`))
}

func (v *visit) say(message map[string]any) {
	v.t.Helper()
	raw, _ := json.Marshal(message)
	if err := v.conn.Write(v.ctx, websocket.MessageText, raw); err != nil {
		v.t.Fatal(err)
	}
}

// until reads up to the message that ok says yes to, and counts the pictures before it.
func (v *visit) until(what string, ok func(picture bool, m map[string]any) bool) {
	v.t.Helper()
	for {
		kind, raw, err := v.conn.Read(v.ctx)
		if err != nil {
			v.t.Fatalf("waiting for %s: %v", what, err)
		}
		var m map[string]any
		if kind == websocket.MessageText {
			if err := json.Unmarshal(raw, &m); err != nil {
				v.t.Fatal(err)
			}
		}
		if ok(kind == websocket.MessageBinary, m) {
			return
		}
	}
}

// ends reads up to the end of the try and returns the reason that the page is told.
func (v *visit) ends() (reason string) {
	v.t.Helper()
	for {
		_, raw, err := v.conn.Read(v.ctx)
		if err != nil {
			if websocket.CloseStatus(err) != websocket.StatusNormalClosure {
				v.t.Errorf("the end: %v", err)
			}
			return reason
		}
		var m struct{ T, State, Reason string }
		if json.Unmarshal(raw, &m) == nil && m.T == "demo" && m.State == "ended" {
			reason = m.Reason
		}
	}
}

// shows lets a stranger try the app of the build id on m, which has room for one machine and
// has nothing to do.
func shows(t *testing.T, w *world, m *mac, id, platform string) {
	t.Helper()
	var link struct{ ID, URL, Platform string }
	code, body := w.ask(t, w.apiKey, "POST", "/"+id+"/demo-links", "")
	if err := json.Unmarshal([]byte(body), &link); code != 201 || err != nil || link.Platform != platform {
		t.Fatalf("link: %d %s", code, body)
	}
	if code, body := w.ask(t, w.foreignKey, "POST", "/"+id+"/demo-links", ""); code != 404 {
		t.Errorf("a link to somebody else's app: %d %s", code, body)
	}
	page, reference, _ := strings.Cut(link.URL, "#")
	if page != website+"/demo" || len(reference) != 43 {
		t.Fatalf("the link is %s", strings.ReplaceAll(link.URL, reference, "<the reference>"))
	}

	// One Mac, and two builds are before the visitor: one that it has, and one that waits.
	var first [2]*project
	for i := range first {
		p := &project{dir: t.TempDir(), code: "private code " + random()}
		write(t, p.dir, "a", p.code)
		p.tool = w.tool(t, p.dir, nil, "--command", waits, "--no-results")
		p.id = p.tool.id(t)
		first[i] = p
		if i == 0 {
			p.vm, _ = m.vm(t, "a", p.code)
		}
	}
	visit := w.visit(t, reference)
	say, until := visit.say, visit.until
	for n := 2; n > 0; n-- {
		until(fmt.Sprintf("%d builds before him", n), func(_ bool, m map[string]any) bool {
			return m["t"] == "demo" && m["state"] == "waiting" && m["machine"] == true && m["builds_before"] == float64(n)
		})
		p := first[2-n]
		if p.vm == "" {
			p.vm, _ = m.vm(t, "a", p.code)
		}
		write(t, p.vm, "go", "")
		p.exits(t, 0)
	}
	until("the app", func(_ bool, m map[string]any) bool {
		if m["t"] == "demo" && m["platform"] != platform {
			t.Errorf("before the app: %v", m)
		}
		if m["buttons"] != nil {
			t.Errorf("a visitor has the buttons of an owner: %v", m)
		}
		// The page has a button for Back where the device says that it is an Android.
		return m["t"] == "hello" && (m["platform"] == "android") == (platform == "android")
	})
	shown := 0
	until("a picture that moves", func(picture bool, _ map[string]any) bool {
		if picture {
			shown++
		}
		return shown == 10
	})

	// The machine is one of a build, on the Mac that is trusted, and the maker sees it.
	var list struct {
		Builds []struct {
			ID, Status, Platform string
		}
	}
	_, body = w.ask(t, w.apiKey, "GET", "", "")
	if err := json.Unmarshal([]byte(body), &list); err != nil || list.Builds[0].ID == id || list.Builds[0].Status != "running" || list.Builds[0].Platform != platform {
		t.Fatalf("builds of the maker: %s", body)
	}
	order := list.Builds[0].ID
	if vms := m.vms(t); len(vms) != 1 {
		t.Fatalf("virtual machines: %v", vms)
	}

	// The device answers a tap into its text field with the keyboard, and a turn with a wide picture.
	typed := "typed-" + random()
	for _, phase := range []string{"down", "up"} {
		say(map[string]any{"t": "touch", "phase": phase, "x": 0.5, "y": 0.8, "id": 0})
	}
	until("the answer to the touch", func(_ bool, m map[string]any) bool { return m["t"] == "keyboard" && m["shown"] == true })
	say(map[string]any{"t": "text", "text": typed})
	say(map[string]any{"t": "rotate", "to": "landscape"})
	isWide := func(_ bool, m map[string]any) bool {
		return m["t"] == "hello" && m["width"].(float64) > m["height"].(float64)
	}
	until("the wide picture", isWide)

	if platform == "ios" { // the relay does the same for both
		// The phone is in its machine. A new version of the relay, one that falls over and a build-gateway that is away
		// for longer than its lease change nothing in it: it is still on its side, and answers.
		keyboard := true
		answers := func(when string) {
			t.Helper()
			keyboard = !keyboard
			y := map[bool]float64{true: 0.8, false: 0.2}[keyboard]
			for _, phase := range []string{"down", "up"} {
				say(map[string]any{"t": "touch", "phase": phase, "x": 0.5, "y": y, "id": 0})
			}
			until("the answer to a touch "+when, func(_ bool, m map[string]any) bool { return m["t"] == "keyboard" && m["shown"] == keyboard })
			say(map[string]any{"t": "rotate", "to": "landscape"})
			until("the wide picture "+when, isWide)
		}
		for _, end := range []struct {
			name   string
			signal syscall.Signal
			within time.Duration
		}{{"after a roll-out", syscall.SIGTERM, 15 * time.Second}, {"after a crash", syscall.SIGKILL, 5 * time.Second}} {
			from := time.Now()
			_ = w.demos.cmd.Process.Signal(end.signal)
			_ = w.demos.cmd.Wait()
			if took := time.Since(from); took > end.within {
				t.Errorf("%s: the relay needed %s to end", end.name, took)
			}
			w.demos.start(t, w.bin)
			eventually(t, "the visitor "+end.name, func() bool {
				if visit.comes() != nil {
					return false
				}
				_, raw, err := visit.conn.Read(visit.ctx)
				return err == nil && strings.Contains(string(raw), `"state":"running"`)
			})
			until("the phone as it was "+end.name, isWide)
			answers(end.name)
			t.Logf("%s: the phone was back after %s", end.name, time.Since(from).Round(100*time.Millisecond))
		}

		w.gateway.kill()
		from := time.Now()
		until("pictures without build-gateway", func(picture bool, _ map[string]any) bool { return picture && time.Since(from) > 40*time.Second })
		answers("without build-gateway")
		w.gateway.start(t, w.bin)
		from = time.Now()
		until("pictures with a new build-gateway", func(picture bool, _ map[string]any) bool { return picture && time.Since(from) > 15*time.Second })
		answers("with a new build-gateway")

		// The one server that has the databases of all services starts anew, and takes its time. Nobody can renew a lease.
		back := w.databasesAway(t)
		from = time.Now()
		until("pictures without the databases", func(picture bool, _ map[string]any) bool { return picture && time.Since(from) > databasesAway })
		if _, err := w.gateway.db.Exec(visit.ctx, "SELECT 1"); err == nil {
			t.Error("the database was there all the time")
		}
		answers("without the databases")
		back()
		from = time.Now()
		until("pictures with the databases again", func(picture bool, _ map[string]any) bool { return picture && time.Since(from) > databasesBack })
		answers("with the databases again")
		if err := visit.comes(); err != nil { // his page is loaded again
			t.Fatal(err)
		}
		until("the phone as it was, with the databases again", isWide)
		answers("in the page that was loaded again")
		var status string
		var pods int64
		if err := w.gateway.db.QueryRow(visit.ctx, "SELECT status, epoch FROM build_gateway_demos WHERE id = $1 AND lease_until > now()", visit.ID).Scan(&status, &pods); err != nil || status != "running" {
			t.Errorf("the phone in the database: %q, %v", status, err)
		}
		t.Logf("after %s without the databases: the phone goes on, in its pod number %d", databasesAway, pods)
		if vms := m.vms(t); len(vms) != 1 {
			t.Fatalf("virtual machines: %v", vms)
		}
	}

	say(map[string]any{"t": "end"})
	if reason := visit.ends(); reason != "ended_by_visitor" {
		t.Errorf("the end: reason %q", reason)
	}
	eventually(t, "the end of the order", func() bool { s := w.build(t, order).Status; return s == "succeeded" || s == "cancelled" })
	w.paid(t, order, m) // by the maker, like each build
	var ran, machine float64
	var away int
	if err := w.gateway.db.QueryRow(visit.ctx, `
SELECT EXTRACT(EPOCH FROM (credit->>'counts_until')::timestamptz - (credit->>'counts_from')::timestamptz)::float8, (credit->>'away_seconds')::int,
       EXTRACT(EPOCH FROM (record->>'finished_at')::timestamptz - (record->>'started_at')::timestamptz)::float8
  FROM build_gateway_builds WHERE id = $1`, order).Scan(&ran, &away, &machine); err != nil {
		t.Fatal(err)
	}
	c := w.charge(t, order)
	// A started minute counts from the first picture on, which came long ago: also when he closes the phone
	// in the moment in which the order is marked as started, so that nothing lies between the two.
	if want := max(1, int(math.Ceil((ran-float64(away))/60))); c.minutes != want || platform == "ios" && away < 25 {
		t.Errorf("the maker pays %d minutes for %.1f s, %d of them without a line, want %d", c.minutes, ran, away, want)
	}
	t.Logf("%.1f s, %d of them without a line: %d minutes are paid. Its machine ran %.1f s", ran, away, c.minutes, machine)

	// Its key is worth nothing after the end, for the device too.
	if _, resp, err := websocket.Dial(visit.ctx, visit.address+"/device", &websocket.DialOptions{
		HTTPClient: w.client, HTTPHeader: http.Header{"Authorization": {"Bearer " + visit.ViewerKey}}, Subprotocols: []string{"iogrid-demo.v1"}}); err == nil || resp == nil || resp.StatusCode != 401 {
		t.Errorf("a device after the end: %v %v", resp, err)
	}
	if platform == "ios" { // The Mac loses its power, and with it the phone. A build begins anew. A phone does not: it would be another one.
		visit = w.visit(t, reference)
		until = visit.until
		until("the second phone", func(picture bool, _ map[string]any) bool { return picture })
		until("that it runs", func(_ bool, m map[string]any) bool { return m["t"] == "demo" && m["state"] == "running" })
		_, body = w.ask(t, w.apiKey, "GET", "", "")
		if err := json.Unmarshal([]byte(body), &list); err != nil || list.Builds[0].ID == order || list.Builds[0].Status != "running" {
			t.Fatalf("builds of the maker: %s", body)
		}
		order, begun := list.Builds[0].ID, m.begun(t)
		m.switchOff()
		until("that the line of the phone is away", func(_ bool, m map[string]any) bool { return m["t"] == "state" && m["state"] == "reconnecting" })
		m.start(t)
		from := time.Now()
		until("the end", func(_ bool, m map[string]any) bool {
			return m["t"] == "demo" && m["state"] == "ended" && m["reason"] == "device_lost"
		})
		t.Logf("after a power cut: the phone ended %s after the Mac was back", time.Since(from).Round(100*time.Millisecond))
		eventually(t, "the end of its order", func() bool { return w.build(t, order).Status == "cancelled" })
		if n := m.begun(t); n != begun {
			t.Errorf("another machine was made for a phone that is over: %d", n-begun)
		}
		w.paid(t, order, m) // what it ran
	}
	if code, body := w.ask(t, w.apiKey, "DELETE", "/"+id+"/demo-links/"+link.ID, ""); code != 204 {
		t.Errorf("DELETE of the link: %d %s", code, body)
	}
	if code, body := w.ofVisitor(t, "", "", `{"reference":"`+reference+`"}`, nil); code != 410 || !strings.Contains(body, "link_expired") {
		t.Errorf("start with a link that was ended: %d %s", code, body)
	}

	m.nothingLeft(t, reference, visit.ViewerKey, typed)
	for _, s := range w.services() {
		s.nothingLeft(t, reference, visit.ViewerKey, typed)
	}
	for _, text := range []string{reference, visit.ViewerKey, typed} {
		if strings.Contains(w.demos.out.String(), text) {
			t.Error("demo-gateway printed what only the visitor knows")
		}
	}
	if errors.Is(visit.ctx.Err(), context.DeadlineExceeded) {
		t.Error("it took too long")
	}
}
