package main

import (
	"fmt"
	"strings"
	"testing"
)

// threeApps is an app with a tunnel, and a second app that asks for nothing.
func threeApps() *plan {
	p := aPlan()
	p.Apps[0].Capabilities = []string{"NETWORK_EXTENSIONS"}
	p.Apps = append(p.Apps, app{Identifier: "org.example.second", Name: "Second App", Profile: "Second App ad hoc"})
	return p
}

// Apple puts other iPhones into the profile of the tunnel than the order says.
func TestFinishedProfileForOthers(t *testing.T) {
	for name, devices := range map[string][]string{
		"one more":       {"DEVPHONE01", "DEVPHONE02", "DEVTWIN005"},
		"another one":    {"DEVPHONE01", "DEVTWIN005"},
		"one less":       {"DEVPHONE01"},
		"none":           {},
		"all registered": {"DEVPHONE01", "DEVPHONE02", "DEVPHONE03", "DEVTWIN005", "DEVTWIN006"},
	} {
		a, dir := newApple(t), t.TempDir()
		a.phones = func(identifier string, asked []string) []string {
			if identifier == "org.example.app.tunnel" {
				return devices
			}
			return asked
		}
		r := a.run(t, threeApps(), dir, "--make")
		r.has(t, `the profile "Example Tunnel ad hoc" for org.example.app.tunnel is made, but was not written down`, "profiles written: 1 of 3", "org.example.second: not begun")
		if kept := files(t, dir); r.code != exitStopped || kept["org.example.app.mobileprovision"] == "" || kept["org.example.app.tunnel.mobileprovision"] != "" {
			t.Errorf("%s: exit code %d, the folder holds %v", name, r.code, kept)
		}
	}
}

func TestFinishedProfiles(t *testing.T) {
	a := newApple(t)
	r := a.run(t, threeApps(), t.TempDir(), "--make")
	r.has(t, `profiles written: 3 of 3
  org.example.app.mobileprovision: ends 2027-07-11, iPhones: 2, its rights are those of the plan: yes
  org.example.app.tunnel.mobileprovision: ends 2027-07-11, iPhones: 2, its rights are those of the plan: yes
  org.example.second.mobileprovision: ends 2027-07-11, iPhones: 2, its rights are those of the plan: yes
`)
	if r.code != 0 || r.err != "" {
		t.Errorf("exit code %d: %s", r.code, r.err)
	}
}

// Something is wrong in the profile of the tunnel: it is not written down, and the third app is
// not begun. If that profile was there before, nothing is made at all.
func TestFinishedProfileIsWrong(t *testing.T) {
	const right = "<key>com.apple.developer.networking.networkextension</key>"
	const id = "<string>TEAM123456.org.example.app.tunnel</string>"
	for name, c := range map[string]struct {
		old, new, want string
		early          bool // another profile, made later, may be right
	}{
		"no tunnel in the right":         {"<string>packet-tunnel-provider</string>", "", "without packet-tunnel-provider in the right for NETWORK_EXTENSIONS", true},
		"a word that begins like it":     {"packet-tunnel-provider<", "packet-tunnel-provider-systemextension<", "without packet-tunnel-provider in the right for NETWORK_EXTENSIONS", true},
		"the right is no list":           {right + "<array>", right + "<string>packet-tunnel-provider</string><key>x</key><array>", "without packet-tunnel-provider in the right for NETWORK_EXTENSIONS", true},
		"the right stands elsewhere":     {right, "<key>other</key>", "without the right for NETWORK_EXTENSIONS", true},
		"a right beside the plan":        {right, "<key>aps-environment</key><string>production</string>" + right, "it has the right for PUSH_NOTIFICATIONS, which is not in the plan", false},
		"for every app":                  {id, "<string>TEAM123456.*</string>", "its application-identifier is not the ten signs of the team and .org.example.app.tunnel", false},
		"for another app":                {id, "<string>TEAM123456.org.example.app</string>", "its application-identifier is not the ten signs of the team and .org.example.app.tunnel", false},
		"no application-identifier":      {"<key>application-identifier</key>", "<key>other</key>", "its application-identifier is not the ten signs of the team and .org.example.app.tunnel", false},
		"another team":                   {"<string>TEAM123456</string>\n\t\t<key>com", "<string>TEAM654321</string>\n\t\t<key>com", "its com.apple.developer.team-identifier is not the team in its application-identifier", false},
		"no team":                        {"<key>com.apple.developer.team-identifier</key>", "<key>other</key>", "its com.apple.developer.team-identifier is not the team in its application-identifier", false},
		"for a debugger":                 {"<false/>", "<true/>", "get-task-allow is not false in it", false},
		"nothing on a debugger":          {"<key>get-task-allow</key>", "<key>other</key>", "get-task-allow is not false in it", false},
		"for TestFlight":                 {right, "<key>beta-reports-active</key><true/>" + right, "beta-reports-active is in it, which is for TestFlight", false},
		"one iPhone more":                {"\t<array><string>0000", "\t<array><string>x</string><string>0000", "it holds 3 iPhones and the plan 2", false},
		"it has ended":                   {"<date>2027", "<date>2025", "it has ended", false},
		"no list of iPhones":             {"<key>ProvisionedDevices</key>", "<key>Other</key>", "it is in a form that this program cannot read", false},
		"no date":                        {"<date>2027", "<date>soon 2027", "it is in a form that this program cannot read", false},
		"no list of rights":              {"<key>Entitlements</key>", "<key>Rights</key>", "it is in a form that this program cannot read", false},
		"two lists of rights":            {"<key>TimeToLive</key>\n\t<integer>199</integer>", "<key>Entitlements</key><dict/>", "it is in a form that this program cannot read", false},
		"a list that ends in the middle": {"</dict>\n\t<key>ExpirationDate</key>", "</plist><key>ExpirationDate</key>", "it is in a form that this program cannot read", false},
		"no text at all":                 {"<plist ", "<list ", "it is in a form that this program cannot read", false},
	} {
		t.Run(name, func(t *testing.T) {
			a, dir := newApple(t), t.TempDir()
			a.spoil = func(identifier, content string) string {
				if identifier != "org.example.app.tunnel" {
					return content
				}
				if strings.Count(content, c.old) != 1 {
					t.Fatalf("%q is there %d times in:\n%s", c.old, strings.Count(content, c.old), content)
				}
				return strings.Replace(content, c.old, c.new, 1)
			}
			r := a.run(t, threeApps(), dir, "--make")
			r.has(t, `org.example.app.tunnel: the profile "Example Tunnel ad hoc" is at Apple, but `+c.want+", so it was not written down.",
				"nothing has to be deleted", "profiles written: 1 of 3\n  org.example.app.mobileprovision: ends ", "\n  org.example.second: not begun\n")
			if advice := strings.Contains(r.err, `Give this app another "profile" in the plan`); advice != c.early {
				t.Errorf("it advises to make another one: %v", advice)
			}
			kept := files(t, dir)
			if r.code != exitStopped || len(kept) != 2 || kept["org.example.app.mobileprovision"] == "" || kept["apple-says.txt"] == "" {
				t.Errorf("exit code %d, the folder holds %v", r.code, kept)
			}
			soFar := []string{everything[0], everything[1], everything[3], everything[4], everything[5], everything[6]}
			a.wantMade(t, soFar...)
			// It stays as it is, and the next runs say the same before they make anything.
			for _, args := range [][]string{nil, {"--make"}} {
				again := a.run(t, threeApps(), t.TempDir(), args...)
				again.has(t, `the profile "Example Tunnel ad hoc" is at Apple, but `+c.want, "nothing was made at Apple")
				if again.code != exitStopped {
					t.Errorf("exit code %d", again.code)
				}
			}
			a.wantMade(t, soFar...)
			// The same in a profile of somebody else: it is left alone, and one of ours is made.
			a.profiles[1].attributes["name"], a.spoil = "By somebody", nil
			if r := a.run(t, threeApps(), t.TempDir(), "--make"); r.code != 0 || len(a.profiles) != 4 ||
				!strings.Contains(files(t, r.dir)["apple-says.txt"], fmt.Sprintf(`The profile "By somebody" (Apple's id: PROFILE002) for org.example.app.tunnel would fit, but %s. It is not used`, c.want)) {
				t.Errorf("exit code %d, %d profiles: %s%v", r.code, len(a.profiles), r.err, files(t, r.dir))
			}
		})
	}
}
