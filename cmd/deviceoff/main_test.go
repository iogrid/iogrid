package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const wanted = "iPhone 15 Pro Max"

// apple is a stand-in. It holds devices, and profiles with the devices that they name.
type apple struct {
	devices  []map[string]string // id, model, class, status
	profiles []map[string]string // id, name, type, state, devices
	orders   []string
	deaf     bool // it takes an order and does nothing
	breaks   bool // it does what is ordered, and the answer gets lost
	total    int  // what it says too much
}

func (a *apple) RoundTrip(r *http.Request) (*http.Response, error) {
	answer := func(code int, v any) (*http.Response, error) {
		raw, _ := json.Marshal(v)
		return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(raw)), Header: http.Header{}, Request: r}, nil
	}
	show := func(list []any, included ...any) (*http.Response, error) {
		return answer(200, map[string]any{"data": list, "included": included, "meta": map[string]any{"paging": map[string]any{"total": len(list) + a.total}}})
	}
	entry := func(d map[string]string) any {
		return map[string]any{"type": "devices", "id": d["id"], "attributes": map[string]any{
			"model": d["model"], "deviceClass": d["class"], "status": d["status"], "name": "SECRET-NAME", "udid": "SECRET-NUMBER"}}
	}
	path := r.URL.Path
	switch {
	case r.Method == http.MethodPatch:
		raw, _ := io.ReadAll(r.Body)
		a.orders = append(a.orders, path+" "+string(raw))
		for _, d := range a.devices {
			if !a.deaf && path == "/v1/devices/"+d["id"] {
				d["status"] = "DISABLED"
			}
		}
		if a.breaks {
			return nil, errors.New("lost")
		}
		return answer(200, map[string]any{"data": map[string]any{}})
	case path == "/v1/devices":
		var list []any
		for _, d := range a.devices {
			list = append(list, entry(d))
		}
		return show(list)
	case path == "/v1/profiles":
		var list []any
		for _, p := range a.profiles {
			list = append(list, map[string]any{"id": p["id"], "attributes": map[string]any{"name": p["name"], "profileType": p["type"], "profileState": p["state"]},
				"relationships": map[string]any{"bundleId": map[string]any{"data": map[string]any{"id": "B1"}}}})
		}
		return show(list, map[string]any{"id": "B1", "attributes": map[string]any{"identifier": "org.example.app"}})
	}
	for _, p := range a.profiles {
		if path == "/v1/profiles/"+p["id"]+"/devices" {
			var list []any
			for _, d := range a.devices {
				if strings.Contains(p["devices"], d["id"]) {
					list = append(list, entry(d))
				}
			}
			return show(list)
		}
	}
	return answer(404, map[string]any{})
}

func phone(id, model, status string) map[string]string {
	return map[string]string{"id": id, "model": model, "class": "IPHONE", "status": status}
}

func usual() *apple {
	return &apple{
		devices: []map[string]string{
			phone("HIS", wanted, "ENABLED"), phone("OTHER", "iPhone 13", "ENABLED"),
			{"id": "TAB", "model": wanted, "class": "IPAD", "status": "ENABLED"},
		},
		profiles: []map[string]string{
			{"id": "P1", "name": "one", "type": "IOS_APP_ADHOC", "state": "ACTIVE", "devices": "HIS OTHER"},
			{"id": "P2", "name": "two", "type": "IOS_APP_DEVELOPMENT", "state": "ACTIVE", "devices": "OTHER"},
			{"id": "P3", "name": "three", "type": "IOS_APP_ADHOC", "state": "INVALID", "devices": "HIS"},
			{"id": "P4", "name": "store", "type": "IOS_APP_STORE", "state": "ACTIVE"},
		},
	}
}

func start(t *testing.T, a *apple, args ...string) (code int, log, private string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := x509.MarshalPKCS8PrivateKey(key)
	env := map[string]string{issuerName: "issuer", keyIDName: "id", keyName: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw}))}
	file := filepath.Join(t.TempDir(), "private.txt")
	var said bytes.Buffer
	p := &program{apple: a, now: time.Now, sleep: func(time.Duration) {}, getenv: func(n string) string { return env[n] }, out: &said, err: &said}
	code = p.run(t.Context(), append([]string{"--model", wanted, "--out", file}, args...))
	written, _ := os.ReadFile(file)
	if strings.Contains(said.String()+string(written), "SECRET") {
		t.Errorf("a name or a number of a device got out: %s%s", &said, written)
	}
	for _, not := range []string{"HIS", "OTHER", "org.example", "one"} {
		if strings.Contains(said.String(), `"`+not) || strings.Contains(said.String(), not+"\n") && not != "one" {
			t.Errorf("the log names %s: %s", not, &said)
		}
	}
	return code, said.String(), string(written)
}

func states(a *apple) (all []string) {
	for _, d := range a.devices {
		all = append(all, d["id"]+" "+d["status"])
	}
	return all
}

func TestLookChangesNothing(t *testing.T) {
	a := usual()
	code, log, private := start(t, a)
	if code != 0 || len(a.orders) != 0 {
		t.Fatalf("exit %d, orders %q: %s", code, a.orders, log)
	}
	if want := "iPhones of that model: 1 on, 0 off\nother iPhones: 1 on\nprofiles that name it: 1\nnothing is changed\n"; log != want {
		t.Errorf("log: %s", log)
	}
	if !strings.Contains(private, `"one", IOS_APP_ADHOC, for "org.example.app"`) || strings.Contains(private, "two") || strings.Contains(private, "three") {
		t.Errorf("private: %s", private)
	}
}

func TestOffTakesTheOneAlone(t *testing.T) {
	for name, a := range map[string]*apple{"answered": usual(), "the answer gets lost": func() *apple { a := usual(); a.breaks = true; return a }()} {
		code, log, _ := start(t, a, "--off", "--profiles", "1")
		if code != 0 || !strings.Contains(log, "read back at Apple: it is off\nother iPhones: 1 on\n") {
			t.Errorf("%s: exit %d: %s", name, code, log)
		}
		if want := []string{"HIS DISABLED", "OTHER ENABLED", "TAB ENABLED"}; !slices.Equal(states(a), want) {
			t.Errorf("%s: %q", name, states(a))
		}
		if want := `/v1/devices/HIS {"data":{"type":"devices","id":"HIS","attributes":{"status":"DISABLED"}}}`; len(a.orders) != 1 || a.orders[0] != want {
			t.Errorf("%s: orders %q", name, a.orders)
		}
		// A look afterwards tells how it stands.
		if code, log, _ := start(t, a); code != 0 || !strings.HasPrefix(log, "iPhones of that model: 0 on, 1 off\nother iPhones: 1 on\n") {
			t.Errorf("%s, looked again: exit %d: %s", name, code, log)
		}
	}
}

func TestOffStops(t *testing.T) {
	for name, c := range map[string]struct {
		change   func(*apple)
		profiles string
	}{
		"both are of that model": {func(a *apple) { a.devices[1]["model"] = wanted }, "1"},
		"none is":                {func(a *apple) { a.devices[0]["model"] = "iPhone 15 Pro" }, "1"},
		"Apple has no model":     {func(a *apple) { a.devices[0]["model"] = "" }, "1"},
		"it is off already":      {func(a *apple) { a.devices[0]["status"] = "DISABLED" }, "1"},
		"another profile":        {func(a *apple) { a.profiles[1]["devices"] = "HIS" }, "1"},
		"a list is not whole":    {func(a *apple) { a.total = 1 }, "1"},
		"an id with a path":      {func(a *apple) { a.devices[0]["id"] = "../users/1" }, "1"},
	} {
		a := usual()
		c.change(a)
		before := states(a)
		if code, log, _ := start(t, a, "--off", "--profiles", c.profiles); code != 1 || len(a.orders) != 0 || !slices.Equal(before, states(a)) {
			t.Errorf("%s: exit %d, orders %q: %s", name, code, a.orders, log)
		}
	}
}

func TestOffWithoutEffectIsNoSuccess(t *testing.T) {
	a := usual()
	a.deaf = true
	if code, log, _ := start(t, a, "--off", "--profiles", "1"); code != 1 || !strings.Contains(log, "does not show it as off") {
		t.Errorf("exit %d: %s", code, log)
	}
}

func TestWrongCall(t *testing.T) {
	for _, args := range [][]string{{"--off"}, {"--profiles", "1"}, {"word"}, {"--model", ""}} {
		a := usual()
		if code, _, _ := start(t, a, args...); code != 2 || len(a.orders) != 0 {
			t.Errorf("%q: exit %d", args, code)
		}
	}
}

func TestGate(t *testing.T) {
	const own = "https://" + appleHost
	for _, c := range []struct {
		method, url, off, body string
		passes                 bool
	}{
		{"GET", own + "/v1/devices?limit=200", "", "", true},
		{"GET", own + "/v1/profiles/P1/devices", "", "", true},
		{"PATCH", own + "/v1/devices/HIS", "HIS", string(order("HIS")), true},
		{"PATCH", own + "/v1/devices/HIS", "", string(order("HIS")), false},
		{"PATCH", own + "/v1/devices/OTHER", "HIS", string(order("OTHER")), false},
		{"PATCH", own + "/v1/devices/HIS", "HIS", string(order("OTHER")), false},
		{"PATCH", own + "/v1/devices/HIS", "HIS", strings.Replace(string(order("HIS")), "DISABLED", "ENABLED", 1), false},
		{"POST", own + "/v1/devices", "HIS", "{}", false},
		{"DELETE", own + "/v1/profiles/P1", "HIS", "", false},
		{"GET", own + "/v1/certificates", "", "", false},
		{"GET", "https://example.org/v1/devices", "", "", false},
		{"GET", "http://" + appleHost + "/v1/devices", "", "", false},
	} {
		r, err := http.NewRequest(c.method, c.url, strings.NewReader(c.body))
		if err != nil {
			t.Fatal(err)
		}
		_, err = gate{c.off, usual()}.RoundTrip(r)
		if (err == nil) != c.passes {
			t.Errorf("%s: %v", fmt.Sprint(c), err)
		}
	}
}
