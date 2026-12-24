package main

// The attacks of a second reader, who was asked to break the promises of this program. Each of
// them once worked, or was the way to find out that it does not.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
)

type tripper func(*http.Request) (*http.Response, error)

func (f tripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// 1. The network dies right after Apple has done it, and stays dead.
func TestAttackNetworkDiesAfterACreate(t *testing.T) {
	for _, what := range []string{"/v1/bundleIds", "/v1/bundleIdCapabilities", "/v1/profiles"} {
		a := newApple(t)
		dead := false
		r := runWith(t, a, t.Context(), func(next http.RoundTripper) http.RoundTripper {
			return tripper(func(r *http.Request) (*http.Response, error) {
				if dead {
					return nil, errors.New("network is unreachable")
				}
				answer, err := next.RoundTrip(r)
				if r.Method == "POST" && r.URL.Path == what {
					dead = true
					return nil, errors.New("connection reset by peer")
				}
				return answer, err
			})
		}, aPlan(), t.TempDir(), "--make")
		t.Logf("ATTACK network dies after POST %s\nApple has: %v\n%s", what, a.made, r.text())
		if !strings.Contains(r.text(), "may have worked") {
			t.Errorf("%s: Apple has made it and the program does not say that it may have", what)
		}
		last := map[string]string{"/v1/bundleIds": "identifier org.example.app with", "/v1/bundleIdCapabilities": `capability "NETWORK_EXTENSIONS" for org.example.app`,
			"/v1/profiles": `profile "Example App ad hoc" for org.example.app`}[what]
		if r.has(t, "unknown: these may have been made\n  "+last); r.code != exitUnsure {
			t.Errorf("%s: exit code %d", what, r.code)
		}
	}
}

// 1b. Apple does it, answers 500 and has an outage for the next minutes.
func TestAttackOutageAfterACreate(t *testing.T) {
	a := newApple(t)
	down := false
	r := runWith(t, a, t.Context(), func(next http.RoundTripper) http.RoundTripper {
		return tripper(func(r *http.Request) (*http.Response, error) {
			answer, err := next.RoundTrip(r)
			if down || r.Method == "POST" && r.URL.Path == "/v1/profiles" {
				down = true
				_ = answer.Body.Close()
				return &http.Response{StatusCode: 503, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("outage")), Request: r}, nil
			}
			return answer, err
		})
	}, aPlan(), t.TempDir(), "--make")
	t.Logf("ATTACK outage after POST profiles\nApple has: %v\n%s", a.made, r.text())
	if !strings.Contains(r.text(), "may have worked") {
		t.Error("Apple has made it and the program does not say that it may have")
	}
	r.has(t, `unknown: these may have been made
  profile "Example App ad hoc" for org.example.app`)
}

// 2. Ctrl-C while Apple is making it.
func TestAttackInterruptDuringACreate(t *testing.T) {
	a := newApple(t)
	ctx, stop := context.WithCancel(t.Context())
	r := runWith(t, a, ctx, func(next http.RoundTripper) http.RoundTripper {
		return tripper(func(r *http.Request) (*http.Response, error) {
			answer, err := next.RoundTrip(r)
			if r.Method == "POST" {
				stop()
				return nil, context.Canceled
			}
			return answer, err
		})
	}, aPlan(), t.TempDir(), "--make")
	t.Logf("ATTACK interrupt\nApple has: %v\n%s", a.made, r.text())
	if !strings.Contains(r.text(), "may have worked") {
		t.Error("Apple has made it and the program does not say that it may have")
	}
	if r.has(t, "unknown: these may have been made\n  identifier org.example.app with"); r.code != exitUnsure {
		t.Errorf("exit code %d", r.code)
	}
	// The terminal may be closed: the same is in the folder.
	if kept := files(t, r.dir)["apple-says.txt"]; !strings.Contains(kept, "This run stopped halfway.\ncertainly made: 0 identifiers, 0 capabilities, 0 profiles\nunknown: these may have been made\n  identifier org.example.app with") ||
		!strings.Contains(kept, "In some minutes look on Apple's website") {
		t.Errorf("the account is not kept: %q", kept)
	}
}

// 3. 201, and a body that the program cannot read.
func TestAttackCreatedWithAnOddAnswer(t *testing.T) {
	a := newApple(t)
	r := runWith(t, a, t.Context(), func(next http.RoundTripper) http.RoundTripper {
		return tripper(func(r *http.Request) (*http.Response, error) {
			answer, err := next.RoundTrip(r)
			if r.Method == "POST" && err == nil {
				_ = answer.Body.Close()
				answer.Body = io.NopCloser(strings.NewReader(`{"data":{"type":"bundleIds","id":7}}`))
			}
			return answer, err
		})
	}, aPlan(), t.TempDir(), "--make")
	t.Logf("ATTACK 201 with an odd body\nApple has: %v\n%s", a.made, r.text())
	if strings.Contains(r.text(), "made: 0 identifiers") && !strings.Contains(r.text(), "may have worked") {
		t.Error("Apple answered 201, and the program says: made 0")
	}
	if r.has(t, "certainly made: 0", "unknown: these may have been made"); r.code != exitUnsure {
		t.Errorf("exit code %d", r.code)
	}
}

// 4. A sibling makes the same identifier while the first try of ours fails without effect.
func TestAttackIdentifierOfSomebodyElseInBetween(t *testing.T) {
	a := newApple(t)
	first := true
	r := runWith(t, a, t.Context(), func(next http.RoundTripper) http.RoundTripper {
		return tripper(func(r *http.Request) (*http.Response, error) {
			if first && r.Method == "POST" && r.URL.Path == "/v1/bundleIds" {
				first = false
				a.mu.Lock()
				b := a.addBundle("org.example.app", "ASSOCIATED_DOMAINS")
				b.attributes["name"] = "Of a sibling"
				a.addProfile("Store profile of a sibling", b.id, "CERTLIVE03")
				a.mu.Unlock()
				return &http.Response{StatusCode: 503, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("outage")), Request: r}, nil
			}
			return next.RoundTrip(r)
		})
	}, aPlan(), t.TempDir(), "--make")
	t.Logf("ATTACK sibling in between\nmade by the program: %v\nthe sibling's identifier has: %v\nthe sibling's profile is: %v\n%s",
		a.made, a.bundles[0].related, a.profiles[0].attributes["profileState"], r.text())
	if len(a.made) > 0 || a.profiles[0].attributes["profileState"] != "ACTIVE" {
		t.Error("the program has changed an identifier that it did not make")
	}
	r.has(t, "It has the name of the plan: no. Switched on beside the plan: ASSOCIATED_DOMAINS")
	if strings.Contains(r.text(), "Of a sibling") || r.code != exitUnsure || !strings.Contains(files(t, r.dir)["apple-says.txt"], `the name "Of a sibling"`) {
		t.Errorf("exit code %d: %s", r.code, r.text())
	}
}

// 5. Two runs at once.
func TestAttackTwoAtOnce(t *testing.T) {
	a := newApple(t)
	other := a.run
	started := false
	r := runWith(t, a, t.Context(), func(next http.RoundTripper) http.RoundTripper {
		return tripper(func(r *http.Request) (*http.Response, error) {
			if r.Method == "POST" && !started {
				started = true
				if second := other(t, aPlan(), t.TempDir(), "--make"); second.code != 0 {
					t.Error(second.text())
				}
			}
			return next.RoundTrip(r)
		})
	}, aPlan(), t.TempDir(), "--make")
	t.Logf("ATTACK two at once\nApple has: %v\n%s", a.made, r.text())
	a.wantMade(t, everything...)
	r.has(t, "Your own team has org.example.app since a moment ago", "This run has changed nothing on it")
	if r.code != exitUnsure || strings.Contains(r.text(), "Take another one") {
		t.Errorf("exit code %d: %s", r.code, r.text())
	}
}

// 6. The same team has it in other letters.
func TestAttackOtherLetters(t *testing.T) {
	a := newApple(t)
	a.addBundle("org.example.App", "NETWORK_EXTENSIONS", "PUSH_NOTIFICATIONS")
	a.taken["org.example.app"] = true // INFERRED: Apple takes no two that differ in the case
	r := a.run(t, aPlan(), t.TempDir(), "--make")
	t.Logf("ATTACK other letters\n%s", r.text())
	if r.has(t, "your own team has org.example.App already", "nothing was made at Apple"); r.code != exitStopped || strings.Contains(r.text(), "another team") {
		t.Errorf("exit code %d", r.code)
	}
}

// 7. What does it say after a run that worked, and when a profile lacks its right?
func TestAttackDoesItNameWhatItMade(t *testing.T) {
	a := newApple(t)
	a.addProfile("Example App ad hoc", a.addBundle("org.example.other").id, "CERTLIVE03", "DEVPHONE01")
	r := a.run(t, aPlan(), t.TempDir(), "--make")
	t.Logf("ATTACK a run that worked\nApple has: %v\n%s", a.made, r.text())
	if !strings.Contains(r.text(), "Example App ad hoc 2") {
		t.Error("the profile was made under another name than in the plan, and nothing says so")
	}
	// A profile of a sibling, by hand, under any name: it fits but for the right.
	a = newApple(t)
	a.late = true
	pl := aPlan()
	pl.Apps = pl.Apps[1:]
	id := a.addBundle("org.example.app.tunnel", "NETWORK_EXTENSIONS").id
	a.addProfile("Profile of a sibling", id, "CERTLIVE03", "DEVPHONE01", "DEVPHONE02")
	r = a.run(t, pl, t.TempDir(), "--make")
	t.Logf("ATTACK delete that profile by hand\n%s", r.text())
	if strings.Contains(r.text(), "delete that profile") && !strings.Contains(r.text(), "Profile of a sibling") {
		t.Error("it tells a person to delete a profile and does not say which")
	}
	// It makes its own beside it, and leaves the other one alone.
	r.has(t, `the profile "Example Tunnel ad hoc" is at Apple, but without the right for NETWORK_EXTENSIONS`, "nothing has to be deleted")
	if strings.Contains(r.text(), "Profile of a sibling") || !strings.Contains(files(t, r.dir)["apple-says.txt"], `"Profile of a sibling"`) {
		t.Error("the name of the sibling's profile belongs into the private file, and only there")
	}
}

// 8. A plan with the same field twice.
func TestAttackPlanTwice(t *testing.T) {
	a := newApple(t)
	text := `{"certificate":{"id":"CERTLIVE03"},"certificate":{"id":"CERTOTHER2"},
	"devices":["DEVPHONE01"],"Devices":["DEVPHONE02","DEVTWIN005"],
	"apps":[{"identifier":"org.example.app","name":"A","capabilities":[],"profile":"P"}]}`
	r := a.run(t, text, t.TempDir(), "--make")
	t.Logf("ATTACK a field twice, exit %d\n%s", r.code, r.text())
	for _, p := range a.profiles {
		t.Logf("ATTACK the profile is for %v and %v", p.related["certificates"], p.related["devices"])
	}
	if r.code == 0 {
		t.Error("a plan that says two things was taken, the last one counts")
	}
}

// 9. The folder of --out keeps the profile of an earlier run when this one stops.
func TestAttackOldProfileStays(t *testing.T) {
	a, dir := newApple(t), t.TempDir()
	a.run(t, aPlan(), dir, "--make")
	before := files(t, dir)["org.example.app.mobileprovision"]
	pl := aPlan()
	pl.Devices = []string{"Alba's iPhone"}
	a.refuse["POST /v1/profiles"] = []string{denied}
	r := a.run(t, pl, dir, "--make")
	t.Logf("ATTACK old profile, exit %d\n%s", r.code, r.text())
	if after := files(t, dir)["org.example.app.mobileprovision"]; after == before && !strings.Contains(r.text(), "earlier") {
		t.Error("the profile for other devices still lies there under the same name, and nothing says so")
	}
}

// 10. package: entitlements that are a link, and what they lack.
func TestAttackEntitlements(t *testing.T) {
	dir := lay(t, aBuild(), true)
	outside := filepath.Join(t.TempDir(), "private.plist")
	if err := os.WriteFile(outside, []byte(strings.Replace(rightsOf("org.example.app"), "packet-tunnel-provider", "FROM-OUTSIDE", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Remove(filepath.Join(dir, "App.entitlements")), os.Symlink(outside, filepath.Join(dir, "App.entitlements"))); err != nil {
		t.Fatal(err)
	}
	r := pack(t, dir)
	if r.code == 0 && strings.Contains(read(t, r.dir, "App.entitlements"), "FROM-OUTSIDE") {
		t.Error("a link beside the archive was followed: the package holds a file from outside of the results")
	}
	r.has(t, "App.entitlements is a link")
	bare := aBuild()
	bare["App.entitlements"], bare["Tunnel.entitlements"] = rights, rights
	r = pack(t, lay(t, bare, true))
	t.Logf("ATTACK entitlements without application-identifier, exit %d\n%s", r.code, r.text())
	if r.code == 0 && !strings.Contains(r.text(), "application-identifier") {
		t.Error("application-identifier, team-identifier and keychain-access-groups are missing and nothing says so")
	}
	// Those of another app: they name an identifier, and it is not that of this app.
	wrong := aBuild()
	wrong["App.entitlements"] = `<plist version="1.0"><dict><key>application-identifier</key><string>TEAM123456.org.example.other</string>
<key>keychain-access-groups</key><array><string>TEAM123456.org.example.other</string></array></dict></plist>`
	r = pack(t, lay(t, wrong, true))
	t.Logf("ATTACK entitlements of another app, exit %d %s", r.code, r.err)
	if r.code == 0 {
		t.Error("entitlements that name the identifier of another app were taken")
	}
}

// 11. package: folders are not counted.
func TestAttackManyFolders(t *testing.T) {
	app := &built{name: "X.app", seen: map[string]bool{}, programs: map[string]bool{}}
	app.files = manyFolders{}
	err := app.writeTo(filepath.Join(t.TempDir(), "x.tar.gz"))
	t.Logf("ATTACK %d entries, counted %d, %v", len(app.seen), app.count, err)
	if err == nil || len(app.seen) != mostFiles+1 {
		t.Error("more entries than mostFiles went through")
	}
}

// manyFolders has 300 folders with 400 folders each.
type manyFolders struct{}

func (manyFolders) Open(name string) (fs.File, error) { return fstest.MapFS{}.Open(name) }

func (manyFolders) ReadDir(name string) ([]fs.DirEntry, error) {
	count := 0
	if name == "." {
		count = 300
	} else if !strings.Contains(name, "/") {
		count = 400
	}
	var found []fs.DirEntry
	for i := range count {
		found = append(found, aFolder("d"+strconv.Itoa(1000+i)))
	}
	return found, nil
}

type aFolder string

func (f aFolder) Name() string             { return string(f) }
func (aFolder) IsDir() bool                { return true }
func (aFolder) Type() fs.FileMode          { return fs.ModeDir }
func (aFolder) Info() (fs.FileInfo, error) { return nil, fs.ErrInvalid }

// 12. What really goes over the wire, with the real transport: a real TLS server, looked at behind the gate.
func TestAttackWire(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	c := testClient(t, tripper(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		var wire bytes.Buffer
		body := r.Body
		_ = r.Write(&wire)
		_ = body
		line, _, _ := strings.Cut(wire.String(), "\r\n\r\n")
		seen = append(seen, line)
		return &http.Response{StatusCode: 201, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"data":{"id":"x/../../certificates/CERTLIVE03?a#b%2f"}}`)), Request: r}, nil
	}), true)
	made, err := c.create(t.Context(), "/v1/bundleIds", document("bundleIds", object{"identifier": "a\r\nX-HTTP-Method-Override: DELETE"}, nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.create(t.Context(), "/v1/profiles", document("profiles", object{}, object{"bundleId": object{"data": ref("bundleIds", made.ID)}}), nil); err != nil {
		t.Fatal(err)
	}
	for _, s := range seen {
		for _, line := range strings.Split(s, "\r\n") {
			if strings.HasPrefix(line, "Authorization") {
				line = "Authorization: (left out)"
			}
			t.Logf("ATTACK wire: %s", line)
		}
	}
	for _, s := range seen {
		if strings.Contains(s, "DELETE") || strings.Contains(s, "CERTLIVE03") {
			t.Error("something of an answer or of the plan got into the head of a request")
		}
	}
}

// 13. A next page of another list, and one with an odd query.
func TestAttackNextPageOfAnotherList(t *testing.T) {
	for _, next := range []string{"/v1/devices?limit=200", "?_method=DELETE", "https://" + appleHost + "/v1/certificates?a=b#c", "https://" + appleHost + "/v1/certificates/../devices", "https://" + appleHost + "/v1/certificates%2F..%2Fdevices", "/v1/certificates;x=y"} {
		a := newApple(t)
		a.refuse["GET /v1/certificates"] = []string{`200 {"data":[],"links":{"next":"` + next + `"}}`}
		r := a.run(t, aPlan(), t.TempDir())
		var asked []string
		for _, q := range a.requests {
			asked = append(asked, q.Method+" "+q.URL.Path)
		}
		t.Logf("ATTACK next %s: exit %d, %v", next, r.code, asked)
		// It is a page of the same list, or it is not asked for. (Apple refuses these two: they have no limit.)
		same := next[0] == '?' || strings.Contains(next, "/v1/certificates?")
		if r.code != exitStopped || same != (len(asked) == 2) || asked[len(asked)-1] != "GET /v1/certificates" {
			t.Errorf("%s: exit code %d after %v", next, r.code, asked)
		}
	}
}

// The first try is refused with 429 (certainly not made) or 503, or its line is cut before Apple
// has it. In between a sibling's own job makes the identifier, bare, with a store profile.
func TestSecondAttackBareIdentifierOfASibling(t *testing.T) {
	for _, status := range []int{429, 503, 0} {
		a := newApple(t)
		first := true
		r := runWith(t, a, t.Context(), func(next http.RoundTripper) http.RoundTripper {
			return tripper(func(r *http.Request) (*http.Response, error) {
				if first && r.Method == "POST" && r.URL.Path == "/v1/bundleIds" {
					first = false
					a.mu.Lock()
					b := a.addBundle("org.example.app")
					b.attributes["name"] = "Of a sibling"
					a.addProfile("Store profile of a sibling", b.id, "CERTLIVE03").attributes["profileType"] = "IOS_APP_STORE"
					a.mu.Unlock()
					if status == 0 {
						return nil, io.ErrUnexpectedEOF
					}
					return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
				}
				return next.RoundTrip(r)
			})
		}, aPlan(), t.TempDir(), "--make")
		t.Logf("ATTACK first try %d: exit %d, the program has made %v\nthe sibling's identifier has %v, its store profile is %v\n%s", status, r.code, a.made,
			a.bundles[0].related["bundleIdCapabilities"], a.profiles[0].attributes["profileState"], r.text()[strings.Index(r.text(), "made: "):])
		if a.profiles[0].attributes["profileState"] != "ACTIVE" {
			t.Errorf("%d: the program has changed an identifier that it did not make", status)
		}
		if a.wantMade(t); r.code != exitUnsure {
			t.Errorf("%d: exit code %d", status, r.code)
		}
		if status == 429 { // Apple has refused it, so this one is certain
			r.has(t, "\nmade: 0 identifiers", "This run has not made it: Apple has refused its order")
		} else {
			r.has(t, "certainly made: 0 identifiers", "Nobody can say whether this run has made it or somebody else of your team")
		}
	}
}

// The same with the four protections that the branch names, on what really happens after a 409 at the first try.
func TestSecondAttackProfileNameTakenInBetween(t *testing.T) {
	a := newApple(t)
	first := true
	r := runWith(t, a, t.Context(), func(next http.RoundTripper) http.RoundTripper {
		return tripper(func(r *http.Request) (*http.Response, error) {
			if first && r.Method == "POST" && r.URL.Path == "/v1/profiles" {
				first = false
				a.mu.Lock()
				a.addProfile("Example App ad hoc", a.addBundle("org.example.other").id, "CERTLIVE03", "DEVPHONE01")
				a.mu.Unlock()
			}
			return next.RoundTrip(r)
		})
	}, aPlan(), t.TempDir(), "--make")
	t.Logf("ATTACK a profile of that name in between: exit %d, made %v\n%s", r.code, a.made, r.err)
	if len(a.profiles) != 1 || a.profiles[0].attributes["profileState"] != "ACTIVE" {
		t.Error("the profile of somebody else was changed")
	}
	r.has(t, `its profile "Example App ad hoc": Apple answers 409`, "Run this again: it then takes a name that is free")
}

// Apple documents 201 for each of the three orders. Every other answer says nothing, also with
// the entry of somebody else in it.
func TestThirdOnly201IsOurs(t *testing.T) {
	for path, c := range map[string]struct {
		made    int
		unknown string
	}{
		"/v1/bundleIds":            {0, `identifier org.example.app with the name "Example App"`},
		"/v1/bundleIdCapabilities": {2, `capability "NETWORK_EXTENSIONS" for org.example.app`},
		"/v1/profiles":             {4, `profile "Example App ad hoc" for org.example.app`},
	} {
		for _, answer := range []struct {
			status int
			body   string // "" for the entry that is there now
		}{{200, ""}, {202, ""}, {204, " "}, {302, ""}, {201, "{}"}, {201, `{"data":{"type":"bundleIds"}}`}, {201, "<html>"}} {
			a, orders := newApple(t), 0
			var store *thing
			r := runWith(t, a, t.Context(), func(next http.RoundTripper) http.RoundTripper {
				return tripper(func(r *http.Request) (*http.Response, error) {
					if r.Method != "POST" || r.URL.Path != path {
						return next.RoundTrip(r)
					}
					orders++
					say := func(body string) (*http.Response, error) {
						if answer.body != "" {
							body = answer.body
						}
						return &http.Response{StatusCode: answer.status, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader(body))}, nil
					}
					if path != "/v1/bundleIds" { // this run makes it, and hears something odd
						made, err := next.RoundTrip(r)
						if err != nil {
							return nil, err
						}
						raw, err := io.ReadAll(made.Body)
						_ = made.Body.Close()
						if err != nil {
							return nil, err
						}
						return say(string(raw))
					}
					a.mu.Lock() // a sibling was quicker
					defer a.mu.Unlock()
					sibling := a.addBundle("org.example.app")
					sibling.attributes["name"] = "Of a sibling"
					store = a.addProfile("Store", sibling.id, "CERTLIVE03")
					store.attributes["profileType"] = "IOS_APP_STORE"
					return say(`{"data":{"type":"bundleIds","id":"` + sibling.id + `","attributes":{"identifier":"org.example.app","name":"Of a sibling","platform":"IOS"}}}`)
				})
			}, aPlan(), t.TempDir(), "--make")
			what := fmt.Sprintf("POST %s answered %d %.20s", path, answer.status, answer.body)
			if store != nil && (store.attributes["profileState"] != "ACTIVE" || len(a.bundles[0].related["bundleIdCapabilities"]) != 1) {
				t.Errorf("%s: the entry of a sibling was changed", what)
			}
			if a.wantMade(t, everything[:c.made]...); r.code != exitUnsure || orders != 1 {
				t.Errorf("%s: exit code %d after %d orders", what, r.code, orders)
			}
			r.has(t, "the answer to POST "+path+" ", "The order may have worked all the same", "unknown: these may have been made\n  "+c.unknown+"\n")
			if answer.status != 201 {
				r.has(t, fmt.Sprintf("the answer to POST %s is %d, and Apple documents only 201", path, answer.status))
				if !strings.Contains(files(t, r.dir)["apple-says.txt"], fmt.Sprintf("POST %s: %d ", path, answer.status)) {
					t.Errorf("%s: Apple's own words are not kept", what)
				}
			}
		}
	}
}

// A 201 that names another entry than the one that was ordered.
func TestThirdAnswerNamesAnotherIdentifier(t *testing.T) {
	a := newApple(t)
	other := a.addBundle("org.example.other")
	r := runWith(t, a, t.Context(), func(next http.RoundTripper) http.RoundTripper {
		return tripper(func(r *http.Request) (*http.Response, error) {
			if r.Method == "POST" && r.URL.Path == "/v1/bundleIds" {
				return &http.Response{StatusCode: 201, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader(`{"data":{"type":"bundleIds","id":"` + other.id + `"}}`))}, nil
			}
			return next.RoundTrip(r)
		})
	}, aPlan(), t.TempDir(), "--make")
	t.Logf("THIRD 201 names another identifier: exit %d, made %v, that one has %v\n%s", r.code, a.made, other.related, r.err)
	if len(a.made) > 0 {
		t.Error("something was made on the wrong entry")
	}
}

// Apple's lists are late: longer than the program waits.
func TestThirdLateLists(t *testing.T) {
	a := newApple(t)
	a.hide = 5 + 40
	r := a.run(t, aPlan(), t.TempDir(), "--make")
	t.Logf("THIRD late lists: exit %d, Apple has %v\n%s", r.code, a.made, r.text()[strings.Index(r.text(), "made: "):])
	r.has(t, "Apple took it, but does not show it as it was ordered", "The next run will not change it", "switch on by hand what is missing of NETWORK_EXTENSIONS PUSH_NOTIFICATIONS, then run this again")
	if a.wantMade(t, everything[0]); r.code != exitStopped || strings.Contains(r.text(), "in some minutes") {
		t.Errorf("exit code %d", r.code)
	}
	a.hide = 0
	r = a.run(t, aPlan(), t.TempDir(), "--make")
	t.Logf("THIRD the run after it: exit %d\n%s", r.code, r.err)
	if a.wantMade(t, everything[0]); r.code != exitStopped {
		t.Errorf("exit code %d", r.code)
	}
	// Two at once, and the list of the loser does not show yet what the other one has made.
	a = newApple(t)
	first := true
	r = runWith(t, a, t.Context(), func(next http.RoundTripper) http.RoundTripper {
		return tripper(func(r *http.Request) (*http.Response, error) {
			if r.Method == "POST" && first {
				first = false
				a.mu.Lock()
				a.addBundle("org.example.app").fresh = true
				a.hide = 3
				a.mu.Unlock()
			}
			return next.RoundTrip(r)
		})
	}, aPlan(), t.TempDir(), "--make")
	t.Logf("THIRD two at once, late list: exit %d\n%s", r.code, r.err)
	r.has(t, "another team has it, or somebody of your own team has made it a moment ago. Look on Apple's website (Identifiers) before you take another one")
	if a.wantMade(t); r.code != exitStopped {
		t.Errorf("exit code %d", r.code)
	}
}

// The identifier of a sibling, with the right capabilities and another name.
func TestThirdIdentifierOfASiblingThatFits(t *testing.T) {
	a := newApple(t)
	a.addBundle("org.example.app", "NETWORK_EXTENSIONS", "PUSH_NOTIFICATIONS").attributes["name"] = "Of a sibling"
	r := a.run(t, aPlan(), "")
	t.Logf("THIRD dry run, the identifier has another name than the plan: exit %d\n%s", r.code, r.text())
	if !strings.Contains(r.text(), "name of the plan: no") {
		t.Error("nothing says that the identifier has another name than in the plan")
	}
	dir := t.TempDir()
	r = a.run(t, aPlan(), dir) // the name itself can be one that is not for everybody
	if strings.Contains(r.text(), "Of a sibling") || !strings.Contains(files(t, dir)["apple-says.txt"], `org.example.app has the name "Of a sibling" at Apple, not "Example App"`) {
		t.Errorf("the name belongs into the private file, and only there: %s", r.text())
	}
	a.bundles[0].attributes["name"] = "Example App"
	dir = t.TempDir()
	if r = a.run(t, aPlan(), dir); !strings.Contains(r.text(), "name of the plan: yes") || strings.Contains(files(t, dir)["apple-says.txt"], "has the name") {
		t.Errorf("it has the name of the plan now: %s", r.text())
	}
}

// Rights of other apps that are no keychain group, and a team that does not fit.
func TestThirdRights(t *testing.T) {
	refused := map[string]string{
		"another team in team-identifier": "has a com.apple.developer.team-identifier that is not the team in its application-identifier",
		"get-task-allow":                  "has get-task-allow switched on",
		"a keychain group with a star":    "asks for the keychain group",
	}
	for name, more := range map[string]string{
		"an app group of another app":      `<key>com.apple.security.application-groups</key><array><string>group.org.example.other</string></array>`,
		"another team in team-identifier":  `<key>com.apple.developer.team-identifier</key><string>OTHER12345</string>`,
		"get-task-allow":                   `<key>get-task-allow</key><true/>`,
		"a keychain group with a star":     `<key>keychain-access-groups</key><array><string>TEAM123456.*</string></array>`,
		"a keychain group of the family":   `<key>keychain-access-groups</key><array><string>TEAM123456.org.example.app.shared</string></array>`,
		"a comment in a group":             `<key>keychain-access-groups</key><array><string>TEAM123456.org.example.app<!-- x -->.shared</string></array>`,
		"an empty list of keychain groups": `<key>keychain-access-groups</key><array/>`,
	} {
		files := aBuild()
		files["App.entitlements"] = `<plist version="1.0"><dict><key>application-identifier</key><string>TEAM123456.org.example.app</string>` + more + `</dict></plist>`
		r := pack(t, lay(t, files, true))
		t.Logf("THIRD %s: exit %d %s", name, r.code, r.err)
		if why := refused[name]; (r.code != 0) != (why != "") || !strings.Contains(r.err, why) {
			t.Errorf("%s: exit code %d: %s", name, r.code, r.err)
		}
	}
	files := aBuild()
	files["App.entitlements"] = `<plist version="1.0"><dict/></plist>`
	r := pack(t, lay(t, files, true))
	t.Logf("THIRD no application-identifier: exit %d\n%s", r.code, r.err)
	if r.code != exitStopped || strings.Contains(r.err, "iPhone") { // what an iPhone does then, nobody has read anywhere
		t.Errorf("exit code %d: %s", r.code, r.err)
	}
}
