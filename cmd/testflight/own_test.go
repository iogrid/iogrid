package main

import (
	"bytes"
	"strings"
	"testing"
)

// An app that has nothing at Apple yet: the way from the identifiers to the tester.

const tunnel = "NETWORK_EXTENSIONS"

func (s *stand) own(t *testing.T, step string) (*job, *bytes.Buffer, map[string][]byte) {
	j, out, kept := s.job(t, step)
	j.plan.Targets = []target{{Identifier: "com.example.app", Profile: "Own App", Name: "Own App", Capabilities: []string{tunnel}},
		{Identifier: "com.example.app.tunnel", Profile: "Own Tunnel", Name: "Own App Tunnel", Capabilities: []string{tunnel}}}
	j.plan.Country = "FRA"
	return j, out, kept
}

func says(t *testing.T, out *bytes.Buffer, all ...string) {
	t.Helper()
	for _, words := range all {
		if !strings.Contains(out.String(), words) {
			t.Errorf("it does not say %q:\n%s", words, out)
		}
	}
}

func changed(t *testing.T, s *stand, all ...string) {
	t.Helper()
	if len(s.changes) != len(all) {
		t.Errorf("%d changes, wants %d: %v", len(s.changes), len(all), s.changes)
		return
	}
	for i, begin := range all {
		if !strings.HasPrefix(s.changes[i], begin) {
			t.Errorf("change %d is %s, wants %s", i, s.changes[i], begin)
		}
	}
}

func TestIdentifiers_MakesWhatIsMissingAndThenNothing(t *testing.T) {
	s := newStand(t)
	// Apple's filter finds longer ones, and this one is not the plan's.
	s.things["/v1/bundleIds"] = append(s.things["/v1/bundleIds"], entry("bundleIds", "b3", map[string]any{"identifier": "com.example.app.longer", "name": "X", "platform": "IOS"}))
	s.late = 2
	j, out, _ := s.own(t, "identifiers")
	if err := j.identifiers(bg); err != nil {
		t.Fatal(err)
	}
	const app, ability = `POST /v1/bundleIds {"data":{"attributes":{"identifier":"com.example.app`, `POST /v1/bundleIdCapabilities {"data":{"attributes":{"capabilityType":"NETWORK_EXTENSIONS"},"relationships":{"bundleId":{"data":{"type":"bundleIds","id":"new`
	changed(t, s, app+`","name":"Own App","platform":"IOS"},"type":"bundleIds"}}`, ability+`3"`, app+`.tunnel","name":"Own App Tunnel","platform":"IOS"}`, ability+`4"`)
	says(t, out, "com.example.app: made now", tunnel+": switched on now", tunnel+" is on, as in the plan", "GAME_CENTER is on and not in the plan. That is normal")

	s.changes = nil
	s.on("new3", "PUSH_NOTIFICATIONS")
	out.Reset()
	if err := j.identifiers(bg); err != nil {
		t.Fatal(err)
	}
	changed(t, s)
	says(t, out, "com.example.app: there already", "com.example.app.tunnel: there already", "PUSH_NOTIFICATIONS is on and not in the plan, by somebody's order")
}

func TestIdentifiers_StopsBeforeItMakesAnything(t *testing.T) {
	for name, c := range map[string]struct{ identifier, called, platform, words string }{
		"another platform": {"com.example.app.tunnel", "Own App Tunnel", "MAC_OS", "for MAC_OS"},
		"another name":     {"com.example.app.tunnel", "Of somebody", "IOS", `with the name "Of somebody"`},
		"other letters":    {"com.example.App.Tunnel", "Own App Tunnel", "IOS", "com.example.App.Tunnel"},
	} {
		s := newStand(t)
		s.things["/v1/bundleIds"] = append(s.things["/v1/bundleIds"], entry("bundleIds", "b3", map[string]any{"identifier": c.identifier, "name": c.called, "platform": c.platform}))
		s.on("b3", tunnel)
		j, _, _ := s.own(t, "identifiers")
		err := j.identifiers(bg)
		t.Log(name)
		wants(t, err, "nothing was made")
		wants(t, err, c.words)
		changed(t, s) // also not the first one, which was free
	}
}

func TestIdentifiers_ProfilesThatAreThereStayValid(t *testing.T) {
	s := newStand(t)
	s.things["/v1/bundleIds"] = append(s.things["/v1/bundleIds"], entry("bundleIds", "b3", map[string]any{"identifier": "com.example.app", "name": "Own App", "platform": "IOS"}))
	s.on("b3", byApple...)
	s.things["/v1/bundleIds/b3/profiles"] = []map[string]any{entry("profiles", "p", map[string]any{"profileState": "ACTIVE"})}
	j, _, _ := s.own(t, "identifiers")
	wants(t, j.identifiers(bg), "has a profile, which Apple makes invalid")
	changed(t, s)
	// The app has an entry: it is in use, also when no profile shows it.
	s.things["/v1/bundleIds/b3/profiles"] = nil
	apps := s.things["/v1/apps"]
	s.things["/v1/apps"] = append(apps[:len(apps):len(apps)], entry("apps", "a9", map[string]any{"bundleId": "com.example.app"}))
	wants(t, j.identifiers(bg), "has an entry in App Store Connect")
	changed(t, s)
	s.things["/v1/apps"] = apps
	// A profile that is invalid already has nothing to lose.
	s.things["/v1/bundleIds/b3/profiles"] = []map[string]any{entry("profiles", "p", map[string]any{"profileState": "INVALID"})}
	if err := j.identifiers(bg); err != nil {
		t.Fatal(err)
	}
	changed(t, s, `POST /v1/bundleIdCapabilities `, `POST /v1/bundleIds `, `POST /v1/bundleIdCapabilities `)
}

func TestIdentifiers_WhatAppleRefuses(t *testing.T) {
	s := newStand(t)
	j, out, _ := s.own(t, "identifiers")
	const no = "An App ID with Identifier 'com.example.app' is not available. Please enter a different string."
	s.refuse["POST /v1/bundleIds"] = "409 " + no
	err := j.identifiers(bg)
	wants(t, err, no)
	wants(t, err, "Apple has not done it")
	says(t, out, "com.example.app.tunnel: not begun")
	s.refuse["POST /v1/bundleIds"] = "500 Something went wrong."
	wants(t, j.identifiers(bg), "Nobody knows whether Apple has done it")
	changed(t, s)

	// Half made: it says so, and the next run takes it from there.
	s.refuse = map[string]string{"POST /v1/bundleIdCapabilities": "403 Not with this key."}
	out.Reset()
	err = j.identifiers(bg)
	wants(t, err, "com.example.app is there, but without NETWORK_EXTENSIONS")
	wants(t, err, "Not with this key.")
	says(t, out, "com.example.app: made now", "com.example.app.tunnel: not begun")
	changed(t, s, "POST /v1/bundleIds ")
	s.refuse, s.changes = map[string]string{}, nil
	if err := j.identifiers(bg); err != nil {
		t.Fatal(err)
	}
	changed(t, s, "POST /v1/bundleIdCapabilities ", "POST /v1/bundleIds ", "POST /v1/bundleIdCapabilities ")
}

// The list of the step holds inside of the program, whatever a line of code asks for.
func TestIdentifiers_NothingElseIsSent(t *testing.T) {
	s := newStand(t)
	j, _, _ := s.own(t, "identifiers")
	for _, c := range [][2]string{{"PATCH", "/v1/bundleIds/b1"}, {"DELETE", "/v1/bundleIds/b1"}, {"DELETE", "/v1/bundleIdCapabilities/x"}, {"POST", "/v1/profiles"}, {"POST", "/v1/betaGroups"}} {
		_, err := j.send(bg, c[0], c[1], nil)
		wants(t, err, "is not on the list of the step identifiers")
	}
	j, _, _ = s.own(t, "look")
	wants(t, j.identifiers(bg), "is not on the list of the step look")
	changed(t, s)
}

func TestIdentifiers_Plan(t *testing.T) {
	good := func() *plan {
		return &plan{Targets: []target{{Identifier: "com.example.app", Name: "Own App", Capabilities: []string{tunnel}}, {Identifier: "org.example.app"}}}
	}
	if err := good().check("identifiers"); err != nil {
		t.Error(err)
	}
	for words, spoil := range map[string]func(*plan){
		"no target of the plan has a name": func(p *plan) { p.Targets[0].Name = "" },
		"has to be letters":                func(p *plan) { p.Targets[0].Name = "Own App (new)" },
		"is no capability":                 func(p *plan) { p.Targets[0].Capabilities = []string{"APP_GROUPS"} },
		"does not say the capabilities":    func(p *plan) { p.Targets[0].Capabilities = nil },
		"is none, or stands twice":         func(p *plan) { p.Targets[0].Identifier = "com.example.*" },
		"or stands twice": func(p *plan) {
			p.Targets[1] = target{Identifier: "com.example.App", Name: "Twice", Capabilities: []string{}}
		},
	} {
		p := good()
		spoil(p)
		wants(t, p.check("identifiers"), words)
	}
	s := newStand(t)
	j, out, _ := s.job(t, "identifiers")
	if err := j.identifiers(bg); err != nil {
		t.Error(err)
	}
	changed(t, s)
	says(t, out, "org.example.app: the plan has no name for it, so it is left as it is")
}

func TestOwn_ProfilesUploadInvite(t *testing.T) {
	s := newStand(t)
	j, _, _ := s.own(t, "profiles")
	wants(t, j.profiles(bg), "0 entries with identifier")
	j, _, _ = s.own(t, "identifiers")
	if err := j.identifiers(bg); err != nil {
		t.Fatal(err)
	}
	j, _, kept := s.own(t, "profiles")
	at := "/v1/bundleIds/new2/bundleIdCapabilities"
	has := s.things[at]
	s.things[at], s.changes = has[:len(byApple)], nil
	wants(t, j.profiles(bg), "com.example.app lacks NETWORK_EXTENSIONS, and a profile made now would lack it")
	changed(t, s)
	s.things[at] = has
	if err := j.profiles(bg); err != nil {
		t.Fatal(err)
	}
	changed(t, s, "POST /v1/profiles ", "POST /v1/profiles ")
	if !strings.Contains(s.changes[0], `"name":"Own App"`) || !strings.Contains(s.changes[1], `"name":"Own Tunnel"`) || len(kept) != 2 || kept["com.example.app.tunnel.mobileprovision"] == nil {
		t.Errorf("%v\n%v", s.changes, kept)
	}

	// The entry is there now, and it has no group yet.
	s.things["/v1/apps"] = append(s.things["/v1/apps"], entry("apps", "a3", map[string]any{"bundleId": "com.example.app"}))
	s.things["/v1/builds"] = []map[string]any{entry("builds", "new", map[string]any{"processingState": "VALID"})}
	s.things["/v1/betaGroups"], s.changes = nil, nil
	j, _, _ = s.own(t, "invite")
	j.plan.Internal = false
	wants(t, j.invite(bg), "makes no group for people from outside of the team")
	changed(t, s)
	j.plan.Internal = true
	if err := j.invite(bg); err != nil {
		t.Fatal(err)
	}
	changed(t, s, `POST /v1/betaGroups {"data":{"attributes":{"feedbackEnabled":true,"hasAccessToAllBuilds":false,"isInternalGroup":true,"name":"First"},"relationships":{"app":{"data":{"type":"apps","id":"a3"}}},"type":"betaGroups"}}`,
		`POST /v1/betaGroups/made/relationships/betaTesters {"data":[{"type":"betaTesters","id":"t1"}]}`,
		`POST /v1/betaGroups/made/relationships/builds {"data":[{"type":"builds","id":"new"}]}`)
}

func TestLook_AtAnAppThatIsNotThereYet(t *testing.T) {
	s := newStand(t)
	s.things["/v1/users"] = []map[string]any{
		entry("users", "u1", map[string]any{"username": "SAM@example.com", "roles": []string{"ACCOUNT_HOLDER", "ADMIN"}}),
		entry("users", "u2", map[string]any{"username": "somebody@example.com", "roles": []string{"DEVELOPER", "ADMIN"}})}
	s.things["/v1/profiles"] = []map[string]any{entry("profiles", "p1", map[string]any{"name": "Of somebody else", "profileState": "ACTIVE"}),
		entry("profiles", "p2", map[string]any{"name": "Own App", "profileState": "ACTIVE"})}
	s.things["/v1/betaGroups/g1/betaTesters"] = append(s.things["/v1/betaGroups/g1/betaTesters"], entry("betaTesters", "t1", map[string]any{"email": "sam@example.com", "state": "INSTALLED"}))
	s.things["/v1/builds"] = []map[string]any{entry("builds", "new", map[string]any{"version": "7", "processingState": "VALID"})}
	s.things["/v1/betaTesters"][0]["attributes"].(map[string]any)["inviteType"] = "EMAIL"
	j, out, _ := s.own(t, "look")
	if err := j.look(bg); err != nil {
		t.Fatal(err)
	}
	changed(t, s)
	says(t, out, "the app of the plan has no entry in App Store Connect yet", "identifier com.example.app.tunnel: not there", "ADMIN: 2", "DEVELOPER: 1",
		"roles of the tester of the plan: ACCOUNT_HOLDER ADMIN", "state=INSTALLED inviteType=EMAIL", `"Own App" of the plan`, "another one: ACTIVE", "other apps of the team: 2",
		"other app 2, its newest build: VALID, expired=false, for internal testers IN_BETA_TESTING", "other app 1, the tester of the plan: in one of its groups, INSTALLED")
	for _, no := range []string{"org.example", "Of somebody else", "@", "a1", "a2", "Friends"} {
		if strings.Contains(out.String(), no) {
			t.Errorf("it says %q:\n%s", no, out)
		}
	}
}

func TestLook_AtTheWholeEntry(t *testing.T) {
	s := newStand(t)
	s.things["/v1/apps/a1/appPriceSchedule"] = []map[string]any{entry("appPriceSchedules", "a1", nil)}
	s.things["/v1/apps/a1/betaAppReviewDetail"] = []map[string]any{entry("betaAppReviewDetails", "a1",
		map[string]any{"contactEmail": "somebody@example.com", "contactPhone": nil, "demoAccountRequired": false})}
	s.things["/v1/apps/a1/betaLicenseAgreement"] = []map[string]any{entry("betaLicenseAgreements", "a1", map[string]any{"agreementText": ""})}
	s.things["/v1/apps/a1/betaAppLocalizations"] = []map[string]any{}
	s.things["/v1/apps/a1/appStoreVersions"] = []map[string]any{entry("appStoreVersions", "v", map[string]any{"appVersionState": "PREPARE_FOR_SUBMISSION"})}
	s.things["/v1/builds"] = []map[string]any{entry("builds", "new", map[string]any{"version": "7", "expired": true, "processingState": "VALID"}),
		entry("builds", "old", map[string]any{"version": "6", "processingState": "INVALID"})}
	s.things["/v2/appAvailabilities/a1/territoryAvailabilities"][0]["relationships"] = map[string]any{"territory": map[string]any{"data": link{"territories", "FRA"}}}
	s.on("b1", tunnel)
	s.on("b2", byApple...)
	j, out, _ := s.job(t, "look")
	j.plan.Country = "FRA"
	if err := j.look(bg); err != nil {
		t.Fatal(err)
	}
	says(t, out, "nobody has answered yet", "PREPARE_FOR_SUBMISSION", "3 countries on the list", "FRA: available=true [PROCESSING_TO_AVAILABLE]", "prices: there",
		"filled in [contactEmail demoAccountRequired=false], empty [contactPhone]", "filled in [], empty [agreementText]", "texts for testers, in so many languages: 0",
		"builds, the newest first: 2", "7 of : VALID, expired=true", "6 of : INVALID, expired=false",
		`"Friends" internal=true every-build=false public-link=false people=1, the tester of the plan is in it: no`)
	if strings.Contains(out.String(), "somebody@") {
		t.Errorf("it names somebody:\n%s", out)
	}
	j.plan.Country = "ITA"
	out.Reset()
	if err := j.look(bg); err != nil {
		t.Fatal(err)
	}
	says(t, out, "ITA: not on the list")
	changed(t, s)
}

func TestLook_GoesOnBehindARefusal(t *testing.T) {
	s := newStand(t)
	s.refuse["GET /v1/users"] = "403 This key may not see people."
	s.refuse["GET /v1/apps/a1/appStoreVersions"] = "404 There is nothing."
	s.refuse["GET /v1/betaGroups"] = "403 Not for the app a2."
	j, out, _ := s.job(t, "look")
	if err := j.look(bg); err != nil {
		t.Fatal(err)
	}
	says(t, out, "the team: Apple says 403 REFUSED: No. This key may not see people.", "versions in the App Store: Apple says 404", "certificates: 3",
		"other app 1, the tester of the plan: Apple says 403 REFUSED: No. Not for the app {id}.", "other app 1, its newest build: none")
	// A question that Apple does not take is a fault of this program: the look goes on, and the run is red.
	s.refuse["GET /v1/users"] = "400 No such field."
	out.Reset()
	wants(t, j.look(bg), "No such field.")
	says(t, out, "other app 1, its newest build: none")
	changed(t, s)
}
