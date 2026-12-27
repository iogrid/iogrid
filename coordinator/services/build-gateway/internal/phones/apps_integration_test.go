//go:build integration

package phones

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/apk/apktest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/server"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

func zipOf(files ...string) string {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for i := 0; i < len(files); i += 2 {
		w, _ := z.Create(files[i])
		_, _ = io.WriteString(w, files[i+1])
	}
	_ = z.Close()
	return b.String()
}

const plist = "<plist><array><string>%s</string></array></plist>"

// send is what the browser of somebody does with a file that he has chosen.
func (e *env) send(workspace, name, body string) (*AppSent, error) {
	s := e.pod()
	u, err := s.Permit(bg, workspace, "somebody", name, int64(len(body)))
	if err != nil {
		return nil, err
	}
	return e.pod().Take(bg, u.Permit, strings.TrimPrefix(u.Path, appsPath), int64(len(body)), strings.NewReader(body))
}

func (e *env) nothingIsLeft() {
	e.t.Helper()
	if n := one[int](e, `SELECT count(*)::int FROM build_gateway_files`); n != 0 || len(e.files.Keys("")) != 0 {
		e.t.Errorf("%d files are counted, and the store has %v", n, e.files.Keys(""))
	}
	if n := one[int](e, `SELECT count(*)::int FROM build_gateway_builds`); n != 0 {
		e.t.Errorf("%d builds", n)
	}
}

// The journey of somebody who has no build: he chooses a file, makes a phone with it, opens it and pays for it.
func TestSent_AnAppFromADevice(t *testing.T) {
	e := newEnv(t)
	app := string(apktest.Shop.Unsigned())
	sent, err := e.send(theirs, "Our Shop (3)…1.apk", app)
	if err != nil || sent.App == "" || sent.Platform != builds.PlatformAndroid || sent.Artifact != "Our-Shop--3--1.apk" {
		t.Fatalf("%+v %v", sent, err)
	}
	apps, err := e.pod().Apps(bg, theirs)
	if err != nil || len(apps) != 1 || !apps[0].Sent || apps[0].BuildID != sent.BuildID {
		t.Fatalf("%+v %v", apps, err)
	}
	if all, err := e.builds.List(bg, builds.ListFilter{WorkspaceID: theirs}); err != nil || len(all) != 0 {
		t.Errorf("it is listed as a build: %+v %v", all, err)
	}
	p := e.make(theirs, sent.BuildID, NewPhone{})
	if p.App != sent.App {
		t.Errorf("%+v, the app is %q", p, sent.App)
	}
	d, _, err := e.pod().Open(bg, theirs, p.ID, Choice{})
	if err != nil {
		t.Fatal(err)
	}
	e.hold(d, demos.HoldRequest{As: demos.AsViewer, KeySHA256: hashOf(d.ViewerKey)})
	e.round(d)
	order := one[string](e, `SELECT order_id FROM build_gateway_demos WHERE id = $1`, d.ID)
	if h := e.credit.Hold(order); h == nil || h.WorkspaceID != theirs {
		t.Errorf("who pays: %+v", h)
	}
	b, err := e.builds.Get(bg, theirs, sent.BuildID)
	if err != nil || b.Artifacts[0].SizeBytes != int64(len(app)) || len(b.Artifacts[0].SHA256) != 64 {
		t.Errorf("%+v %v", b, err)
	}
}

// Nobody makes a phone with it: it goes after three days, like the results of builds.
func TestSent_IsDeletedIfNobodyNeedsIt(t *testing.T) {
	e := newEnv(t)
	first, err := e.send(ours, "Shop.apk", string(apktest.Shop.Unsigned()))
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.send(ours, "Shop.apk", string(apktest.Shop.Unsigned()))
	if err != nil {
		t.Fatal(err)
	}
	e.make(ours, second.BuildID, NewPhone{})
	e.sql(`UPDATE build_gateway_builds SET submitted_at = now() - interval '4 days', record = jsonb_set(record, '{finished_at}', to_jsonb(now() - interval '4 days'))`)
	if err := e.builds.Purge(bg); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int{first.BuildID: 0, second.BuildID: 1} {
		if b, err := e.builds.Get(bg, ours, id); err != nil || len(b.Artifacts) != want {
			t.Errorf("%+v %v, want %d files", b, err, want)
		}
	}
}

// What is refused, each with a word that the page has a sentence for. Nothing of it stays.
func TestSent_Refused(t *testing.T) {
	iphone, simulator := strings.Replace(plist, "%s", "iPhoneOS", 1), strings.Replace(plist, "%s", "iPhoneSimulator", 1)
	newer, part := apktest.Shop, apktest.Shop
	newer.MinSDK, part.Split = 35, "config.xxhdpi"
	for what, c := range map[string]struct {
		name, body string
		want       string
	}{
		"for real iPhones":          {"Shop.zip", zipOf("Shop.app/Info.plist", iphone, "Shop.app/Shop", "code"), "app_for_real_iphone"},
		"an .ipa":                   {"Shop.ipa", "", "app_for_real_iphone"},
		"an .ipa with another name": {"Shop.zip", zipOf("Payload/Shop.app/Info.plist", iphone), "app_for_real_iphone"},
		"no app at all":             {"holiday.zip", zipOf("a.jpg", "picture"), "no_app"},
		"two apps":                  {"Shop.zip", zipOf("A.app/Info.plist", simulator, "B.app/Info.plist", simulator), "no_app"},
		"a bundle":                  {"Shop.aab", "x", "app_is_bundle"},
		"a picture":                 {"a.png", "x", "wrong_file"},
		"no ending":                 {"Shop", "x", "wrong_file"},
		"empty":                     {"Shop.apk", "", "wrong_file"},
		"not a zip":                 {"Shop.zip", "this is a text", "package_not_an_app"},
		"not an apk":                {"Shop.apk", zipOf("a.txt", "a text"), "no_app"},
		"for another processor":     {"Shop.apk", string(apktest.Shop.Unsigned(apktest.File{Name: "lib/x86_64/libshop.so", Content: []byte("code")})), "app_wrong_processor"},
		"for a newer Android":       {"Shop.apk", string(newer.Unsigned()), "app_needs_newer_android"},
		"a part of an app":          {"Shop.apk", string(part.Unsigned()), "no_app"},
		"a path that leads out":     {"Shop.zip", zipOf("Shop.app/Info.plist", simulator, "Shop.app/../../evil", "x"), "package_unsafe_path"},
	} {
		t.Run(what, func(t *testing.T) {
			e := newEnv(t)
			_, err := e.send(ours, c.name, c.body)
			var no *demos.Refusal
			var problem *archive.Problem
			switch {
			case errors.As(err, &no) && no.Code == c.want:
			case errors.As(err, &problem) && problem.Code == c.want:
			default:
				t.Errorf("%v, want %s", err, c.want)
			}
			e.nothingIsLeft()
		})
	}
	e := newEnv(t)
	_, err := e.send(theirs, "Shop.zip", iosApp())
	refused(t, "an app for the iPhone from others", err, ErrIPhone)
	_, err = e.pod().Permit(bg, ours, "somebody", "Shop.apk", 251<<20)
	refused(t, "too large", err, demos.ErrTooLarge)
	_, err = e.pod().Permit(bg, ours, "somebody", "Shop.apk", 1<<62)
	refused(t, "much too large", err, demos.ErrTooLarge)
	if _, err = e.send(ours, "Shop.zip", iosApp()); err != nil {
		t.Errorf("an app for the simulator: %v", err)
	}
	e.off = true
	_, err = e.pod().Permit(bg, ours, "somebody", "Shop.apk", 100)
	refused(t, "switched off", err, demos.ErrOff)
}

// Builds and phones with Android are switched off: what is left for each workspace, and which sentence it gets.
func TestSent_WithoutAndroid(t *testing.T) {
	e := newEnv(t)
	e.noAndroid = true
	s := e.pod()
	if a, b := s.Platforms(ours), s.Platforms(theirs); !slices.Equal(a, []string{builds.PlatformIOS}) || b == nil || len(b) > 0 {
		t.Errorf("ours %v, theirs %v", a, b)
	}
	for workspace, want := range map[string][2]error{ours: {ErrAndroid, nil}, theirs: {demos.ErrOff, demos.ErrOff}} {
		for n, name := range []string{"Shop.apk", "Shop.zip"} {
			if _, err := s.Permit(bg, workspace, "somebody", name, 100); !errors.Is(err, want[n]) {
				t.Errorf("%s: %v, want %v", name, err, want[n])
			}
		}
	}
}

// The line breaks in the middle: nothing stays, and the same permit takes the file again.
func TestSent_CutInTheMiddle(t *testing.T) {
	e := newEnv(t)
	app := string(apktest.Shop.Unsigned())
	u, err := e.pod().Permit(bg, ours, "somebody", "Shop.apk", int64(len(app)))
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimPrefix(u.Path, appsPath)
	for what, body := range map[string]io.Reader{
		"it ends":  strings.NewReader(app[:len(app)/2]),
		"it fails": io.MultiReader(strings.NewReader(app[:len(app)/2]), broken{}),
	} {
		if _, err := e.pod().Take(bg, u.Permit, id, int64(len(app)), body); !errors.Is(err, builds.ErrBrokenOff) {
			t.Errorf("%s: %v", what, err)
		}
		e.nothingIsLeft()
	}
	if _, err := e.pod().Take(bg, u.Permit, id, int64(len(app)), strings.NewReader(app+"more")); err == nil {
		t.Error("more than was said")
	}
	e.nothingIsLeft()
	first, err := e.pod().Take(bg, u.Permit, id, int64(len(app)), strings.NewReader(app))
	if err != nil {
		t.Fatal(err)
	}
	// The answer was lost, and the browser sends it again.
	again, err := e.pod().Take(bg, u.Permit, id, int64(len(app)), strings.NewReader(app))
	if err != nil || again.BuildID != first.BuildID {
		t.Errorf("%+v %v", again, err)
	}
	if n := len(e.files.Keys("")); n != 1 {
		t.Errorf("%d files", n)
	}
}

// No room: he hears it before he sends the file, and also when others have filled it since then. Nothing stays of his.
func TestSent_WithoutRoom(t *testing.T) {
	app := string(apktest.Shop.Unsigned())
	for what, c := range map[string]struct {
		full  []string // each has as much as a workspace may
		want  error
		other error // for a workspace that has nothing
	}{
		"his own is full":   {[]string{ours}, builds.ErrTooMuchStored, nil},
		"the store is full": {[]string{"a", "b"}, builds.ErrStoreFull, builds.ErrStoreFull},
	} {
		t.Run(what, func(t *testing.T) {
			e := newEnv(t)
			early, err := e.pod().Permit(bg, ours, "somebody", "Shop.apk", int64(len(app)))
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range c.full {
				e.sql(`INSERT INTO build_gateway_files (key, build_id, place, workspace_id, bytes, touched_at) VALUES ($1, $1, 'a', $1, $2, now())`, w, int64(2500<<20))
			}
			if _, err := e.pod().Permit(bg, ours, "somebody", "Shop.apk", int64(len(app))); !errors.Is(err, c.want) {
				t.Errorf("before he sends it: %v, want %v", err, c.want)
			}
			if _, err := e.pod().Take(bg, early.Permit, strings.TrimPrefix(early.Path, appsPath), int64(len(app)), strings.NewReader(app)); !errors.Is(err, c.want) {
				t.Errorf("with a permit from before: %v, want %v", err, c.want)
			}
			if _, err := e.pod().Permit(bg, theirs, "somebody", "Shop.apk", int64(len(app))); !errors.Is(err, c.other) {
				t.Errorf("another workspace: %v, want %v", err, c.other)
			}
			e.sql(`DELETE FROM build_gateway_files WHERE bytes = $1`, int64(2500<<20))
			e.nothingIsLeft()
		})
	}
}

type broken struct{}

func (broken) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

// A permit is for one file of one workspace, for a quarter of an hour.
func TestSent_APermitIsForOneFile(t *testing.T) {
	e := newEnv(t)
	s := e.pod()
	app := string(apktest.Shop.Unsigned())
	size := int64(len(app))
	u, err := s.Permit(bg, ours, "somebody", "Shop.apk", size)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimPrefix(u.Path, appsPath)
	take := func(token, id string, size int64) error {
		_, err := s.Take(bg, token, id, size, strings.NewReader(app))
		return err
	}
	text, seal, _ := strings.Cut(u.Permit, ".")
	var p permit
	raw, _ := base64.RawURLEncoding.DecodeString(text)
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	p.Workspace = theirs
	forged, _ := json.Marshal(p)
	refused(t, "for another workspace", take(base64.RawURLEncoding.EncodeToString(forged)+"."+seal, id, size), ErrNoPermit)
	refused(t, "without a seal", take(text, id, size), ErrNoPermit)
	refused(t, "with an empty one", take(text+".", id, size), ErrNoPermit)
	refused(t, "nothing", take("", id, size), ErrNoPermit)
	refused(t, "for another build", take(u.Permit, newID(), size), ErrNoPermit)
	refused(t, "with another size", take(u.Permit, id, size-1), ErrNoPermit)
	refused(t, "without a size", take(u.Permit, id, -1), ErrNoPermit)
	other := e.podWith(e.demos(), "another text that the keys are made from")
	_, err = other.Take(bg, u.Permit, id, size, strings.NewReader(app))
	refused(t, "of another installation", err, ErrNoPermit)
	p.Workspace, p.Until = ours, time.Now().Add(-time.Second)
	late, _ := json.Marshal(p)
	text = base64.RawURLEncoding.EncodeToString(late)
	refused(t, "too late", take(text+"."+s.seal(text), id, size), ErrNoPermit)
	// A viewer's key is made from the same setting. It must be no seal.
	if s.viewerKey(text) == s.seal(text) {
		t.Error("the two kinds of keys are one")
	}
	e.nothingIsLeft()
}

// The whole way over HTTP, as gateway-bff and the browser call it.
func TestHTTP(t *testing.T) {
	e := newEnv(t)
	r := chi.NewRouter()
	r.Use(sharedserver.BodySize(server.LargerBodies)) // as main does it
	HTTP{Service: e.pod(), Token: "the token of the services", Callers: workload.NewReceiver(workload.BuildGateway, slog.New(slog.DiscardHandler)),
		Base: "https://builds.example", Origins: []string{"https://site.example"}}.Mount(r)
	call := func(method, path string, body string, header ...string) (int, map[string]any, http.Header) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		for i := 0; i < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var answer map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &answer)
		return w.Code, answer, w.Header()
	}
	const base = "/internal/v1/workspaces/" + ours + "/phones"
	token := []string{"Authorization", "Bearer the token of the services"}
	for _, wrong := range [][]string{nil, {"Authorization", "Bearer x"}} {
		if code, _, _ := call("GET", base, "", wrong...); code != 401 {
			t.Errorf("with %v: %d", wrong, code)
		}
	}
	film := make([]byte, sharedserver.JSONSize) // so it is larger than what other calls may bring
	_, _ = rand.Read(film)
	app := string(apktest.Shop.Unsigned(apktest.File{Name: "assets/film.mp4", Content: film}))
	code, u, _ := call("POST", base+"/apps", `{"file_name":"Shop.apk","user":"u","bytes":`+itoa(len(app))+`}`, token...)
	if code != 201 || !strings.HasPrefix(u["url"].(string), "https://builds.example/v1/phones/apps/") {
		t.Fatalf("%d %v", code, u)
	}
	at := strings.TrimPrefix(u["url"].(string), "https://builds.example")
	code, _, h := call("OPTIONS", at, "", "Origin", "https://site.example", "Access-Control-Request-Method", "PUT")
	if code != 204 || h.Get("Access-Control-Allow-Origin") != "https://site.example" || h.Get("Access-Control-Allow-Methods") != "PUT" ||
		!strings.Contains(h.Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Errorf("before the file: %d %v", code, h)
	}
	if code, a, h := call("PUT", at, app, "Origin", "https://evil.example", "Authorization", "Bearer "+u["permit"].(string)); code != 403 || a["error"] != "wrong_origin" || h.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("another website: %d %v", code, a)
	}
	if code, a, _ := call("PUT", at, app, "Origin", "https://site.example", "Authorization", "Bearer x"); code != 401 || a["error"] != "bad_permit" {
		t.Errorf("without the permit: %d %v", code, a)
	}
	code, sent, h := call("PUT", at, app, "Origin", "https://site.example", "Authorization", "Bearer "+u["permit"].(string))
	if code != 201 || sent["app"] == "" || h.Get("Access-Control-Allow-Origin") != "https://site.example" {
		t.Fatalf("%d %v", code, sent)
	}
	code, p, _ := call("POST", base, `{"name":"Mine","build_id":"`+sent["build_id"].(string)+`","user":"u"}`, token...)
	if code != 201 || p["name"] != "Mine" || p["state"] != "paused" || p["stays"] != true {
		t.Fatalf("%d %v", code, p)
	}
	one := base + "/" + p["id"].(string)
	code, d, h := call("POST", one+"/open", "", token...)
	if code != 201 || len(d["viewer_key"].(string)) != 43 || d["state"] != "waiting" || h.Get("Cache-Control") != "no-store" {
		t.Errorf("open: %d %v", code, d)
	}
	if code, again, _ := call("POST", one+"/open", "", token...); code != 200 || again["id"] != d["id"] || again["viewer_key"] != d["viewer_key"] {
		t.Errorf("open again: %d %v", code, again)
	}
	code, list, _ := call("GET", base, "", token...)
	if code != 200 || len(list["phones"].([]any)) != 1 || len(list["platforms"].([]any)) != 2 || len(list["keeps_data"].([]any)) != 2 || len(list["without_app"].([]any)) != 2 {
		t.Errorf("list: %d %v", code, list)
	}
	if c, _ := list["credit"].(map[string]any); c["available"] == nil || c["prices_per_minute"].(map[string]any)["android"] == nil {
		t.Errorf("credit: %v", list["credit"])
	}
	opening := list["phones"].([]any)[0].(map[string]any)["opening"].(map[string]any)
	if opening["number"] != 1.0 || opening["state"] != "waiting" {
		t.Errorf("opening: %v", opening)
	}
	if code, apps, _ := call("GET", base+"/apps", "", token...); code != 200 || len(apps["apps"].([]any)) != 1 || apps["most_bytes"] != float64(e.pod().demos.MostBytes()) {
		t.Errorf("apps: %d %v", code, apps)
	}
	e.credit.Away(true)
	if code, list, _ = call("GET", base, "", token...); code != 200 || list["credit"] != nil {
		t.Errorf("while billing-svc is away: %d %v", code, list)
	}
	e.credit.Away(false)
	for _, c := range []struct {
		method, path, body string
		code               int
		error              string
	}{
		{"PATCH", one, `{"name":"Emma"}`, 200, ""},
		{"PATCH", one, `{"name":""}`, 400, "wrong_name"},
		{"PATCH", one, `{"nom":"x"}`, 400, "invalid_body"},
		{"POST", one + "/pause", "", 204, ""},
		{"POST", one + "/pause", "", 204, ""},
		{"GET", one, "", 200, ""},
		{"DELETE", one, "", 204, ""},
		{"POST", one + "/open", "", 409, "phone_deleted"},
		{"POST", one + "/bring-back", "", 200, ""},
		{"POST", one + "/open", `{"version":3}`, 409, "no_such_version"},
		{"POST", one + "/open", `{"versoin":3}`, 400, "invalid_body"},
		{"POST", one + "/open", `{"now":true}`, 201, ""},
		{"GET", base + "/" + newID(), "", 404, "not_found"},
		{"GET", base + "/not-an-id", "", 404, "not_found"},
		{"POST", base, `{"build_id":"` + newID() + `"}`, 404, "not_found"},
		{"POST", base + "/apps", `{"file_name":"Shop.ipa","bytes":5}`, 422, "app_for_real_iphone"},
		{"POST", base + "/apps", `{"file_name":"Shop.txt","bytes":5}`, 400, "wrong_file"},
		{"POST", base + "/apps", `{"file_name":"Shop.apk","bytes":999999999999}`, 422, "app_too_large"},
	} {
		code, a, _ := call(c.method, c.path, c.body, token...)
		if got, _ := a["error"].(string); code != c.code || got != c.error {
			t.Errorf("%s %s %s: %d %v, want %d %s", c.method, c.path, c.body, code, a, c.code, c.error)
		}
	}
	// Without the service every route says so.
	r = chi.NewRouter()
	HTTP{Token: "the token of the services", Callers: workload.NewReceiver(workload.BuildGateway, slog.New(slog.DiscardHandler))}.Mount(r)
	if code, a, _ := call("GET", base, "", token...); code != 503 || a["error"] != "phones_unavailable" {
		t.Errorf("not set up: %d %v", code, a)
	}
	if code, _, _ := call("PUT", at, app); code != 503 {
		t.Errorf("not set up, a file: %d", code)
	}
	for _, large := range []string{"PUT /v1/phones/apps/{id}/", "PUT /v1/phones/{phone}/openings/{opening}/data"} {
		if _, there := server.LargerBodies[strings.TrimSuffix(large, "/")]; !there || !slices.Contains(chiRoutes(r), large) {
			t.Errorf("server.LargerBodies names another route: %v", chiRoutes(r))
		}
	}
}

func chiRoutes(r chi.Router) (all []string) {
	_ = chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		all = append(all, method+" "+route)
		return nil
	})
	return all
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }
