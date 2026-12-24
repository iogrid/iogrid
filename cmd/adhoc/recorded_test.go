package main

// Answers of the App Store Connect API as others have published them, with the names and ids of
// this package's tests. The stand-in answers in the same way.
//
//   - fastlane, spaceship/spec/connect_api/fixtures/provisioning, and codemagic-ci-cd/cli-tools,
//     tests/apple/resources/mocks: beside an entry stands "total": 0 with "limit": 2147483647.
//   - rorkai/App-Store-Connect-CLI, issue 2854: with include and a limit of 50 the same 0 stands
//     beside two capabilities, and these are all.
//   - TrogonStack/terraform-provider-appstoreconnect, pull request 23: the list of the
//     capabilities of one identifier refuses "limit" with 400 and holds all of them.

import (
	"encoding/json"
	"testing"
)

const recordedIdentifier = `{"data":[{"type":"bundleIds","id":"BUNDLE0001",
	"attributes":{"name":"Some App","identifier":"org.example.app","platform":"UNIVERSAL","seedId":"TEAM123456"},
	"relationships":{
		"bundleIdCapabilities":{"meta":{"paging":{"total":0,"limit":2147483647}},"links":{"self":"https://api.appstoreconnect.apple.com/v1/bundleIds/BUNDLE0001/relationships/bundleIdCapabilities"}},
		"profiles":{"meta":{"paging":{"total":0,"limit":2147483647}},"links":{"self":"https://api.appstoreconnect.apple.com/v1/bundleIds/BUNDLE0001/relationships/profiles"}}},
	"links":{"self":"https://api.appstoreconnect.apple.com/v1/bundleIds/BUNDLE0001"}}],
	"links":{"self":"https://api.appstoreconnect.apple.com/v1/bundleIds?filter%5Bidentifier%5D=org.example.app"},"meta":{"paging":{"total":1,"limit":200}}}`

const recordedCapabilities = `{"data":[
	{"type":"bundleIdCapabilities","id":"BUNDLE0001_IN_APP_PURCHASE","attributes":{"settings":null,"capabilityType":"IN_APP_PURCHASE"},"relationships":{"bundleId":{"links":{}}}},
	{"type":"bundleIdCapabilities","id":"BUNDLE0001_NETWORK_EXTENSIONS","attributes":{"settings":[],"capabilityType":"NETWORK_EXTENSIONS"}},
	{"type":"bundleIdCapabilities","id":"BUNDLE0001_PUSH_NOTIFICATIONS","attributes":{"settings":[{"key":"K","options":[{"key":"O"}]}],"capabilityType":"PUSH_NOTIFICATIONS"}}],
	"links":{"self":"https://api.appstoreconnect.apple.com/v1/bundleIds/BUNDLE0001/bundleIdCapabilities"},"meta":{"paging":{"total":3,"limit":2147483647}}}`

func TestAnswersAsOthersHaveSeenThem(t *testing.T) {
	a := newApple(t)
	a.refuse["GET /v1/bundleIds"] = []string{"200 " + recordedIdentifier}
	a.refuse["GET /v1/bundleIds/{id}/bundleIdCapabilities"] = []string{"200 " + recordedCapabilities}
	r := a.run(t, aPlan(), t.TempDir())
	if r.has(t, "org.example.app\n  identifier is there with the right capabilities: yes"); r.code != 0 {
		t.Errorf("exit code %d: %s", r.code, r.err)
	}
}

// The stand-in must not say more than Apple does: with a true number beside an entry a program that
// cannot read the real answers would look good here.
func TestTheStandInSaysNoMoreThanApple(t *testing.T) {
	a := newApple(t)
	a.addProfile("P", a.addBundle("org.example.app", "PUSH_NOTIFICATIONS").id, "CERTLIVE03", "DEVPHONE01", "DEVPHONE02")
	a.run(t, aPlan(), t.TempDir(), "--make")
	seen := 0
	for _, answer := range a.answers {
		var page struct{ Data any }
		if json.Unmarshal([]byte(answer), &page) != nil {
			continue
		}
		entries, many := page.Data.([]any)
		if !many {
			entries = []any{page.Data}
		}
		for _, e := range entries {
			entry, _ := e.(map[string]any)
			relations, _ := entry["relationships"].(map[string]any)
			for name, relation := range relations {
				meta, numbered := relation.(map[string]any)["meta"].(map[string]any)
				if numbered == (name == "bundleId") {
					t.Errorf("%s with a number: %v", name, numbered)
				} else if numbered && meta["paging"].(map[string]any)["total"] != 0.0 {
					t.Errorf("%s: %v", name, meta)
				}
				seen++
			}
		}
	}
	if seen == 0 {
		t.Error("no answer has a relation")
	}
}
