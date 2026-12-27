package main

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // Apple asks for this sum. The SHA-256 of the plan is what protects the file.
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// target is one identifier with the profile that it gets.
type target struct {
	Identifier string `json:"identifier"`
	Profile    string `json:"profile"`
}

// plan says for whom and for what. It names a person, so it lies in no repository.
type plan struct {
	// Targets are the app and its extensions, the app first: its identifier is the entry in App Store Connect.
	Targets []target `json:"targets"`
	// Serial is the one certificate that signs.
	Serial string `json:"serial"`
	// Version and Build are those in the file, SHA256 is its sum.
	Version string `json:"version"`
	Build   string `json:"build"`
	SHA256  string `json:"sha256"`
	// Group is who gets it, and it holds nobody else but Tester. Internal: members of the team, without a review by Apple.
	Group    string `json:"group"`
	Internal bool   `json:"internal"`
	Tester   string `json:"tester"`
	// Encryption is the answer to Apple's questions about it. Whoever writes the plan answers for it: the program has no answer of its own.
	Encryption *encryption `json:"encryption"`
}

type encryption struct {
	Description string `json:"description"`
	// Proprietary: algorithms that no body of standards has accepted. ThirdParty: accepted ones that are not those of Apple's system.
	Proprietary *bool `json:"proprietary"`
	ThirdParty  *bool `json:"thirdParty"`
	France      *bool `json:"france"`
}

func (p *plan) check(step string) error {
	var wrong []error
	need := func(what, value string) {
		if strings.TrimSpace(value) == "" {
			wrong = append(wrong, errors.New("the plan has no "+what))
		}
	}
	if len(p.Targets) == 0 {
		wrong = append(wrong, errors.New("the plan has no targets"))
	}
	for _, t := range p.Targets {
		need("identifier for a target", t.Identifier)
		if step == "profiles" {
			need("profile for "+t.Identifier, t.Profile)
		}
	}
	if step == "profiles" {
		need("serial", p.Serial)
	}
	if step == "upload" || step == "declare" || step == "invite" {
		need("version", p.Version)
		need("build", p.Build)
	}
	if step == "upload" || step == "invite" {
		need("tester", p.Tester)
	}
	if e := p.Encryption; step == "declare" && (e == nil || e.Description == "" || e.Proprietary == nil || e.ThirdParty == nil || e.France == nil) {
		wrong = append(wrong, errors.New("the plan does not answer all four points about encryption"))
	}
	if step == "upload" {
		need("sha256", p.SHA256)
	}
	if step == "invite" {
		need("group", p.Group)
	}
	return errors.Join(wrong...)
}

// job is one run.
type job struct {
	*apple
	plan  *plan
	out   io.Writer
	keep  func(name string, content []byte) error
	parts *http.Client // for the file itself: other hosts of Apple's, without our token
}

func (j *job) say(format string, a ...any) { _, _ = fmt.Fprintf(j.out, format+"\n", a...) }

// one wants exactly one entry whose field is exactly value: Apple's filters also find longer ones.
func (j *job) one(ctx context.Context, path, filter, field, value string) (thing, error) {
	all, err := j.list(ctx, path, url.Values{"filter[" + filter + "]": {value}})
	if err != nil {
		return thing{}, err
	}
	var found []thing
	for _, t := range all {
		var fields map[string]any
		if err := t.read(&fields); err != nil {
			return thing{}, err
		}
		if fields[field] == value {
			found = append(found, t)
		}
	}
	if len(found) != 1 {
		return thing{}, fmt.Errorf("%s: %d entries with %s %q, and it has to be one", path, len(found), field, value)
	}
	return found[0], nil
}

func (j *job) app(ctx context.Context) (thing, error) {
	return j.one(ctx, "/v1/apps", "bundleId", "bundleId", j.plan.Targets[0].Identifier)
}

type group struct {
	id                   string
	Name                 string
	IsInternalGroup      bool
	HasAccessToAllBuilds bool
	PublicLinkEnabled    bool
	testers              []tester
}

type tester struct {
	id    string
	Email string
	State string
}

func (g *group) others(email string) (n int) {
	for _, t := range g.testers {
		if !strings.EqualFold(t.Email, email) {
			n++
		}
	}
	return n
}

func (g *group) has(email string) *tester {
	for i := range g.testers {
		if strings.EqualFold(g.testers[i].Email, email) {
			return &g.testers[i]
		}
	}
	return nil
}

func (j *job) groups(ctx context.Context, app string) ([]*group, error) {
	all, err := j.list(ctx, "/v1/betaGroups", url.Values{"filter[app]": {app}})
	if err != nil {
		return nil, err
	}
	var groups []*group
	for _, t := range all {
		g := &group{id: t.ID}
		if err := t.read(g); err != nil {
			return nil, err
		}
		in, err := j.list(ctx, "/v1/betaGroups/"+t.ID+"/betaTesters", nil)
		if err != nil {
			return nil, err
		}
		for _, one := range in {
			p := tester{id: one.ID}
			if err := one.read(&p); err != nil {
				return nil, err
			}
			g.testers = append(g.testers, p)
		}
		groups = append(groups, g)
	}
	return groups, nil
}

// look writes down what there is, and changes nothing.
func (j *job) look(ctx context.Context) error {
	app, err := j.app(ctx)
	if err != nil {
		return err
	}
	j.say("app %s %s", app.ID, app.Attributes)
	show := func(what, path string, query url.Values, most string) error {
		all, err := j.some(ctx, path, query, most)
		if err != nil {
			return err
		}
		j.say("%s: %d", what, len(all))
		for _, t := range all {
			j.say("  %s %s", t.ID, t.Attributes)
		}
		return nil
	}
	if err := errors.Join(
		show("versions in the App Store", "/v1/apps/"+app.ID+"/appStoreVersions", url.Values{}, "20"),
		show("newest builds", "/v1/builds", url.Values{"filter[app]": {app.ID}, "sort": {"-uploadedDate"},
			"fields[builds]": {"version,uploadedDate,expired,processingState,usesNonExemptEncryption"}}, "5"),
		show("newest uploads", "/v1/apps/"+app.ID+"/buildUploads", url.Values{"sort": {"-uploadedDate"},
			"fields[buildUploads]": {"cfBundleShortVersionString,cfBundleVersion,state,uploadedDate"}}, "5"),
		show("answers about encryption", "/v1/appEncryptionDeclarations", url.Values{"filter[app]": {app.ID}}, "20"),
		show("people of the team", "/v1/users", url.Values{"fields[users]": {"username,roles,allAppsVisible"}}, "50"),
		show("profiles for the App Store", "/v1/profiles", url.Values{"filter[profileType]": {"IOS_APP_STORE"},
			"fields[profiles]": {"name,profileState,expirationDate"}}, "50"),
		show("certificates", "/v1/certificates", url.Values{
			"fields[certificates]": {"certificateType,serialNumber,expirationDate,name"}}, "50"),
	); err != nil {
		return err
	}
	newest, err := j.some(ctx, "/v1/builds", url.Values{"filter[app]": {app.ID}, "sort": {"-uploadedDate"}}, "1")
	if err != nil {
		return err
	}
	for _, b := range newest {
		if err := j.stands(ctx, b.ID); err != nil {
			return err
		}
	}
	groups, err := j.groups(ctx, app.ID)
	if err != nil {
		return err
	}
	j.say("groups of testers: %d", len(groups))
	for _, g := range groups {
		j.say("  %q internal=%v every-build=%v public-link=%v testers=%d", g.Name, g.IsInternalGroup, g.HasAccessToAllBuilds, g.PublicLinkEnabled, len(g.testers))
		for _, t := range g.testers {
			j.say("    %s %s", t.Email, t.State)
		}
	}
	return j.offered(ctx)
}

// offered shows for each app of the team where Apple offers it, beside its newest build. TestFlight shows an app also to
// somebody in whose country Apple does not have it yet, and then cannot install it.
func (j *job) offered(ctx context.Context) error {
	apps, err := j.list(ctx, "/v1/apps", url.Values{"fields[apps]": {"bundleId"}})
	if err != nil {
		return err
	}
	for _, app := range apps {
		newest, err := j.some(ctx, "/v1/builds", url.Values{"filter[app]": {app.ID}, "sort": {"-uploadedDate"},
			"fields[builds]": {"version,uploadedDate,expired,expirationDate,minOsVersion,buildAudienceType"}}, "1")
		if err != nil {
			return err
		}
		j.say("where it is offered: %s", app.Attributes)
		for _, b := range newest {
			j.say("  newest build %s", b.Attributes)
		}
		var at struct{ Data thing }
		err = j.do(ctx, http.MethodGet, "/v1/apps/"+app.ID+"/appAvailabilityV2", nil, nil, &at)
		if no := (*refused)(nil); errors.As(err, &no) && no.status == http.StatusNotFound {
			j.say("  nobody has said yet where: %s", no.text)
			continue
		}
		if err != nil {
			return err
		}
		j.say("  %s", at.Data.Attributes)
		where, err := j.list(ctx, "/v2/appAvailabilities/"+at.Data.ID+"/territoryAvailabilities", nil)
		if err != nil {
			return err
		}
		countries := map[string]int{}
		for _, t := range where {
			var f struct {
				Available       bool
				ContentStatuses []string
			}
			if err := t.read(&f); err != nil {
				return err
			}
			countries[fmt.Sprintf("available=%v %v", f.Available, f.ContentStatuses)]++
		}
		for _, how := range slices.Sorted(maps.Keys(countries)) {
			j.say("  %d countries: %s", countries[how], how)
		}
	}
	return nil
}

// profiles makes the profile for each target that is not there yet, and keeps the files.
func (j *job) profiles(ctx context.Context) error {
	cert, err := j.certificate(ctx)
	if err != nil {
		return err
	}
	for _, t := range j.plan.Targets {
		id, err := j.one(ctx, "/v1/bundleIds", "identifier", "identifier", t.Identifier)
		if err != nil {
			return err
		}
		content, made, err := j.profile(ctx, t, id.ID, cert)
		if err != nil {
			return err
		}
		if !bytes.Contains(content, []byte("."+t.Identifier+"</string>")) {
			return fmt.Errorf("the profile %q is not for %s", t.Profile, t.Identifier)
		}
		if err := j.keep(t.Identifier+".mobileprovision", content); err != nil {
			return err
		}
		j.say("profile %q for %s: made now: %v, packet-tunnel-provider in it: %v", t.Profile, t.Identifier, made,
			bytes.Contains(content, []byte("packet-tunnel-provider")))
	}
	return nil
}

// certificate finds the one that the plan names. It has to be for distribution and valid, and no
// other one is ever taken in its place.
func (j *job) certificate(ctx context.Context) (string, error) {
	all, err := j.list(ctx, "/v1/certificates", nil)
	if err != nil {
		return "", err
	}
	var found []string
	for _, t := range all {
		var c struct{ SerialNumber, CertificateType, ExpirationDate string }
		if err := t.read(&c); err != nil {
			return "", err
		}
		if !strings.EqualFold(strings.TrimLeft(c.SerialNumber, "0"), strings.TrimLeft(j.plan.Serial, "0")) {
			continue
		}
		if c.CertificateType != "DISTRIBUTION" && c.CertificateType != "IOS_DISTRIBUTION" {
			return "", fmt.Errorf("the certificate of the plan is of the kind %s", c.CertificateType)
		}
		ends, err := appleTime(c.ExpirationDate)
		if err != nil || time.Until(ends) < 24*time.Hour {
			return "", errors.New("the certificate of the plan has ended, or does so within a day")
		}
		found = append(found, t.ID)
	}
	if len(found) != 1 {
		return "", fmt.Errorf("%d certificates with the serial number of the plan, and it has to be one", len(found))
	}
	return found[0], nil
}

func appleTime(text string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, text)
	if err != nil {
		t, err = time.Parse("2006-01-02T15:04:05.000-0700", text)
	}
	return t, err
}

func (j *job) profile(ctx context.Context, t target, bundle, cert string) (content []byte, made bool, err error) {
	all, err := j.list(ctx, "/v1/profiles", url.Values{"filter[name]": {t.Profile}})
	if err != nil {
		return nil, false, err
	}
	type fields struct{ Name, ProfileState, ProfileType, ProfileContent string }
	for _, p := range all {
		var f fields
		if err := p.read(&f); err != nil {
			return nil, false, err
		}
		if f.Name != t.Profile {
			continue
		}
		with, err := j.list(ctx, "/v1/profiles/"+p.ID+"/certificates", nil)
		if err != nil {
			return nil, false, err
		}
		if f.ProfileState != "ACTIVE" || f.ProfileType != "IOS_APP_STORE" || len(with) != 1 || with[0].ID != cert {
			return nil, false, fmt.Errorf("a profile %q is there and is something else. Take another name: this program changes and deletes none", t.Profile)
		}
		content, err = base64.StdEncoding.DecodeString(f.ProfileContent)
		return content, false, err
	}
	p, err := j.send(ctx, http.MethodPost, "/v1/profiles", map[string]any{
		"type":       "profiles",
		"attributes": map[string]string{"name": t.Profile, "profileType": "IOS_APP_STORE"},
		"relationships": map[string]any{
			"bundleId":     map[string]any{"data": link{"bundleIds", bundle}},
			"certificates": map[string]any{"data": []link{{"certificates", cert}}},
		},
	})
	if err != nil {
		return nil, false, err
	}
	var f fields
	if err := p.read(&f); err != nil {
		return nil, true, err
	}
	content, err = base64.StdEncoding.DecodeString(f.ProfileContent)
	return content, true, err
}

const (
	most       = 1 << 30 // bytes of an app
	lookAgain  = 15 * time.Second
	appleTakes = 25 * time.Minute // to look through a file
)

// upload hands one signed file to Apple. No tester gets it by that: a group that gets every build
// by itself stops it, unless the tester of the plan is alone in there.
func (j *job) upload(ctx context.Context, file string) error {
	f, err := os.Open(file)
	if err != nil {
		return errors.New("the file of the app cannot be opened")
	}
	defer func() { _ = f.Close() }()
	sum, md := sha256.New(), md5.New() //nolint:gosec // as above
	size, err := io.Copy(io.MultiWriter(sum, md), io.LimitReader(f, most+1))
	if err != nil || size == 0 || size > most {
		return errors.New("the file of the app is empty, too large or cannot be read")
	}
	if got := hex.EncodeToString(sum.Sum(nil)); !strings.EqualFold(got, j.plan.SHA256) {
		return errors.New("the file is not the one of the plan: its SHA-256 is another one")
	}
	app, err := j.app(ctx)
	if err != nil {
		return err
	}
	groups, err := j.groups(ctx, app.ID)
	if err != nil {
		return err
	}
	for _, g := range groups {
		if n := g.others(j.plan.Tester); g.HasAccessToAllBuilds && n > 0 {
			return fmt.Errorf("the group %q gets every build by itself, and %d others are in there. They would lose what they have installed", g.Name, n)
		}
	}
	id, err := j.uploadOf(ctx, app.ID)
	if err != nil {
		return err
	}
	if id == "" {
		if id, err = j.hand(ctx, app.ID, f, size, hex.EncodeToString(md.Sum(nil))); err != nil {
			return err
		}
	}
	return j.wait(ctx, "/v1/buildUploads/"+id)
}

// uploadOf finds an upload of the same version and build that Apple has, or is looking through. One
// that failed, or that never got its file, counts for nothing.
func (j *job) uploadOf(ctx context.Context, app string) (string, error) {
	all, err := j.list(ctx, "/v1/apps/"+app+"/buildUploads", url.Values{
		"filter[cfBundleShortVersionString]": {j.plan.Version}, "filter[cfBundleVersion]": {j.plan.Build}})
	if err != nil {
		return "", err
	}
	for _, t := range all {
		var u uploadFields
		if err := t.read(&u); err != nil {
			return "", err
		}
		switch u.State.State {
		case "FAILED", "AWAITING_UPLOAD":
		case "PROCESSING", "COMPLETE":
			j.say("%s (%s) is there already: %s", j.plan.Version, j.plan.Build, u.State.State)
			return t.ID, nil
		default:
			return "", fmt.Errorf("an earlier upload of %s (%s) stands at %s. Take the next build number", j.plan.Version, j.plan.Build, u.State.State)
		}
	}
	return "", nil
}

type uploadFields struct {
	State struct {
		State                   string
		Errors, Warnings, Infos []struct{ Code, Description string }
	}
}

type part struct {
	Method, URL    string
	Length, Offset int64
	RequestHeaders []struct{ Name, Value string }
}

func (j *job) hand(ctx context.Context, app string, f *os.File, size int64, sum string) (string, error) {
	up, err := j.send(ctx, http.MethodPost, "/v1/buildUploads", map[string]any{
		"type": "buildUploads",
		"attributes": map[string]string{"cfBundleShortVersionString": j.plan.Version,
			"cfBundleVersion": j.plan.Build, "platform": "IOS"},
		"relationships": map[string]any{"app": map[string]any{"data": link{"apps", app}}},
	})
	if err != nil {
		return "", err
	}
	at, err := j.send(ctx, http.MethodPost, "/v1/buildUploadFiles", map[string]any{
		"type": "buildUploadFiles",
		"attributes": map[string]any{"assetType": "ASSET", "fileName": "app.ipa", "fileSize": size,
			"uti": "com.apple.ipa"},
		"relationships": map[string]any{"buildUpload": map[string]any{"data": link{"buildUploads", up.ID}}},
	})
	if err != nil {
		return "", err
	}
	var a struct{ UploadOperations []part }
	if err := at.read(&a); err != nil {
		return "", err
	}
	if err := covers(a.UploadOperations, size); err != nil {
		return "", err
	}
	for i, p := range a.UploadOperations {
		if err := j.put(ctx, p, f); err != nil {
			return "", fmt.Errorf("part %d of %d: %w", i+1, len(a.UploadOperations), err)
		}
	}
	done := func(attributes map[string]any) error {
		attributes["uploaded"] = true
		_, err := j.send(ctx, http.MethodPatch, "/v1/buildUploadFiles/"+at.ID,
			map[string]any{"type": "buildUploadFiles", "id": at.ID, "attributes": attributes})
		return err
	}
	if err := done(map[string]any{"sourceFileChecksums": map[string]any{
		"file": map[string]string{"hash": sum, "algorithm": "MD5"}}}); err != nil {
		return "", err
	}
	j.say("the file is with Apple: %d bytes in %d parts", size, len(a.UploadOperations))
	return up.ID, nil
}

// covers wants each byte of the file in exactly one part.
func covers(parts []part, size int64) error {
	var at int64
	for _, p := range parts {
		to, err := url.Parse(p.URL)
		if err != nil || to.Scheme != "https" || p.Offset != at || p.Length <= 0 {
			return errors.New("the parts that Apple asks for do not make up the file")
		}
		at += p.Length
	}
	if at != size {
		return errors.New("the parts that Apple asks for do not make up the file")
	}
	return nil
}

// put sends one part. The same part twice is the same part, so it may be tried again.
func (j *job) put(ctx context.Context, p part, f io.ReaderAt) error {
	for n := 1; ; n++ {
		req, err := http.NewRequestWithContext(ctx, p.Method, p.URL, io.NewSectionReader(f, p.Offset, p.Length))
		if err != nil {
			return errors.New("the address that Apple names is none")
		}
		req.ContentLength = p.Length
		for _, h := range p.RequestHeaders {
			req.Header.Set(h.Name, h.Value)
		}
		var why string
		res, err := j.parts.Do(req)
		if err != nil {
			why = "no answer"
		} else {
			_ = res.Body.Close()
			if res.StatusCode < 300 {
				return nil
			}
			why = res.Status
		}
		if n == 4 {
			return errors.New(why) // the address holds a signature, so it is no part of the text
		}
		if err := j.pause(ctx, time.Duration(n)*5*time.Second); err != nil {
			return err
		}
	}
}

// wait asks until Apple has looked through the file, and says what it has found.
func (j *job) wait(ctx context.Context, path string) error {
	ctx, cancel := context.WithTimeout(ctx, appleTakes)
	defer cancel()
	for {
		var now struct{ Data thing }
		if err := j.do(ctx, http.MethodGet, path, nil, nil, &now); err != nil {
			return err
		}
		var u uploadFields
		if err := now.Data.read(&u); err != nil {
			return err
		}
		switch u.State.State {
		case "COMPLETE", "FAILED":
			said, _ := json.Marshal(u.State)
			j.say("%s", said)
			if u.State.State == "FAILED" {
				return errors.New("the file is not taken by Apple")
			}
			return nil
		}
		if err := j.pause(ctx, lookAgain); err != nil {
			return errors.New("the file is still being looked through by Apple. Start the step again: it goes on with the same upload")
		}
	}
}

// invite gives the build to the one group of the plan, with the one tester of the plan in it.
func (j *job) invite(ctx context.Context) error {
	app, err := j.app(ctx)
	if err != nil {
		return err
	}
	build, err := j.build(ctx, app.ID)
	if err != nil {
		return err
	}
	groups, err := j.groups(ctx, app.ID)
	if err != nil {
		return err
	}
	var g *group
	for _, one := range groups {
		if one.Name != j.plan.Group {
			continue
		}
		if g != nil {
			return errors.New("two groups have the name of the plan")
		}
		g = one
	}
	if g != nil && (g.IsInternalGroup != j.plan.Internal || g.PublicLinkEnabled || g.others(j.plan.Tester) > 0) {
		return errors.New("the group of the plan is of another kind, has a public link or holds somebody else. Take another name")
	}
	if g == nil {
		made, err := j.send(ctx, http.MethodPost, "/v1/betaGroups", map[string]any{
			"type": "betaGroups",
			"attributes": map[string]any{"name": j.plan.Group, "isInternalGroup": j.plan.Internal,
				"hasAccessToAllBuilds": false, "feedbackEnabled": true},
			"relationships": map[string]any{"app": map[string]any{"data": link{"apps", app.ID}}},
		})
		if err != nil {
			return err
		}
		g = &group{id: made.ID, Name: j.plan.Group, IsInternalGroup: j.plan.Internal}
		j.say("group %q: made now", g.Name)
	}
	if err := j.join(ctx, g); err != nil {
		return err
	}
	has, err := j.list(ctx, "/v1/builds", url.Values{"filter[betaGroups]": {g.id}, "filter[id]": {build}})
	if err != nil {
		return err
	}
	if len(has) == 0 {
		if _, err := j.send(ctx, http.MethodPost, "/v1/betaGroups/"+g.id+"/relationships/builds", []link{{"builds", build}}); err != nil {
			return err
		}
	}
	// Apple's lists show what was made only after a while.
	for range 20 {
		groups, err = j.groups(ctx, app.ID)
		if err != nil {
			return err
		}
		for _, one := range groups {
			if t := one.has(j.plan.Tester); one.id == g.id && t != nil {
				j.say("the build is in the group %q, and the tester is %s", g.Name, t.State)
				return j.stands(ctx, build)
			}
		}
		if err := j.pause(ctx, lookAgain); err != nil {
			return err
		}
	}
	return errors.New("the build is in the group, and the tester is not there yet. Look again")
}

// stands says how the build stands for testers: also whether Apple waits for the answer about encryption.
func (j *job) stands(ctx context.Context, build string) error {
	var now struct{ Data thing }
	if err := j.do(ctx, http.MethodGet, "/v1/builds/"+build+"/buildBetaDetail", nil, nil, &now); err != nil {
		return err
	}
	j.say("the build stands at %s", now.Data.Attributes)
	return nil
}

// declare gives Apple the plan's answer about encryption for the build. An answer that is there already and says the same is taken.
func (j *job) declare(ctx context.Context) error {
	app, err := j.app(ctx)
	if err != nil {
		return err
	}
	build, err := j.build(ctx, app.ID)
	if err != nil {
		return err
	}
	e := j.plan.Encryption
	if !*e.Proprietary && (!*e.ThirdParty || !*e.France) {
		return j.noPapers(ctx, build)
	}
	all, err := j.list(ctx, "/v1/appEncryptionDeclarations", url.Values{"filter[app]": {app.ID}})
	if err != nil {
		return err
	}
	var id string
	for _, t := range all {
		var f struct {
			ContainsProprietaryCryptography, ContainsThirdPartyCryptography, AvailableOnFrenchStore *bool
			AppEncryptionDeclarationState                                                           string
		}
		if err := t.read(&f); err != nil {
			return err
		}
		if same(f.ContainsProprietaryCryptography, e.Proprietary) && same(f.ContainsThirdPartyCryptography, e.ThirdParty) &&
			same(f.AvailableOnFrenchStore, e.France) && f.AppEncryptionDeclarationState == "APPROVED" {
			id = t.ID
		}
	}
	if id == "" {
		made, err := j.send(ctx, http.MethodPost, "/v1/appEncryptionDeclarations", map[string]any{
			"type": "appEncryptionDeclarations",
			"attributes": map[string]any{"appDescription": e.Description, "containsProprietaryCryptography": *e.Proprietary,
				"containsThirdPartyCryptography": *e.ThirdParty, "availableOnFrenchStore": *e.France},
			"relationships": map[string]any{"app": map[string]any{"data": link{"apps", app.ID}}},
		})
		if err != nil {
			return err
		}
		id = made.ID
		j.say("the answer about encryption: %s", made.Attributes)
	}
	if _, err := j.send(ctx, http.MethodPost, "/v1/appEncryptionDeclarations/"+id+"/relationships/builds", []link{{"builds", build}}); err != nil {
		return err
	}
	return j.stands(ctx, build)
}

// noPapers is the answer for an app of which Apple wants no document: no algorithm that no body of standards has accepted, and
// standard ones beside those of iOS only outside of France ("Export compliance documentation for encryption"). Apple takes no
// declaration then, and calls such encryption exempt ("Complying with encryption export regulations").
func (j *job) noPapers(ctx context.Context, build string) error {
	all, err := j.list(ctx, "/v1/builds", url.Values{"filter[id]": {build}})
	if err != nil {
		return err
	}
	if len(all) != 1 || all[0].ID != build {
		return errors.New("the build is not in Apple's list")
	}
	var f struct{ UsesNonExemptEncryption *bool }
	if err := all[0].read(&f); err != nil {
		return err
	}
	switch {
	case f.UsesNonExemptEncryption == nil:
		if _, err := j.send(ctx, http.MethodPatch, "/v1/builds/"+build, map[string]any{"type": "builds", "id": build,
			"attributes": map[string]bool{"usesNonExemptEncryption": false}}); err != nil {
			return err
		}
		j.say("the answer about encryption: Apple needs no document")
	case *f.UsesNonExemptEncryption:
		return errors.New("the build itself says that Apple needs a document about its encryption, and the plan says that it needs none")
	default:
		j.say("the build says already that Apple needs no document about its encryption")
	}
	return j.stands(ctx, build)
}

func same(a, b *bool) bool { return a != nil && b != nil && *a == *b }

// join puts the tester into the group. A person has one record for all apps of the team, and it is taken when it is there.
func (j *job) join(ctx context.Context, g *group) error {
	if g.has(j.plan.Tester) != nil {
		return nil
	}
	all, err := j.list(ctx, "/v1/betaTesters", url.Values{"filter[email]": {j.plan.Tester}})
	if err != nil {
		return err
	}
	for _, t := range all {
		var f tester
		if err := t.read(&f); err != nil {
			return err
		}
		if strings.EqualFold(f.Email, j.plan.Tester) {
			_, err := j.send(ctx, http.MethodPost, "/v1/betaGroups/"+g.id+"/relationships/betaTesters", []link{{"betaTesters", t.ID}})
			return err
		}
	}
	_, err = j.send(ctx, http.MethodPost, "/v1/betaTesters", map[string]any{
		"type":          "betaTesters",
		"attributes":    map[string]string{"email": j.plan.Tester},
		"relationships": map[string]any{"betaGroups": map[string]any{"data": []link{{"betaGroups", g.id}}}},
	})
	return err
}

// build waits for the build of the plan until a tester could get it.
func (j *job) build(ctx context.Context, app string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, appleTakes)
	defer cancel()
	for {
		all, err := j.list(ctx, "/v1/builds", url.Values{"filter[app]": {app}, "filter[version]": {j.plan.Build},
			"filter[preReleaseVersion.version]": {j.plan.Version}})
		if err != nil {
			return "", err
		}
		if len(all) > 1 {
			return "", errors.New("two builds have the version and the number of the plan")
		}
		if len(all) == 1 {
			var f struct{ ProcessingState string }
			if err := all[0].read(&f); err != nil {
				return "", err
			}
			switch {
			case f.ProcessingState == "VALID":
				return all[0].ID, nil
			case f.ProcessingState != "PROCESSING":
				return "", errors.New("the build is " + f.ProcessingState)
			}
		}
		if err := j.pause(ctx, lookAgain); err != nil {
			return "", errors.New("the build is still being looked through by Apple. Start the step again")
		}
	}
}
