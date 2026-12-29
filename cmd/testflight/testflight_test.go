package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The lists are the promise of this program. A new line in them has to change this test, too.
func TestWhatItCanNeverDo(t *testing.T) {
	for what := range reads {
		if !strings.HasPrefix(what, "GET /v") {
			t.Errorf("%s only reads?", what)
		}
	}
	changes := 0
	for step, all := range writes {
		for _, what := range all {
			changes++
			if strings.HasPrefix(what, "DELETE") {
				t.Errorf("%s: %s takes something away", step, what)
			}
			if step == "identifiers" && (what == "POST /v1/bundleIds" || what == "POST /v1/bundleIdCapabilities") {
				continue
			}
			// Two writes name a resource of the forbidden list on purpose: declare answers for a build, and invite
			// adds one app (and nothing else) to what a team member may see. Both only add.
			ok := step == "declare" && what == "PATCH /v1/builds/{id}" ||
				step == "invite" && what == "POST /v1/users/{id}/relationships/visibleApps"
			for _, no := range []string{"certificates", "devices", "bundleId", "users", "appStore", "Submission", "/v1/apps", "/v1/builds"} {
				if strings.Contains(what, no) && !ok {
					t.Errorf("%s: %s", step, what)
				}
			}
		}
	}
	if changes != 14 || len(writes["look"]) != 0 {
		t.Errorf("%d changes are possible, %d of them while it looks", changes, len(writes["look"]))
	}
	for _, c := range []struct {
		step, method, path string
		may                bool
	}{
		{"look", "GET", "/v1/builds", true},
		{"look", "GET", "/v1/buildUploads/ab-12", true},
		{"look", "GET", "/v1/apps/1/appAvailabilityV2", true},
		{"look", "GET", "/v2/appAvailabilities/1/territoryAvailabilities", true},
		{"look", "POST", "/v2/appAvailabilities", false},
		{"look", "GET", "/v1/devices", false},
		{"look", "POST", "/v1/profiles", false},
		{"look", "POST", "/v1/bundleIds", false},
		{"look", "GET", "/v1/apps/1/betaAppReviewDetail", true},
		{"look", "PATCH", "/v1/betaAppReviewDetails/1", false},
		{"upload", "POST", "/v1/profiles", false},
		{"identifiers", "POST", "/v1/bundleIds", true},
		{"identifiers", "POST", "/v1/bundleIdCapabilities", true},
		{"identifiers", "GET", "/v1/bundleIds/ab/profiles", true},
		{"identifiers", "PATCH", "/v1/bundleIds/ab", false},
		{"identifiers", "DELETE", "/v1/bundleIds/ab", false},
		{"identifiers", "PATCH", "/v1/bundleIdCapabilities/ab", false},
		{"identifiers", "DELETE", "/v1/bundleIdCapabilities/ab", false},
		{"identifiers", "POST", "/v1/profiles", false},
		{"identifiers", "POST", "/v1/apps", false},
		{"identifiers", "POST", "/v1/certificates", false},
		{"profiles", "POST", "/v1/bundleIds", false},
		{"profiles", "POST", "/v1/bundleIdCapabilities", false},
		{"profiles", "POST", "/v1/profiles", true},
		{"profiles", "DELETE", "/v1/profiles/ab", false},
		{"profiles", "DELETE", "/v1/certificates/ab", false},
		{"profiles", "POST", "/v1/certificates", false},
		{"invite", "DELETE", "/v1/betaGroups/ab/relationships/betaTesters", false},
		{"invite", "POST", "/v1/betaGroups/ab/relationships/betaTesters", true},
		{"invite", "DELETE", "/v1/betaTesters/ab", false},
		{"invite", "POST", "/v1/users/ab/relationships/visibleApps", true},
		{"invite", "DELETE", "/v1/users/ab/relationships/visibleApps", false},
		{"look", "POST", "/v1/users/ab/relationships/visibleApps", false},
		{"upload", "PATCH", "/v1/buildUploadFiles/a_b-1", true},
		{"upload", "PATCH", "/v1/buildUploadFiles/a/../b", false},
		{"upload", "PATCH", "/v1/builds/ab", false},
		{"invite", "PATCH", "/v1/builds/ab", false},
		{"declare", "PATCH", "/v1/builds/ab", true},
		{"declare", "DELETE", "/v1/builds/ab", false},
	} {
		if got := (&apple{step: c.step}).allowed(c.method, c.path); got != c.may {
			t.Errorf("%s: %s %s: %v", c.step, c.method, c.path, got)
		}
	}
}

// stand is Apple on this machine: what it has been given, it gives back.
type stand struct {
	t       *testing.T
	srv     *httptest.Server
	things  map[string][]map[string]any // by path
	changes []string
	file    []byte
	states  []string          // of the upload, one for each question
	busy    int               // so many answers are 503 first
	late    int               // so many times what was just made is not there yet
	refuse  map[string]string // by method and path: the status, and what Apple says
}

func entry(kind, id string, fields map[string]any) map[string]any {
	return map[string]any{"type": kind, "id": id, "attributes": fields}
}

func newStand(t *testing.T) *stand {
	s := &stand{t: t, refuse: map[string]string{}, things: map[string][]map[string]any{
		"/v1/apps": {entry("apps", "a1", map[string]any{"bundleId": "org.example.app"}),
			entry("apps", "a2", map[string]any{"bundleId": "org.example.app.longer"})},
		"/v1/bundleIds": {entry("bundleIds", "b1", map[string]any{"identifier": "org.example.app"}),
			entry("bundleIds", "b2", map[string]any{"identifier": "org.example.app.tunnel"})},
		"/v1/certificates": {entry("certificates", "c1", map[string]any{"serialNumber": "0AB", "certificateType": "DISTRIBUTION",
			"expirationDate": time.Now().AddDate(1, 0, 0).Format("2006-01-02T15:04:05.000-0700")}),
			entry("certificates", "c2", map[string]any{"serialNumber": "CD", "certificateType": "DISTRIBUTION", "expirationDate": "2020-01-01T00:00:00Z"}),
			entry("certificates", "c3", map[string]any{"serialNumber": "EF", "certificateType": "DEVELOPMENT", "expirationDate": "2099-01-01T00:00:00Z"})},
		"/v1/profiles":                    {},
		"/v1/builds":                      {},
		"/v1/betaGroups":                  {entry("betaGroups", "g1", map[string]any{"name": "Friends", "isInternalGroup": true, "hasAccessToAllBuilds": false})},
		"/v1/betaGroups/g1/betaTesters":   {entry("betaTesters", "t9", map[string]any{"email": "somebody@example.com"})},
		"/v1/betaTesters":                 {entry("betaTesters", "t1", map[string]any{"email": "Sam@example.com", "state": "INSTALLED"})},
		"/v1/users":                       {},
		"/v1/appEncryptionDeclarations":   {},
		"/v1/apps/a1/appStoreVersions":    {},
		"/v1/apps/a1/appAvailabilityV2":   {entry("appAvailabilities", "a1", map[string]any{"availableInNewTerritories": false})},
		"/v1/apps/a1/buildUploads":        {},
		"/v1/builds/new/buildBetaDetail":  nil,
		"/v1/betaGroups/made/betaTesters": {},
		"/v2/appAvailabilities/a1/territoryAvailabilities": {
			entry("territoryAvailabilities", "x1", map[string]any{"available": true, "contentStatuses": []string{"PROCESSING_TO_AVAILABLE"}}),
			entry("territoryAvailabilities", "x2", map[string]any{"available": false, "contentStatuses": []string{"CANNOT_SELL"}}),
			entry("territoryAvailabilities", "x3", map[string]any{"available": false, "contentStatuses": []string{"CANNOT_SELL"}})},
	}}
	s.srv = httptest.NewTLSServer(s)
	t.Cleanup(s.srv.Close)
	return s
}

func (s *stand) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.busy > 0 {
		s.busy--
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	body, _ := io.ReadAll(r.Body)
	if strings.HasPrefix(r.URL.Path, "/store/") {
		if r.Header.Get("Authorization") != "" {
			s.t.Error("our token went to the store")
		}
		if r.Header.Get("X-Part") != r.URL.Path[len("/store/"):] {
			s.t.Error("Apple's own header is missing")
		}
		s.file = append(s.file, body...)
		return
	}
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		s.t.Errorf("%s without a token", r.URL.Path)
	}
	say := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"data": v}) }
	if no := s.refuse[r.Method+" "+r.URL.Path]; no != "" {
		status, _ := strconv.Atoi(no[:3])
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `{"errors":[{"code":"REFUSED","title":"No.","detail":%q}]}`, no[4:])
		return
	}
	if strings.HasSuffix(r.URL.Path, "/territoryAvailabilities") && r.URL.Query().Get("include") != "territory" {
		s.t.Error("without include=territory nobody knows which country it is")
	}
	if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/bundleIdCapabilities") {
		if s.late > 0 {
			s.late--
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Query().Has("limit") { // so does Apple, against its own description
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}
	if r.Method == http.MethodGet {
		switch all, is := s.things[r.URL.Path]; {
		case r.URL.Path == "/v1/buildUploads/u1":
			state := s.states[0]
			if len(s.states) > 1 {
				s.states = s.states[1:]
			}
			say(entry("buildUploads", "u1", map[string]any{"state": map[string]any{"state": state, "errors": []any{map[string]any{"code": "90000", "description": "why"}}}}))
		case is && len(all) > 0 && slices.Contains([]string{"appAvailabilityV2", "appPriceSchedule", "betaAppReviewDetail", "betaLicenseAgreement"}, path.Base(r.URL.Path)):
			say(all[0])
		case r.URL.Path == "/v1/betaTesters" && r.URL.Query().Get("filter[betaGroups]") != "":
			in := []map[string]any{}
			for _, g := range strings.Split(r.URL.Query().Get("filter[betaGroups]"), ",") {
				in = append(in, s.things["/v1/betaGroups/"+g+"/betaTesters"]...)
			}
			say(in)
		case r.URL.Path == "/v1/builds" && r.URL.Query().Get("include") == "buildBetaDetail":
			beta := []any{}
			for _, b := range all {
				id := "beta-" + b["id"].(string)
				b["relationships"] = map[string]any{"buildBetaDetail": map[string]any{"data": link{"buildBetaDetails", id}}}
				beta = append(beta, entry("buildBetaDetails", id, map[string]any{"internalBuildState": "IN_BETA_TESTING", "externalBuildState": "NOT_APPLICABLE"}))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": all, "included": beta})
		case r.URL.Path == "/v1/builds/new/buildBetaDetail":
			say(entry("buildBetaDetails", "new", map[string]any{"internalBuildState": "IN_BETA_TESTING"}))
		case strings.HasPrefix(r.URL.Path, "/v1/profiles/"):
			say([]any{entry("certificates", "c1", nil)})
		case r.URL.Path == "/v1/builds" && r.URL.Query().Get("filter[betaGroups]") != "":
			say([]any{})
		case is:
			say(all)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
		return
	}
	s.changes = append(s.changes, r.Method+" "+r.URL.Path+" "+string(body))
	w.WriteHeader(http.StatusCreated)
	var sent struct {
		Data struct {
			Attributes    map[string]any
			Relationships struct{ BundleID struct{ Data link } }
		}
	}
	_ = json.Unmarshal(body, &sent)
	switch r.URL.Path {
	case "/v1/profiles":
		id := ""
		for _, b := range s.things["/v1/bundleIds"] {
			if strings.Contains(string(body), `"id":"`+b["id"].(string)+`"`) {
				id = b["attributes"].(map[string]any)["identifier"].(string)
			}
		}
		f := sent.Data.Attributes
		f["profileState"], f["profileContent"] = "ACTIVE", base64.StdEncoding.EncodeToString([]byte("<string>TEAM."+id+"</string>packet-tunnel-provider"))
		p := entry("profiles", fmt.Sprintf("p%d", len(s.changes)), f)
		s.things[r.URL.Path] = append(s.things[r.URL.Path], p)
		say(p)
	case "/v1/bundleIds":
		b := entry("bundleIds", fmt.Sprintf("new%d", len(s.things[r.URL.Path])), sent.Data.Attributes)
		sent.Data.Attributes["platform"] = "UNIVERSAL" // so Apple shows it, also if IOS was ordered
		s.things[r.URL.Path] = append(s.things[r.URL.Path], b)
		s.things[r.URL.Path+"/"+b["id"].(string)+"/profiles"] = []map[string]any{}
		s.on(b["id"].(string), byApple...)
		say(b)
	case "/v1/bundleIdCapabilities":
		s.on(sent.Data.Relationships.BundleID.Data.ID, sent.Data.Attributes["capabilityType"].(string))
		say(entry("bundleIdCapabilities", "x", sent.Data.Attributes))
	case "/v1/buildUploads":
		say(entry("buildUploads", "u1", nil))
	case "/v1/buildUploadFiles":
		size := int(sent.Data.Attributes["fileSize"].(float64))
		op := func(n string, at, long int) map[string]any {
			return map[string]any{"method": "PUT", "url": s.srv.URL + "/store/" + n, "offset": at, "length": long,
				"requestHeaders": []any{map[string]string{"name": "X-Part", "value": n}}}
		}
		say(entry("buildUploadFiles", "f1", map[string]any{"uploadOperations": []any{op("1", 0, 4), op("2", 4, size-4)}}))
	case "/v1/betaGroups":
		s.things["/v1/betaGroups"] = append(s.things["/v1/betaGroups"], entry("betaGroups", "made", sent.Data.Attributes))
		say(entry("betaGroups", "made", nil))
	case "/v1/betaGroups/made/relationships/betaTesters", "/v1/betaTesters":
		s.things["/v1/betaGroups/made/betaTesters"] = []map[string]any{entry("betaTesters", "t1", map[string]any{"email": "sam@example.com", "state": "INVITED"})}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{}")
	case "/v1/appEncryptionDeclarations":
		say(entry("appEncryptionDeclarations", "e1", sent.Data.Attributes))
	default:
		_, _ = io.WriteString(w, "{}")
	}
}

// on switches capabilities on for an identifier.
func (s *stand) on(id string, names ...string) {
	at := "/v1/bundleIds/" + id + "/bundleIdCapabilities"
	for _, name := range names {
		s.things[at] = append(s.things[at], entry("bundleIdCapabilities", id+"_"+name, map[string]any{"capabilityType": name}))
	}
}

func (s *stand) job(t *testing.T, step string) (*job, *bytes.Buffer, map[string][]byte) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	a := newApple(&apiKey{issuer: "i", id: "k", key: key}, step)
	a.base, a.http = s.srv.URL, s.srv.Client()
	a.pause = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	sum := sha256.Sum256([]byte("the whole app"))
	yes, no := true, false
	out, kept := &bytes.Buffer{}, map[string][]byte{}
	return &job{apple: a, out: out, parts: s.srv.Client(),
		keep: func(name string, content []byte) error { kept[name] = content; return nil },
		plan: &plan{Targets: []target{{Identifier: "org.example.app", Profile: "App 2"}, {Identifier: "org.example.app.tunnel", Profile: "Tunnel 2"}}, Serial: "ab",
			Version: "2.0.0", Build: "1000", SHA256: hex.EncodeToString(sum[:]), Group: "First", Internal: true, Tester: "sam@example.com",
			Encryption: &encryption{"a try", &no, &yes, &no}}}, out, kept
}

func wants(t *testing.T, err error, words string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), words) {
		t.Errorf("%v, wants %q", err, words)
	}
}

func TestLook_ChangesNothing(t *testing.T) {
	s := newStand(t)
	s.busy = 2
	s.things["/v1/builds"] = []map[string]any{entry("builds", "new", map[string]any{"version": "7"})}
	j, out, _ := s.job(t, "look")
	if err := j.look(bg); err != nil {
		t.Fatal(err)
	}
	if len(s.changes) != 0 {
		t.Errorf("it changed something: %v", s.changes)
	}
	for _, words := range []string{"for internal testers IN_BETA_TESTING, for external ones NOT_APPLICABLE", "1 countries: available=true [PROCESSING_TO_AVAILABLE]",
		"2 countries: available=false [CANNOT_SELL]", "prices: not there"} {
		if !strings.Contains(out.String(), words) {
			t.Errorf("it does not say %q:\n%s", words, out)
		}
	}
}

var bg = context.Background()

func TestProfiles(t *testing.T) {
	s := newStand(t)
	j, out, kept := s.job(t, "profiles")
	if err := j.profiles(bg); err != nil {
		t.Fatal(err)
	}
	if len(s.changes) != 2 || len(kept) != 2 || !strings.Contains(s.changes[0], `"certificates":{"data":[{"type":"certificates","id":"c1"}]}`) || !strings.Contains(s.changes[0], "IOS_APP_STORE") {
		t.Errorf("%v\n%v", s.changes, kept)
	}
	if err := j.profiles(bg); err != nil || len(s.changes) != 2 {
		t.Errorf("the second run takes what is there: %v, %v", err, s.changes)
	}
	if !strings.Contains(out.String(), "made now: false") {
		t.Error(out)
	}
	s.things["/v1/profiles"][0]["attributes"].(map[string]any)["profileType"] = "IOS_APP_ADHOC"
	wants(t, j.profiles(bg), "is something else")
	for serial, words := range map[string]string{"CD": "has ended", "EF": "of the kind DEVELOPMENT", "12": "0 certificates"} {
		j.plan.Serial = serial
		wants(t, j.profiles(bg), words)
	}
	if len(s.changes) != 2 {
		t.Errorf("a refusal changed something: %v", s.changes)
	}
}

func TestUpload(t *testing.T) {
	file := filepath.Join(t.TempDir(), "app.ipa")
	if err := os.WriteFile(file, []byte("the whole app"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newStand(t)
	s.states = []string{"AWAITING_UPLOAD", "PROCESSING", "COMPLETE"}
	j, _, _ := s.job(t, "upload")
	if err := j.upload(bg, file); err != nil {
		t.Fatal(err)
	}
	if string(s.file) != "the whole app" || len(s.changes) != 3 || !strings.HasPrefix(s.changes[2], "PATCH /v1/buildUploadFiles/f1") {
		t.Errorf("%q %v", s.file, s.changes)
	}
	upload := func(state string) {
		s.changes, s.states = nil, []string{state}
		s.things["/v1/apps/a1/buildUploads"] = []map[string]any{entry("buildUploads", "u1", map[string]any{"state": map[string]any{"state": state}})}
	}
	upload("COMPLETE")
	if err := j.upload(bg, file); err != nil || len(s.changes) != 0 {
		t.Errorf("it is there already: %v %v", err, s.changes)
	}
	upload("AWAITING_UPLOAD")
	s.states = []string{"COMPLETE"}
	if err := j.upload(bg, file); err != nil || len(s.changes) != 3 {
		t.Errorf("one that never got its file counts for nothing: %v %v", err, s.changes)
	}
	upload("FAILED")
	wants(t, j.upload(bg, file), "not taken by Apple")
	if len(s.changes) != 3 {
		t.Errorf("one that failed counts for nothing: %v", s.changes)
	}
	upload("COMPLETE")
	s.things["/v1/betaGroups"][0]["attributes"].(map[string]any)["hasAccessToAllBuilds"] = true
	wants(t, j.upload(bg, file), "gets every build by itself")
	j.plan.SHA256 = "00"
	wants(t, j.upload(bg, file), "SHA-256")
	if len(s.changes) != 0 {
		t.Errorf("a refusal changed something: %v", s.changes)
	}
}

func TestCovers(t *testing.T) {
	p := func(at, long int64) part {
		return part{Method: "PUT", URL: "https://store.example/x", Offset: at, Length: long}
	}
	for name, c := range map[string]struct {
		parts []part
		good  bool
	}{
		"one": {[]part{p(0, 9)}, true}, "two": {[]part{p(0, 4), p(4, 5)}, true}, "none": {nil, false},
		"a gap": {[]part{p(0, 4), p(5, 4)}, false}, "twice": {[]part{p(0, 9), p(0, 9)}, false}, "short": {[]part{p(0, 8)}, false},
		"in the open": {[]part{{Method: "PUT", URL: "http://store.example/x", Length: 9}}, false},
	} {
		if err := covers(c.parts, 9); (err == nil) != c.good {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestInviteAndDeclare(t *testing.T) {
	s := newStand(t)
	s.things["/v1/builds"] = []map[string]any{entry("builds", "new", map[string]any{"processingState": "VALID"})}
	j, _, _ := s.job(t, "declare")
	if err := j.declare(bg); err != nil {
		t.Fatal(err)
	}
	if len(s.changes) != 1 || s.changes[0] != `PATCH /v1/builds/new {"data":{"attributes":{"usesNonExemptEncryption":false},"id":"new","type":"builds"}}` {
		t.Errorf("standard algorithms and not in France: %v", s.changes)
	}
	for said, words := range map[bool]string{false: "", true: "says that Apple needs a document"} {
		s.changes, s.things["/v1/builds"][0]["attributes"].(map[string]any)["usesNonExemptEncryption"] = nil, said
		if err := j.declare(bg); (err == nil) != (words == "") || err != nil && !strings.Contains(err.Error(), words) || len(s.changes) != 0 {
			t.Errorf("a build that says %t itself: %v %v", said, err, s.changes)
		}
	}
	yes, no := true, false
	for name, e := range map[string]*encryption{"in France": {"a try", &no, &yes, &yes}, "an algorithm of its own": {"a try", &yes, &no, &no}} {
		s.changes, j.plan.Encryption = nil, e
		if err := j.declare(bg); err != nil || len(s.changes) != 2 || !strings.HasPrefix(s.changes[0], "POST /v1/appEncryptionDeclarations ") ||
			!strings.Contains(s.changes[1], `"id":"new"`) {
			t.Errorf("%s: %v %v", name, err, s.changes)
		}
	}
	s.changes = nil
	j, out, _ := s.job(t, "invite")
	s.changes = nil
	if err := j.invite(bg); err != nil {
		t.Fatal(err)
	}
	if len(s.changes) != 3 || !strings.Contains(s.changes[0], `"hasAccessToAllBuilds":false`) || !strings.Contains(s.changes[1], `"id":"t1"`) ||
		!strings.Contains(s.changes[2], `"id":"new"`) || !strings.Contains(out.String(), "the tester is INVITED") {
		t.Errorf("%v\n%s", s.changes, out)
	}
	s.changes = nil
	j.plan.Group = "Friends"
	wants(t, j.invite(bg), "holds somebody else")
	s.things["/v1/builds"][0]["attributes"].(map[string]any)["processingState"] = "INVALID"
	wants(t, j.invite(bg), "INVALID")
	if len(s.changes) != 0 {
		t.Errorf("a refusal changed something: %v", s.changes)
	}
}

// A member who may see only named apps, and not the app of the plan, gets that one app added, so an internal
// tester can be added for an app that was just made. Nothing else about the member changes.
func TestInvite_GrantsTheAppToAMemberWhoCannotSeeIt(t *testing.T) {
	s := newStand(t)
	s.things["/v1/builds"] = []map[string]any{entry("builds", "new", map[string]any{"processingState": "VALID"})}
	s.things["/v1/users"] = []map[string]any{entry("users", "u1", map[string]any{"username": "sam@example.com", "allAppsVisible": false})}
	s.things["/v1/users/u1/relationships/visibleApps"] = []map[string]any{} // the app of the plan is not among them
	j, out, _ := s.job(t, "invite")
	if err := j.invite(bg); err != nil {
		t.Fatal(err)
	}
	changed(t, s, `POST /v1/betaGroups `,
		`POST /v1/users/u1/relationships/visibleApps {"data":[{"type":"apps","id":"a1"}]}`,
		`POST /v1/betaGroups/made/relationships/betaTesters `,
		`POST /v1/betaGroups/made/relationships/builds `)
	says(t, out, "may see", "the tester is INVITED")

	// A member who already sees the app is left alone: no app is added.
	s.changes = nil
	s.things["/v1/users/u1/relationships/visibleApps"] = []map[string]any{entry("apps", "a1", nil)}
	s.things["/v1/betaGroups"], s.things["/v1/betaGroups/made/betaTesters"] = s.things["/v1/betaGroups"][:1], nil
	if err := j.invite(bg); err != nil {
		t.Fatal(err)
	}
	for _, c := range s.changes {
		if strings.Contains(c, "visibleApps") {
			t.Errorf("it added an app to a member that already saw it: %v", s.changes)
		}
	}

	// One that sees all apps is left alone, too.
	s.changes = nil
	s.things["/v1/users"][0]["attributes"].(map[string]any)["allAppsVisible"] = true
	s.things["/v1/users/u1/relationships/visibleApps"] = []map[string]any{}
	s.things["/v1/betaGroups"], s.things["/v1/betaGroups/made/betaTesters"] = s.things["/v1/betaGroups"][:1], nil
	if err := j.invite(bg); err != nil {
		t.Fatal(err)
	}
	for _, c := range s.changes {
		if strings.Contains(c, "visibleApps") {
			t.Errorf("it added an app to a member that sees all apps: %v", s.changes)
		}
	}
}

func TestPlan(t *testing.T) {
	file := filepath.Join(t.TempDir(), "plan.json")
	try := func(text, step string) error {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := readPlan(file, step)
		return err
	}
	if err := try(`{"targets":[{"identifier":"org.example.app"}]}`, "look"); err != nil {
		t.Error(err)
	}
	wants(t, try(`{"targets":[{"identifier":"org.example.app"}]}`, "profiles"), "no serial")
	wants(t, try(`{"targets":[{"identifier":"a"}],"version":"1","build":"1","encryption":{"description":"x","france":false}}`, "declare"), "all four points")
	wants(t, try(`{"target":"somebody@example.com"}`, "look"), "no JSON of the kind")
	wants(t, run(bg, []string{"remove"}, os.Getenv, io.Discard), "no step")
}
