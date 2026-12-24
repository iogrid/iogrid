package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDryRunMakesNothing(t *testing.T) {
	a, dir := newApple(t), t.TempDir()
	r := a.run(t, aPlan(), dir)
	if r.code != 0 {
		t.Fatalf("exit code %d: %s", r.code, r.err)
	}
	a.wantMade(t)
	for _, q := range a.requests {
		if q.Method != "GET" {
			t.Errorf("%s %s", q.Method, q.URL.Path)
		}
	}
	const want = `dry run: yes, nothing is made at Apple
certificate of the plan is there: yes
it is for distribution: yes
it is valid: yes, days left: 199
devices of the plan that are registered iPhones: 2 of 2
a profile that is there can be read: none is active, so nobody knows yet
org.example.app
  identifier is there with the right capabilities: no
  capabilities to switch on: 2
  a profile that fits is there: no
  the name of the plan is free for a new one: yes
org.example.app.tunnel
  identifier is there with the right capabilities: no
  capabilities to switch on: 1
  a profile that fits is there: no
  the name of the plan is free for a new one: yes
Apple takes a token that can only read: yes
Whether another team has an identifier, Apple says only when it is made.
identifiers: 0 made, 0 there already, 0 unknown
capabilities: 0 made, 0 there already, 0 unknown
profiles: 0 made, 0 there already, 0 unknown
there is more to read, in apple-says.txt in the folder of --out
`
	if r.out != want || r.err != "" {
		t.Errorf("it says:\n%s%s\nnot:\n%s", r.out, r.err, want)
	}
	until := func(days int) string { return now.AddDate(0, 0, days).UTC().Format(time.DateOnly) }
	dated := fmt.Sprintf("Certificates of the team: 4\n  \"DEVELOPMENT\" until %s\n  \"DISTRIBUTION\" until %s\n  \"DISTRIBUTION\" until %s\n  \"IOS_DISTRIBUTION\" until %s\n\n",
		until(300), until(199), until(300), until(-1))
	if kept := files(t, dir); len(kept) != 1 || kept["apple-says.txt"] != dated {
		t.Errorf("it keeps %q, not %q", kept, dated)
	}
}

func TestMakeOnceAndNotTwice(t *testing.T) {
	a := newApple(t)
	a.page = 2 // everything comes in several pages
	dir := filepath.Join(t.TempDir(), "new", "folder")
	r := a.run(t, aPlan(), dir, "--make")
	if r.code != 0 {
		t.Fatalf("exit code %d: %s", r.code, r.err)
	}
	r.has(t, "dry run: no", `
made: 2 identifiers, 3 capabilities, 2 profiles
  identifier org.example.app with the name "Example App"
  capability "NETWORK_EXTENSIONS" for org.example.app
  capability "PUSH_NOTIFICATIONS" for org.example.app
  profile "Example App ad hoc" for org.example.app
  identifier org.example.app.tunnel with the name "Example App Tunnel"
  capability "NETWORK_EXTENSIONS" for org.example.app.tunnel
  profile "Example Tunnel ad hoc" for org.example.app.tunnel
profiles written: 2 of 2
`)
	a.wantMade(t, everything...)
	for _, p := range a.profiles {
		devices := slices.Sorted(slices.Values(p.related["devices"]))
		if !slices.Equal(devices, []string{"DEVPHONE01", "DEVPHONE02"}) || !slices.Equal(p.related["certificates"], []string{"CERTLIVE03"}) {
			t.Errorf("%v is for %v and %v", p.attributes["name"], devices, p.related["certificates"])
		}
	}
	first := files(t, dir)
	if len(first) != 2 || !strings.Contains(first["org.example.app.mobileprovision"], "PROFILE001") || !strings.Contains(first["org.example.app.tunnel.mobileprovision"], "PROFILE002") {
		t.Errorf("the folder holds %v", first)
	}

	dir = t.TempDir()
	r = a.run(t, aPlan(), dir, "--make")
	r.has(t, "made: 0 identifiers, 0 capabilities, 0 profiles", "profiles written: 2 of 2", "a profile that fits is there: yes")
	a.wantMade(t, everything...)
	if second := files(t, dir); r.code != 0 || len(second) != 2 || second["org.example.app.mobileprovision"] != first["org.example.app.mobileprovision"] {
		t.Errorf("exit code %d, the folder holds %v", r.code, second)
	}
	if r := a.run(t, aPlan(), ""); r.code != 0 {
		t.Errorf("a dry run afterwards: %s", r.text())
	}
	a.wantMade(t, everything...)
}

func TestCertificate(t *testing.T) {
	for name, c := range map[string]struct {
		id, serial string
		want       string // "" = it is taken
	}{
		"by its id":                        {"CERTLIVE03", "", ""},
		"by its serial":                    {"", "0CCC03", ""},
		"by its serial, as a Mac shows it": {"", "0c:cc:03", ""},
		"by a serial without the zero":     {"", "CCC03", ""},
		"by both":                          {"CERTLIVE03", "0CCC03", ""},
		"both, of two certificates":        {"CERTLIVE03", "0BBB02", "is not there"},
		"one that is gone":                 {"CERTGONE99", "", "is not there"},
		"a part of a serial":               {"", "CC03", "is not there"},
		"one for development":              {"CERTDEV001", "", "is not for distribution"},
		"one that has ended":               {"CERTOLD004", "", "has ended"},
	} {
		a, p := newApple(t), aPlan()
		p.Certificate.ID, p.Certificate.Serial = c.id, c.serial
		r := a.run(t, p, t.TempDir(), "--make")
		if c.want == "" {
			if r.code != 0 || len(a.profiles) != 2 || a.profiles[0].related["certificates"][0] != "CERTLIVE03" {
				t.Errorf("%s: exit code %d, %s", name, r.code, r.err)
			}
			continue
		}
		if r.code != exitStopped || len(a.made) > 0 {
			t.Errorf("%s: exit code %d, made %v", name, r.code, a.made)
		}
		r.has(t, c.want, "nothing was made at Apple")
	}
	// Two with one serial: nobody knows which one is meant.
	a, p := newApple(t), aPlan()
	a.certificates = append(a.certificates, certificate("CERTAGAIN5", "DISTRIBUTION", "0CCC03", 100))
	p.Certificate.ID, p.Certificate.Serial = "", "0CCC03"
	if r := a.run(t, p, t.TempDir(), "--make"); r.code != exitStopped || len(a.made) > 0 {
		t.Errorf("two with one serial: exit code %d, made %v", r.code, a.made)
	}
}

func TestDevices(t *testing.T) {
	for name, c := range map[string]struct {
		devices []string
		want    string
	}{
		"nobody's":            {[]string{"Alba's iPhone", "Emil's iPhone"}, "devices[1] of the plan is not the name of an iPhone that is registered at Apple, and this program registers none"},
		"other capitals":      {[]string{"alba's iPhone"}, "devices[0] of the plan is not the name of"},
		"only its beginning":  {[]string{"Alba"}, "devices[0] of the plan is not the name of"},
		"Apple's id":          {[]string{"DEVPHONE01"}, "devices[0] of the plan is not the name of"},
		"an iPad":             {[]string{"Dora's iPad"}, "devices[0] of the plan is no iPhone"},
		"switched off":        {[]string{"Cleo's old iPhone"}, "is switched off at Apple"},
		"a name of two":       {[]string{"iPhone"}, "devices[0] of the plan is the name of more than one device"},
		"a good one and that": {[]string{"Alba's iPhone", "iPhone"}, "devices[1] of the plan is the name of more than one device"},
	} {
		a, p := newApple(t), aPlan()
		p.Devices = c.devices
		r := a.run(t, p, t.TempDir(), "--make")
		if r.code != exitStopped || len(a.made) > 0 {
			t.Errorf("%s: exit code %d, made %v", name, r.code, a.made)
		}
		r.has(t, c.want)
	}
	// One is enough, and no other one comes along, also not from a profile that is there.
	a, p := newApple(t), aPlan()
	p.Devices = []string{"Alba's iPhone"}
	a.addProfile("Of three", a.addBundle("org.example.app.tunnel", "NETWORK_EXTENSIONS").id, "CERTLIVE03", "DEVPHONE01", "DEVPHONE02", "DEVTWIN005")
	r := a.run(t, p, t.TempDir(), "--make")
	if r.code != 0 || len(a.profiles) != 3 {
		t.Fatalf("exit code %d, %d profiles: %s", r.code, len(a.profiles), r.err)
	}
	for _, made := range a.profiles[1:] {
		if !slices.Equal(made.related["devices"], []string{"DEVPHONE01"}) {
			t.Errorf("%v is for %v", made.attributes["name"], made.related["devices"])
		}
	}
	r.has(t, "org.example.app.mobileprovision: ends 2027-07-11, iPhones: 1,", "org.example.app.tunnel.mobileprovision: ends 2027-07-11, iPhones: 1,")
}

// The first look: which iPhones are there. Only the private file has their names, and nothing
// has their numbers.
func TestIPhones(t *testing.T) {
	a, dir := newApple(t), t.TempDir()
	a.page = 2
	r := a.run(t, noPlan, dir)
	if want := "nothing is made at Apple\nregistered iPhones that a plan can name: 2\nthere is more to read, in apple-says.txt in the folder of --out\n"; r.code != 0 || r.text() != want {
		t.Errorf("exit code %d, it says:\n%s", r.code, r.text())
	}
	const want = `The iPhones that are registered at Apple, by the name that a plan has to use:
  "Alba's iPhone"
  "Bruno's iPhone"
  "Cleo's old iPhone"   not for a plan: it is switched off at Apple
  "iPhone"   not for a plan: another device has the same name
  "iPhone"   not for a plan: another device has the same name

`
	if got := files(t, dir); len(got) != 1 || got["apple-says.txt"] != want {
		t.Errorf("it writes down:\n%v", got)
	}
	for _, r := range a.requests {
		if r.Method+" "+r.URL.Path != "GET /v1/devices" {
			t.Errorf("Apple was asked: %s %s", r.Method, r.URL.Path)
		}
	}
	a.wantMade(t)
	// What it cannot do: without a place for the names, with an old one, with --make.
	asked := len(a.requests)
	a.run(t, noPlan, "").has(t, "--out is needed")
	a.run(t, noPlan, dir).has(t, "the folder of --out is not empty")
	a.refuse["GET /v1/devices"] = []string{denied, denied}
	if r := a.run(t, noPlan, t.TempDir()); r.code != exitStopped || strings.Contains(r.out, "registered") || len(a.requests) != asked+2 {
		t.Errorf("exit code %d, %d requests: %s", r.code, len(a.requests)-asked, r.text())
	}
}

func TestIdentifierThatIsThere(t *testing.T) {
	t.Run("with the right capabilities it is used as it is", func(t *testing.T) {
		a := newApple(t)
		a.byItself = []string{"GAME_CENTER", "IN_APP_PURCHASE"}
		a.addBundle("org.example.app", "PUSH_NOTIFICATIONS", "NETWORK_EXTENSIONS").attributes["platform"] = "UNIVERSAL"
		a.addBundle("org.example.app.tunnel", "NETWORK_EXTENSIONS")
		if r := a.run(t, aPlan(), t.TempDir(), "--make"); r.code != 0 {
			t.Errorf("exit code %d: %s", r.code, r.err)
		}
		a.wantMade(t, "profiles Example App ad hoc", "profiles Example Tunnel ad hoc")
	})
	for name, c := range map[string]struct {
		has  []string
		want string
	}{
		"one is missing":        {[]string{"NETWORK_EXTENSIONS"}, "Missing: PUSH_NOTIFICATIONS. More: none. It has the name of the plan: no"},
		"one more":              {[]string{"NETWORK_EXTENSIONS", "PUSH_NOTIFICATIONS", "APP_GROUPS"}, "Missing: none. More: APP_GROUPS"},
		"one that is not known": {[]string{"NETWORK_EXTENSIONS", "PUSH_NOTIFICATIONS", "SOMETHING_NEW"}, "Missing: none. More: SOMETHING_NEW"},
		"others":                {[]string{"WALLET"}, "Missing: NETWORK_EXTENSIONS PUSH_NOTIFICATIONS. More: WALLET"},
	} {
		t.Run(name, func(t *testing.T) {
			a := newApple(t)
			bundle := a.addBundle("org.example.app", c.has...)
			before := slices.Clone(bundle.related["bundleIdCapabilities"])
			r := a.run(t, aPlan(), t.TempDir(), "--make")
			if r.code != exitStopped || !slices.Equal(before, bundle.related["bundleIdCapabilities"]) {
				t.Errorf("exit code %d, the identifier has %v", r.code, bundle.related)
			}
			a.wantMade(t) // not even the other identifier
			r.has(t, "org.example.app is there with other capabilities than in the plan. "+c.want, "This program does not change it", "nothing was made")
		})
	}
	t.Run("not for iPhones", func(t *testing.T) {
		a := newApple(t)
		a.addBundle("org.example.app", "PUSH_NOTIFICATIONS", "NETWORK_EXTENSIONS").attributes["platform"] = "MAC_OS"
		a.run(t, aPlan(), t.TempDir(), "--make").has(t, "org.example.app is there, but not for iPhones")
		a.wantMade(t)
	})
	t.Run("a longer one is another one", func(t *testing.T) {
		a := newApple(t)
		a.addBundle("org.example.app.tunnel", "NETWORK_EXTENSIONS")
		if r := a.run(t, aPlan(), t.TempDir(), "--make"); r.code != 0 {
			t.Errorf("exit code %d: %s", r.code, r.err)
		}
		a.wantMade(t, append(slices.Clone(everything[:4]), everything[6])...)
	})
	t.Run("a capability without a name", func(t *testing.T) {
		for _, name := range []string{"null", `""`, `"TWO WORDS"`} {
			a, dir := newApple(t), t.TempDir()
			a.addBundle("org.example.app", "PUSH_NOTIFICATIONS")
			a.refuse["GET /v1/bundleIds/{id}/bundleIdCapabilities"] = []string{`200 {"data":[
				{"type":"bundleIdCapabilities","id":"B1_PUSH_NOTIFICATIONS","attributes":{"settings":null,"capabilityType":"PUSH_NOTIFICATIONS"}},
				{"type":"bundleIdCapabilities","id":"B1_NEW","attributes":{"settings":null,"capabilityType":` + name + `}}],"links":{},"meta":{"paging":{"total":2,"limit":2147483647}}}`}
			r := a.run(t, aPlan(), dir, "--make")
			r.has(t, "org.example.app: 1 of its 2 capabilities have no name that this program can read, so it cannot decide", "nothing was made")
			a.wantMade(t)
			says, _ := strconv.Unquote(strings.Replace(name, "null", `""`, 1))
			want := `The capabilities of org.example.app: this program was shown 2.
  "bundleIdCapabilities" "B1_PUSH_NOTIFICATIONS", capabilityType "PUSH_NOTIFICATIONS"
  "bundleIdCapabilities" "B1_NEW", capabilityType ` + strconv.Quote(says)
			if kept := files(t, dir)["apple-says.txt"]; r.code != exitStopped || !strings.Contains(kept, want) {
				t.Errorf("exit code %d, it keeps %q", r.code, kept)
			}
		}
	})
	t.Run("an identifier that is there two times", func(t *testing.T) {
		a, dir := newApple(t), t.TempDir()
		a.addBundle("org.example.app", "PUSH_NOTIFICATIONS", "NETWORK_EXTENSIONS")
		a.addBundle("org.example.app").attributes["platform"] = "MAC_OS"
		a.run(t, aPlan(), dir, "--make").has(t, "org.example.app: Apple shows it 2 times, so this program cannot decide")
		a.wantMade(t)
		if kept := files(t, dir)["apple-says.txt"]; !strings.Contains(kept, `"BUNDLE0002", identifier "org.example.app", platform "MAC_OS"`) {
			t.Errorf("it keeps %q", kept)
		}
	})
	t.Run("many capabilities", func(t *testing.T) {
		a := newApple(t)
		var many []string
		for i := range 60 {
			many = append(many, "NEW_"+strings.Repeat("X", i+1))
		}
		a.addBundle("org.example.app", many...)
		a.run(t, aPlan(), t.TempDir(), "--make").has(t, "with other capabilities than in the plan. Missing: NETWORK_EXTENSIONS PUSH_NOTIFICATIONS. More: NEW_X ", " "+many[59]+".")
		a.wantMade(t)
	})
	t.Run("its list is there a moment later", func(t *testing.T) {
		for times, want := range map[int]int{tries - 1: 0, tries: exitStopped} {
			a := newApple(t)
			a.addBundle("org.example.app", "PUSH_NOTIFICATIONS", "NETWORK_EXTENSIONS")
			a.refuse["GET /v1/bundleIds/{id}/bundleIdCapabilities"] = slices.Repeat([]string{`404 {"errors":[{"code":"NOT_FOUND"}]}`}, times)
			if r := a.run(t, aPlan(), t.TempDir(), "--make"); r.code != want || want != 0 && len(a.made) > 0 {
				t.Errorf("%d times 404: exit code %d, made %v: %s", times, r.code, a.made, r.err)
			}
		}
	})
}

func TestIdentifierOfAnotherTeam(t *testing.T) {
	a := newApple(t)
	a.taken["org.example.app.tunnel"] = true
	dir := t.TempDir()
	r := a.run(t, aPlan(), dir, "--make")
	if r.code != exitStopped {
		t.Errorf("exit code %d", r.code)
	}
	a.wantMade(t, everything[:4]...)
	r.has(t, "org.example.app.tunnel: Apple answers 409, ENTITY_ERROR.ATTRIBUTE.INVALID (/data/attributes/identifier). The identifier is not free: another team has it, or somebody of your own team has made it a moment ago. Look on Apple's website",
		"made: 1 identifiers, 2 capabilities, 1 profiles", "profiles written: 1 of 2")
	// Apple's own words name a device here. They are in the file and not in the log.
	if kept := files(t, dir); len(kept) != 2 || !strings.Contains(kept["apple-says.txt"], "Alba's iPhone") {
		t.Errorf("the folder holds %v", kept)
	}
	if !slices.Equal(r.waits, []time.Duration{settle}) { // for the capabilities of the first one
		t.Errorf("it waited %v for something that does not change", r.waits)
	}

	// After a try that was lost nobody can be sure who has it.
	a = newApple(t)
	a.taken["org.example.app"], a.refuse["POST /v1/bundleIds"] = true, []string{busy}
	r = a.run(t, aPlan(), t.TempDir(), "--make")
	r.has(t, "Apple answers 409", "The order may have worked all the same", "It was not seen at Apple up to now", "unknown: these may have been made\n  identifier org.example.app with")
	if a.wantMade(t); r.code != exitUnsure {
		t.Errorf("exit code %d", r.code)
	}

	a, p := newApple(t), aPlan()
	p.Apps[0].Name = "Forbidden"
	a.run(t, p, t.TempDir(), "--make").has(t, "Apple does not take the name in the plan")
}

func TestProfileThatIsThere(t *testing.T) {
	for name, c := range map[string]struct {
		change func(a *apple, p *thing)
		fits   bool
	}{
		"it fits":                      {func(*apple, *thing) {}, true},
		"under another name":           {func(_ *apple, p *thing) { p.attributes["name"] = "By hand" }, true},
		"its devices in another order": {func(_ *apple, p *thing) { p.related["devices"] = []string{"DEVPHONE02", "DEVPHONE01"} }, true},
		"another certificate":          {func(_ *apple, p *thing) { p.related["certificates"] = []string{"CERTOTHER2"} }, false},
		"two certificates":             {func(_ *apple, p *thing) { p.related["certificates"] = []string{"CERTLIVE03", "CERTOTHER2"} }, false},
		"a device less":                {func(_ *apple, p *thing) { p.related["devices"] = []string{"DEVPHONE01"} }, false},
		"a device more":                {func(_ *apple, p *thing) { p.related["devices"] = append(p.related["devices"], "DEVTWIN005") }, false},
		"another device":               {func(_ *apple, p *thing) { p.related["devices"] = []string{"DEVPHONE01", "DEVTWIN005"} }, false},
		"for another identifier":       {func(a *apple, p *thing) { p.related["bundleId"] = []string{a.addBundle("org.example.other").id} }, false},
		"it is invalid":                {func(_ *apple, p *thing) { p.attributes["profileState"] = "INVALID" }, false},
		"it has ended":                 {func(_ *apple, p *thing) { p.attributes["expirationDate"] = "2026-12-24T11:59:59.000+00:00" }, false},
		"for the App Store":            {func(_ *apple, p *thing) { p.attributes["profileType"] = "IOS_APP_STORE" }, false},
		"for development":              {func(_ *apple, p *thing) { p.attributes["profileType"] = "IOS_APP_DEVELOPMENT" }, false},
	} {
		t.Run(name, func(t *testing.T) {
			a, plan := newApple(t), aPlan()
			plan.Apps = plan.Apps[1:]
			bundle := a.addBundle("org.example.app.tunnel", "NETWORK_EXTENSIONS")
			old := a.addProfile("Example Tunnel ad hoc", bundle.id, "CERTLIVE03", "DEVPHONE01", "DEVPHONE02")
			c.change(a, old)
			before, _ := json.Marshal([]any{old.attributes, old.related})
			dir := t.TempDir()
			r := a.run(t, plan, dir, "--make")
			if r.code != 0 {
				t.Fatalf("exit code %d: %s", r.code, r.err)
			}
			if after, _ := json.Marshal([]any{old.attributes, old.related}); string(after) != string(before) {
				t.Errorf("the old profile was changed: %s", after)
			}
			want := "PROFILE001"
			if c.fits {
				a.wantMade(t)
			} else {
				a.wantMade(t, "profiles Example Tunnel ad hoc 2")
				want = "PROFILE002"
			}
			if got := files(t, dir)["org.example.app.tunnel.mobileprovision"]; !strings.Contains(got, want) {
				t.Errorf("the file holds %q", got)
			}
			// And again: now there is one that fits.
			made := slices.Clone(a.made)
			a.run(t, plan, t.TempDir(), "--make").has(t, "made: 0 identifiers, 0 capabilities, 0 profiles")
			a.wantMade(t, made...)
		})
	}
	t.Run("more devices than Apple shows", func(t *testing.T) {
		a, plan := newApple(t), aPlan()
		plan.Apps, plan.Devices = plan.Apps[1:], nil
		var ids, names []string
		for i := range 60 {
			d := device("DEVMANY"+strings.Repeat("0", i+1), "Phone "+strings.Repeat("I", i+1), "IPHONE", "ENABLED", 100+i)
			a.devices, ids, names = append(a.devices, d), append(ids, d.id), append(names, d.attributes["name"].(string))
		}
		plan.Devices = names[:mostDevices]
		a.addProfile("Of all", a.addBundle("org.example.app.tunnel", "NETWORK_EXTENSIONS").id, "CERTLIVE03", ids...)
		if r := a.run(t, plan, t.TempDir(), "--make"); r.code != 0 {
			t.Errorf("exit code %d: %s", r.code, r.err)
		}
		a.wantMade(t, "profiles Example Tunnel ad hoc")
	})
	t.Run("of several the one with the name of the plan, then the last to end", func(t *testing.T) {
		a, plan := newApple(t), aPlan()
		plan.Apps = plan.Apps[1:]
		id := a.addBundle("org.example.app.tunnel", "NETWORK_EXTENSIONS").id
		for _, days := range []int{20, 90, 50} {
			a.addProfile("P", id, "CERTLIVE03", "DEVPHONE01", "DEVPHONE02").attributes["expirationDate"] = now.AddDate(0, 0, days).Format(time.RFC3339)
		}
		dir := t.TempDir()
		a.run(t, plan, dir, "--make")
		if got := files(t, dir)["org.example.app.tunnel.mobileprovision"]; !strings.Contains(got, "PROFILE002") {
			t.Errorf("it took %q", got)
		}
		a.addProfile("Example Tunnel ad hoc", id, "CERTLIVE03", "DEVPHONE01", "DEVPHONE02").attributes["expirationDate"] = now.AddDate(0, 0, 10).Format(time.RFC3339)
		dir = t.TempDir()
		a.run(t, plan, dir, "--make")
		if got := files(t, dir)["org.example.app.tunnel.mobileprovision"]; !strings.Contains(got, "PROFILE004") {
			t.Errorf("it took %q", got)
		}
		a.wantMade(t)
	})
}

// Before anything is made, a run reads a profile of the team as it will read the new ones.
func TestTriesAProfileFirst(t *testing.T) {
	for _, kind := range []string{"certificates", "devices"} {
		a := newApple(t)
		other := a.addBundle("org.example.other").id
		a.addProfile("Store", other, "CERTOTHER2").attributes["profileType"] = "IOS_APP_STORE"
		a.refuse["GET /v1/profiles/{id}/"+kind] = []string{`400 {"errors":[{"code":"PARAMETER_ERROR.ILLEGAL"}]}`}
		r := a.run(t, aPlan(), t.TempDir(), "--make")
		if r.has(t, "nothing was made", "the "+kind+" of a profile: Apple answers 400, PARAMETER_ERROR.ILLEGAL"); r.code != exitStopped {
			t.Errorf("exit code %d", r.code)
		}
		a.wantMade(t)
		a.run(t, aPlan(), t.TempDir()).has(t, "a profile that is there can be read: yes, certificates in it: 1, devices: 0\n")
		// The one that is most like the new ones.
		a.addProfile("Ad hoc", other, "CERTOTHER2", "DEVPHONE01", "DEVPAD0004", "DEVTWIN005")
		a.run(t, aPlan(), t.TempDir()).has(t, "a profile that is there can be read: yes, certificates in it: 1, devices: 3\n")
	}
	a := newApple(t)
	a.refuse["GET /v1/profiles"] = []string{`200 {"data":[{"type":"profiles","id":"P1","attributes":{"name":"N","profileState":"ACTIVE"}}],"links":{},"meta":{"paging":{"total":1,"limit":200}}}`}
	a.run(t, aPlan(), t.TempDir(), "--make").has(t, "one of the profiles comes without its bundleId, so this program cannot decide")
	a.wantMade(t)
	// An old one may be without it, and says nothing about the new ones.
	a.refuse["GET /v1/profiles"] = []string{`200 {"data":[{"type":"profiles","id":"P1","attributes":{"name":"N","profileState":"INVALID"}}],"links":{},"meta":{"paging":{"total":1,"limit":200}}}`}
	if r := a.run(t, aPlan(), t.TempDir()); r.code != 0 {
		t.Errorf("exit code %d: %s", r.code, r.err)
	}
}

func TestRetries(t *testing.T) {
	reads := []string{"GET /v1/certificates", "GET /v1/devices", "GET /v1/bundleIds", "GET /v1/bundleIds/{id}/bundleIdCapabilities",
		"GET /v1/profiles", "GET /v1/profiles/{id}/certificates", "GET /v1/profiles/{id}/devices"}
	for _, what := range reads {
		a := newApple(t)
		a.refuse[what] = []string{busy, limited, "504 ", "503 ", "502 bad"}
		r := a.run(t, aPlan(), t.TempDir(), "--make")
		if r.code != 0 {
			t.Errorf("%s: exit code %d: %s", what, r.code, r.err)
		}
		a.wantMade(t, everything...)
		waits := slices.DeleteFunc(slices.Clone(r.waits), func(w time.Duration) bool { return w == settle })
		if len(waits) != 5 || len(r.waits) != 7 { // the other two are for the new capabilities
			t.Fatalf("%s: it waited %v", what, r.waits)
		}
		for i, w := range waits { // 1 to 2 s, then twice as long each time
			if low := time.Second << i; w < low || w >= 2*low {
				t.Errorf("%s: wait %d was %s", what, i+1, w)
			}
		}
	}
	// It does not try for ever, nor what does not change.
	for answer, want := range map[string]struct {
		requests int
		text     string
	}{
		limited: {tries, "Apple answers 429, RATE_LIMIT_EXCEEDED. The key has used up its requests of this hour"},
		busy:    {tries, "Apple answers 500. That is a problem at Apple"},
		cut:     {tries, "Apple does not answer"},
		denied:  {2, "Apple answers 403, FORBIDDEN_ERROR. The key is revoked, or it may not do this"},
		`401 {"errors":[{"code":"NOT_AUTHORIZED"}]}`: {2, "Apple answers 401, NOT_AUTHORIZED. It does not accept the key"},
		"200 <html>":                            {1, "is not what Apple documents"},
		`404 {"errors":[{"code":"NOT_FOUND"}]}`: {1, "Apple answers 404, NOT_FOUND"},
	} {
		a := newApple(t)
		a.refuse["GET /v1/certificates"] = slices.Repeat([]string{answer}, 20)
		r := a.run(t, aPlan(), t.TempDir(), "--make")
		if r.code != exitStopped || len(a.requests) != want.requests || len(a.made) > 0 {
			t.Errorf("%.20s: exit code %d after %d requests", answer, r.code, len(a.requests))
		}
		r.has(t, want.text)
	}
}

// An order whose answer was lost: what is there afterwards may be somebody else's. Only an
// answer of Apple makes something ours.
func TestLostCreates(t *testing.T) {
	const identifiers, switches, profiles = "POST /v1/bundleIds", "POST /v1/bundleIdCapabilities", "POST /v1/profiles"
	for name, c := range map[string]struct {
		what    string
		answers []string
		code    int
		made    int // of everything
		text    string
	}{
		"identifier, too many requests":            {identifiers, []string{limited, limited}, 0, 7, "\nmade: 2 identifiers"},
		"identifier, not made":                     {identifiers, []string{busy}, 0, 7, "\nmade: 2 identifiers"},
		"identifier, not made several times":       {identifiers, []string{busy, limited, "503 ", busy}, 0, 7, "\nmade: 2 identifiers"},
		"identifier, made and the answer is lost":  {identifiers, []string{lost}, exitUnsure, 1, "org.example.app is there now. Nobody can say whether this run has made it"},
		"identifier, made and the line is cut":     {identifiers, []string{cut}, exitUnsure, 1, "It has the name of the plan: yes. Switched on beside the plan: none"},
		"identifier, not made, then made and lost": {identifiers, []string{busy, lost}, exitUnsure, 1, "switch on NETWORK_EXTENSIONS PUSH_NOTIFICATIONS there by hand"},
		"identifier, never":                        {identifiers, slices.Repeat([]string{busy}, 50), exitUnsure, 0, "Apple answers 500. That is a problem at Apple: try again later. The order may have worked all the same"},
		"identifier, never, too many requests":     {identifiers, slices.Repeat([]string{limited}, 50), exitStopped, 0, "\nmade: 0 identifiers, 0 capabilities, 0 profiles\nprofiles"},
		"capability, too many requests":            {switches, []string{limited}, 0, 7, "\nmade: 2 identifiers, 3 capabilities"},
		"capability, not made":                     {switches, []string{busy, "503 "}, 0, 7, "\nmade: 2 identifiers, 3 capabilities"},
		"capability, made and the answer is lost":  {switches, []string{lost}, 0, 7, "\nmade: 2 identifiers, 3 capabilities"},
		"capability, made and the line is cut":     {switches, []string{busy, cut}, 0, 7, "\nmade: 2 identifiers, 3 capabilities"},
		"capability, never":                        {switches, slices.Repeat([]string{busy}, 50), exitUnsure, 1, "unknown: these may have been made\n  capability \"NETWORK_EXTENSIONS\" for org.example.app\n"},
		"profile, too many requests":               {profiles, []string{limited}, 0, 7, "\nmade: 2 identifiers, 3 capabilities, 2 profiles"},
		"profile, not made":                        {profiles, []string{busy}, exitUnsure, 3, "One of that name was not seen at Apple up to now"},
		"profile, made and the answer is lost":     {profiles, []string{lost}, exitUnsure, 4, "One of that name is there now, and nobody can say whether this run has made it"},
		"profile, made and the line is cut":        {profiles, []string{cut}, exitUnsure, 4, "unknown: these may have been made\n  profile \"Example App ad hoc\" for org.example.app\n"},
	} {
		t.Run(name, func(t *testing.T) {
			a := newApple(t)
			a.refuse[c.what] = c.answers
			r := a.run(t, aPlan(), t.TempDir(), "--make")
			r.has(t, c.text)
			a.wantMade(t, everything[:c.made]...)
			if r.code != c.code || strings.Contains(r.out, "certainly made") != (c.code == exitUnsure) || strings.Contains(r.text(), "may have worked") != (c.code == exitUnsure) {
				t.Errorf("exit code %d: %s", r.code, r.text())
			}
			for i := 1; i < len(a.requests); i++ {
				if a.requests[i-1].Method == "POST" && a.requests[i].Method == "POST" && a.requests[i-1].URL.Path == a.requests[i].URL.Path && strings.HasPrefix(a.answers[i-1], "<html>") {
					t.Errorf("request %d was sent again without a look", i)
				}
			}
			if c.code != exitUnsure || c.what == switches {
				return
			}
			// Then a person looks, and does by hand what the program has said.
			if c.made == 1 {
				a.bundles[0].related["bundleIdCapabilities"] = []string{"NETWORK_EXTENSIONS", "PUSH_NOTIFICATIONS"}
			}
			a.refuse = map[string][]string{}
			if r := a.run(t, aPlan(), t.TempDir(), "--make"); r.code != 0 || len(a.bundles) != 2 || len(a.profiles) != 2 {
				t.Errorf("the next run: exit code %d, %d identifiers, %d profiles: %s", r.code, len(a.bundles), len(a.profiles), r.err)
			}
		})
	}
	t.Run("identifier, made, and the lists do not show it", func(t *testing.T) {
		a := newApple(t)
		a.refuse[identifiers], a.hide = []string{lost}, 1000
		r := a.run(t, aPlan(), t.TempDir(), "--make")
		r.has(t, "Apple answers 409", "It was not seen at Apple up to now", "with the name \"Example App\"")
		if a.wantMade(t, everything[0]); r.code != exitUnsure {
			t.Errorf("exit code %d", r.code)
		}
	})
	t.Run("the lists show it later", func(t *testing.T) {
		a := newApple(t)
		a.hide = 11
		if r := a.run(t, aPlan(), t.TempDir(), "--make"); r.code != 0 {
			t.Errorf("exit code %d: %s", r.code, r.err)
		}
		a.wantMade(t, everything...)
	})
	t.Run("another entry than ours", func(t *testing.T) {
		a := newApple(t)
		a.refuse[identifiers] = []string{`201 {"data":{"type":"bundleIds","id":"BUNDLE9999"}}`}
		wrap := func(next http.RoundTripper) http.RoundTripper {
			return tripper(func(r *http.Request) (*http.Response, error) {
				if r.Method == "POST" {
					a.mu.Lock()
					a.addBundle("org.example.app")
					a.mu.Unlock()
				}
				return next.RoundTrip(r)
			})
		}
		r := runWith(t, a, t.Context(), wrap, aPlan(), t.TempDir(), "--make")
		r.has(t, "at Apple there is another entry for it than the one of this run")
		if a.wantMade(t); r.code != exitUnsure {
			t.Errorf("exit code %d", r.code)
		}
	})
	t.Run("a new identifier has what nobody has ordered", func(t *testing.T) {
		a := newApple(t)
		a.byItself = []string{"IN_APP_PURCHASE", "WALLET"}
		r := a.run(t, aPlan(), t.TempDir(), "--make")
		r.has(t, "it has WALLET, which nobody has ordered")
		if a.wantMade(t, everything[0]); r.code != exitStopped {
			t.Errorf("exit code %d", r.code)
		}
	})
}

// A profile that was made too early lacks a right, and it looks as if it fits.
func TestProfileWithoutItsRights(t *testing.T) {
	a, dir := newApple(t), t.TempDir()
	a.late = true
	r := a.run(t, aPlan(), dir, "--make")
	r.has(t, `org.example.app: the profile "Example App ad hoc" is at Apple, but without the right for NETWORK_EXTENSIONS`, `Give this app another "profile" in the plan`,
		"nothing has to be deleted", `  profile "Example App ad hoc" for org.example.app`, "profiles written: 0 of 2")
	if kept := files(t, dir); r.code != exitStopped || len(kept) != 1 || kept["apple-says.txt"] == "" {
		t.Errorf("exit code %d, the folder holds %v", r.code, kept)
	}
	a.wantMade(t, everything[:4]...)
	// It does not make one more each time.
	a.profiles[0].attributes["name"] = "Example App ad hoc 2"
	for _, args := range [][]string{nil, {"--make"}} {
		r = a.run(t, aPlan(), t.TempDir(), args...)
		r.has(t, `the profile "Example App ad hoc 2" is at Apple, but without the right`, "nothing was made at Apple")
		if r.code != exitStopped {
			t.Errorf("exit code %d", r.code)
		}
	}
	a.wantMade(t, everything[:4]...)
	// What the advice says helps, and the old one stays.
	a.late = false
	p := aPlan()
	p.Apps[0].Profile = "Example App second"
	if r := a.run(t, p, t.TempDir(), "--make"); r.code != 0 || len(a.profiles) != 3 {
		t.Errorf("exit code %d, %d profiles: %s", r.code, len(a.profiles), r.err)
	}
	// Now there is a good one, so the old plan works, too.
	if r := a.run(t, aPlan(), t.TempDir(), "--make"); r.code != 0 || len(a.profiles) != 3 {
		t.Errorf("exit code %d, %d profiles: %s", r.code, len(a.profiles), r.err)
	}
}

func TestSpelledLikeOneOfTheTeam(t *testing.T) {
	a := newApple(t)
	a.addBundle("org.example.App", "NETWORK_EXTENSIONS", "PUSH_NOTIFICATIONS")
	r := a.run(t, aPlan(), "")
	r.has(t, "org.example.app: your own team has org.example.App already")
	if r.code != exitStopped {
		t.Errorf("exit code %d", r.code)
	}
}

// The plan and the profiles name people's iPhones: never in a place that a commit takes up.
func TestNothingInAGitWorkTree(t *testing.T) {
	outside := t.TempDir()
	clone := filepath.Join(outside, "clone")
	second := filepath.Join(outside, "second") // of git worktree add, or a submodule: .git is a file
	inside := filepath.Join(clone, "cmd", "adhoc")
	into := filepath.Join(outside, "link")
	nowhere := filepath.Join(outside, "to-nothing")
	if err := errors.Join(os.MkdirAll(filepath.Join(clone, ".git"), 0o755), os.MkdirAll(inside, 0o755), os.MkdirAll(second, 0o755),
		os.WriteFile(filepath.Join(second, ".git"), []byte("gitdir: ../clone/.git/worktrees/second\n"), 0o600), os.Symlink(inside, into),
		os.Symlink(filepath.Join(clone, "not-yet"), nowhere)); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(aPlan())
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		path string
		in   bool
	}{
		"the top of a clone":           {clone, true},
		"a folder in it":               {inside, true},
		"a folder that is not there":   {filepath.Join(inside, "new", "folder"), true},
		"through a link":               {into, true},
		"behind a link, not there yet": {filepath.Join(into, "new"), true},
		"a link to what is not there":  {nowhere, true},
		"a second work tree":           {filepath.Join(second, "new"), true},
		"back out of it":               {filepath.Join(inside, "..", "..", "..", "free"), false},
		"beside it":                    {filepath.Join(outside, "clone-2"), false},
	} {
		t.Run(name, func(t *testing.T) {
			if inGit(c.path) != c.in {
				t.Fatalf("inside of a work tree: %v", !c.in)
			}
			if !c.in {
				return
			}
			a := newApple(t)
			for _, args := range [][]string{nil, {"--make"}} {
				r := a.run(t, aPlan(), c.path, args...)
				if r.has(t, "--out lies inside of a Git work tree"); r.code != exitUsage || len(a.requests) > 0 {
					t.Errorf("--out: exit code %d after %d requests", r.code, len(a.requests))
				}
			}
			var out, errs strings.Builder
			p := &program{out: &out, err: &errs, getenv: func(string) string { return "" }}
			if code := p.run(t.Context(), []string{"package", "--results", lay(t, aBuild(), false), "--commit", builtFrom, "--out", filepath.Join(c.path, "package")}); code != exitUsage || !strings.Contains(errs.String(), "Git work tree") {
				t.Errorf("package: exit code %d, %s", code, errs.String())
			}
		})
	}
	for _, path := range []string{filepath.Join(inside, "plan.json"), filepath.Join(into, "plan.json")} {
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := readPlan(path); err == nil || !strings.Contains(err.Error(), "the plan lies inside of a Git work tree") {
			t.Errorf("a plan in a work tree: %v", err)
		}
	}
	// The second lock: Git does not take them up by itself.
	lock, err := os.ReadFile("../../.gitignore")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"*.mobileprovision", "*.provisionprofile", "apple-says.txt", "*adhoc-plan*.json", "/cmd/adhoc/adhoc"} {
		if !strings.Contains(string(lock), "\n"+line+"\n") {
			t.Errorf(".gitignore does not name %s", line)
		}
	}
}

// A folder that holds something may hold profiles of an earlier run, under the same names.
func TestOutIsANewFolder(t *testing.T) {
	a, dir := newApple(t), t.TempDir()
	if r := a.run(t, aPlan(), dir, "--make"); r.code != 0 {
		t.Fatal(r.err)
	}
	before, requests := files(t, dir), len(a.requests)
	for _, args := range [][]string{nil, {"--make"}} {
		r := a.run(t, aPlan(), dir, args...)
		if r.has(t, "the folder of --out is not empty"); r.code != exitUsage || len(a.requests) != requests || !maps.Equal(files(t, dir), before) {
			t.Errorf("exit code %d", r.code)
		}
	}
}

// An identifier that was made without all of its capabilities is told, and the next run does
// not finish it by itself: it cannot know it from one that somebody made like that.
func TestHalfAnIdentifier(t *testing.T) {
	a := newApple(t)
	a.refuse["POST /v1/bundleIdCapabilities"] = []string{denied}
	r := a.run(t, aPlan(), t.TempDir(), "--make")
	r.has(t, "this run has made org.example.app, but not all of its capabilities: NETWORK_EXTENSIONS: Apple answers 403",
		"switch on by hand what is missing of NETWORK_EXTENSIONS PUSH_NOTIFICATIONS", "\nmade: 1 identifiers, 0 capabilities, 0 profiles")
	a.wantMade(t, everything[0])
	a.run(t, aPlan(), t.TempDir(), "--make").has(t, "Missing: NETWORK_EXTENSIONS PUSH_NOTIFICATIONS. More: none. It has the name of the plan: yes")
	a.wantMade(t, everything[0])
}

func TestCapabilitiesThatAppleGivesByItself(t *testing.T) {
	a, p := newApple(t), aPlan()
	p.Apps[0].Capabilities = append(p.Apps[0].Capabilities, "IN_APP_PURCHASE")
	if r := a.run(t, p, t.TempDir(), "--make"); r.code != 0 {
		t.Errorf("exit code %d: %s", r.code, r.err)
	}
	a.wantMade(t, everything...) // and not a second time
}

func TestCapabilityThatNeedsMore(t *testing.T) {
	a, p := newApple(t), aPlan()
	p.Apps[0].Capabilities = []string{"APP_GROUPS"}
	a.run(t, p, t.TempDir(), "--make").has(t, "org.example.app: APP_GROUPS takes more than being switched on", "nothing was made")
	a.wantMade(t)
	a.addBundle("org.example.app", "APP_GROUPS")
	if r := a.run(t, p, t.TempDir(), "--make"); r.code != 0 {
		t.Errorf("exit code %d: %s", r.code, r.err)
	}
}

func TestPlanIsRefused(t *testing.T) {
	good, err := json.Marshal(aPlan())
	if err != nil {
		t.Fatal(err)
	}
	change := func(from, to string) string {
		if !strings.Contains(string(good), from) {
			t.Fatalf("the plan has no %s", from)
		}
		return strings.Replace(string(good), from, to, 1)
	}
	for name, c := range map[string]struct{ plan, want string }{
		"a wildcard":              {change(`"org.example.app"`, `"org.example.*"`), "apps[0].identifier is a wildcard"},
		"only a wildcard":         {change(`"org.example.app"`, `"*"`), "apps[0].identifier is a wildcard"},
		"no identifier":           {change(`"org.example.app"`, `""`), "apps[0].identifier is not like org.example.app"},
		"one word":                {change(`"org.example.app"`, `"app"`), "apps[0].identifier is not like org.example.app"},
		"an odd identifier":       {change(`"org.example.app"`, `"org.example/../app"`), "apps[0].identifier is not like"},
		"one identifier twice":    {change(`"org.example.app"`, `"org.example.App.tunnel"`), "apps[1].identifier is there twice"},
		"an unknown capability":   {change(`"PUSH_NOTIFICATIONS"`, `"Push Notifications"`), "apps[0].capabilities[1] is no capability that Apple's API knows"},
		"one capability twice":    {change(`"PUSH_NOTIFICATIONS"`, `"NETWORK_EXTENSIONS"`), "apps[0].capabilities[1] is there twice"},
		"no device":               {change(`["Bruno's iPhone","Alba's iPhone"]`, `[]`), "devices is empty"},
		"devices left out":        {change(`"devices":["Bruno's iPhone","Alba's iPhone"],`, ``), "devices is empty"},
		"three devices":           {change(`"Alba's iPhone"`, `"Alba's iPhone","Cleo's old iPhone"`), "devices has more than 2 entries"},
		"all devices":             {change(`"Bruno's iPhone"`, `"ALL"`), "there is no way to say all devices"},
		"a star for devices":      {change(`"Bruno's iPhone"`, `"*"`), "there is no way to say all devices"},
		"an empty device":         {change(`"Bruno's iPhone"`, `" "`), "devices[0] is empty"},
		"the number of a device":  {change(`"Bruno's iPhone"`, `"`+number(1)+`"`), "devices[0] is the number of a device"},
		"an old number":           {change(`"Bruno's iPhone"`, `"`+strings.Repeat("0a", 20)+`"`), "devices[0] is the number of a device"},
		"one device twice":        {change(`"Bruno's iPhone"`, `"Alba's iPhone"`), "devices[1] is there twice"},
		"no certificate":          {change(`"CERTLIVE03"`, `""`), "certificate needs the id or the serial"},
		"an odd serial":           {change(`"serial":""`, `"serial":"the live one"`), "certificate.serial is no serial number"},
		"no app":                  {`{"certificate":{"id":"CERTLIVE03"},"devices":["DEVPHONE01"],"apps":[]}`, "apps is empty"},
		"no name":                 {change(`"Example App"`, `""`), "apps[0].name has to be"},
		"a name that Apple hates": {change(`"Example App"`, `"Example & App"`), "apps[0].name has to be"},
		"no profile":              {change(`"Example App ad hoc"`, `""`), "apps[0].profile has to be"},
		"one profile twice":       {change(`"Example App ad hoc"`, `"Example Tunnel ad hoc"`), "apps[1].profile is there twice"},
		"a field twice":           {change(`"devices"`, `"devices":["DEVTWIN005"],"devices"`), "the plan says something twice"},
		"a field twice in an app": {change(`"name":"Example App"`, `"name":"Example App","name":"Other"`), "the plan says something twice"},
		"a field in capitals":     {change(`"devices"`, `"Devices"`), "the plan has a field that is not known"},
		"a field elsewhere":       {change(`"devices"`, `"serial":"","devices"`), "the plan has a field that is not known"},
		"a field too many":        {change(`"devices"`, `"allDevices":true,"devices"`), "the plan has a field that is not known"},
		"a text for a list":       {change(`["Bruno's iPhone","Alba's iPhone"]`, `"Alba's iPhone"`), "the plan: devices is not of the right kind"},
		"two plans":               {string(good) + string(good), "the plan goes on behind its end"},
		"no JSON":                 {"Alba's iPhone", "the plan is no JSON"},
		"nothing":                 {"", "the plan is no JSON"},
	} {
		a := newApple(t)
		r := a.run(t, c.plan, t.TempDir(), "--make")
		if r.code != exitUsage || len(a.requests) > 0 {
			t.Errorf("%s: exit code %d after %d requests", name, r.code, len(a.requests))
		}
		if !strings.Contains(r.err, c.want) {
			t.Errorf("%s: it says %s", name, r.err)
		}
	}
}

func TestCalls(t *testing.T) {
	a := newApple(t)
	r := a.run(t, aPlan(), "", "--make")
	if r.code != exitUsage || len(a.requests) > 0 {
		t.Errorf("--make without --out: exit code %d", r.code)
	}
	// Before anything is made it is known that the profiles can be written down.
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := a.run(t, aPlan(), file, "--make"); r.code != exitUsage || len(a.requests) > 0 {
		t.Errorf("--out is a file: exit code %d after %d requests", r.code, len(a.requests))
	}
	if closed := t.TempDir(); os.Geteuid() != 0 {
		if err := os.Chmod(closed, 0o500); err != nil {
			t.Fatal(err)
		}
		if r := a.run(t, aPlan(), closed, "--make"); r.code != exitStopped || len(a.requests) > 0 {
			t.Errorf("--out cannot be written: exit code %d after %d requests", r.code, len(a.requests))
		}
	}
	for _, args := range [][]string{{}, {"sign"}, {"profiles"}, {"profiles", "--plan"}, {"profiles", "--plan", "x", "y"}, {"profiles", "--all"}, {"package"}} {
		var out, errs strings.Builder
		p := &program{out: &out, err: &errs, getenv: os.Getenv}
		if code := p.run(t.Context(), args); code != exitUsage || errs.Len() == 0 {
			t.Errorf("%v: exit code %d, %s", args, code, errs.String())
		}
	}
	for _, args := range [][]string{{"help"}, {"--help"}, {"profiles", "--help"}, {"package", "-h"}} {
		var out, errs strings.Builder
		p := &program{out: &out, err: &errs}
		if code := p.run(t.Context(), args); code != 0 || !strings.Contains(out.String(), "adhoc package --results") {
			t.Errorf("%v: exit code %d", args, code)
		}
	}
}
