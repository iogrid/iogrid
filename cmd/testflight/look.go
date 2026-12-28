package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// look writes down what there is, and changes nothing. A reading that Apple refuses is written down in Apple's words, and
// the look goes on. It names nobody: people are counted, and the other apps of the team have a number.
func (j *job) look(ctx context.Context) error {
	var refusals []error
	var stopped error
	read := func(what string, how func() error) {
		if stopped != nil {
			return
		}
		err := how()
		if no := (*refused)(nil); errors.As(err, &no) {
			j.say("%s: Apple says %d %s", what, no.status, no.text)
			if no.status != http.StatusForbidden && no.status != http.StatusNotFound {
				refusals = append(refusals, fmt.Errorf("%s: %w", what, err))
			}
		} else if err != nil {
			stopped = fmt.Errorf("%s: %w", what, err)
		}
	}

	var app *thing
	read("the app of the plan", func() error {
		found, err := j.matching(ctx, "/v1/apps", "bundleId", "bundleId", j.plan.Targets[0].Identifier)
		switch {
		case err != nil:
			return err
		case len(found) == 0:
			j.say("the app of the plan has no entry in App Store Connect yet. Only a person can make it, on Apple's website")
		default:
			app = &found[0]
			j.say("app %s %s", app.ID, app.Attributes)
		}
		return nil
	})
	if app != nil {
		j.lookAtApp(ctx, *app, read)
	}
	for _, t := range j.plan.Targets {
		read("identifier "+t.Identifier, func() error {
			s, err := j.identifier(ctx, t)
			if err != nil {
				return err
			}
			if s.id == "" {
				j.say("identifier %s: not there", t.Identifier)
				return nil
			}
			j.say("identifier %s: there, with the name %q for %s", s.spelled, s.called, s.platform)
			j.tell(s)
			return nil
		})
	}
	read("profiles for the App Store", func() error { return j.lookAtProfiles(ctx) })
	read("certificates", func() error {
		return j.show(ctx, "certificates", "/v1/certificates", url.Values{
			"fields[certificates]": {"certificateType,serialNumber,expirationDate"}}, "50")
	})
	read("the team", func() error { return j.lookAtTeam(ctx) })
	if j.plan.Tester == "" {
		j.say("the plan names no tester")
	} else {
		read("the tester of the plan", func() error { return j.lookAtTester(ctx) })
	}
	if app != nil && j.plan.Tester != "" {
		read("the access of the tester", func() error {
			found, allApps, appVisible, err := j.access(ctx, app.ID)
			if err != nil {
				return err
			}
			j.say("the access of the tester: a team user with the tester's address: %s; sees all apps (allAppsVisible): %v; the app of the plan among its visibleApps: %s",
				yesno(found), allApps, yesno(appVisible))
			return nil
		})
	}
	j.lookAtOthers(ctx, read)
	return errors.Join(append(refusals, stopped)...)
}

func (j *job) show(ctx context.Context, what, path string, query url.Values, most string) error {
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

func (j *job) lookAtApp(ctx context.Context, app thing, read func(string, func() error)) {
	at := "/v1/apps/" + app.ID
	read("rights in the content of others", func() error {
		var f struct{ ContentRightsDeclaration string }
		err := app.read(&f)
		j.say("rights in the content of others (contentRightsDeclaration): %s", cmp.Or(f.ContentRightsDeclaration, "nobody has answered yet"))
		return err
	})
	read("versions in the App Store", func() error {
		return j.show(ctx, "versions in the App Store", at+"/appStoreVersions", url.Values{}, "20")
	})
	read("newest uploads", func() error {
		return j.show(ctx, "newest uploads", at+"/buildUploads", url.Values{"sort": {"-uploadedDate"},
			"fields[buildUploads]": {"cfBundleShortVersionString,cfBundleVersion,state,uploadedDate"}}, "5")
	})
	read("answers about encryption", func() error {
		return j.show(ctx, "answers about encryption", "/v1/appEncryptionDeclarations", url.Values{"filter[app]": {app.ID}}, "20")
	})
	read("builds", func() error {
		all, more, err := j.builds(ctx, app.ID, "200")
		if err != nil {
			return err
		}
		j.say("builds, the newest first: %d, and older ones that are not shown: %v", len(all), more)
		for _, b := range all {
			j.say("  %s of %s: %s", b.Version, b.UploadedDate, b)
		}
		return nil
	})

	// single reads what an app has once or not at all.
	single := func(what, path string, query url.Values, tell func(thing) error) {
		read(what, func() error {
			var one struct{ Data thing }
			err := j.do(ctx, http.MethodGet, at+path, query, nil, &one)
			if no := (*refused)(nil); errors.As(err, &no) && no.status == http.StatusNotFound {
				j.say("%s: not there. Apple says %s", what, no.text)
				return nil
			}
			if err != nil {
				return err
			}
			if one.Data.ID == "" {
				j.say("%s: not there", what)
				return nil
			}
			return tell(one.Data)
		})
	}
	single("where it is offered", "/appAvailabilityV2", nil, func(t thing) error { return j.lookAtCountries(ctx, t) })
	single("prices", "/appPriceSchedule", nil, func(thing) error {
		j.say("prices: there")
		return nil
	})
	// Not the name and the password of an account to try it with: whoever looks does not need them.
	single("contact for Apple's testers", "/betaAppReviewDetail", url.Values{
		"fields[betaAppReviewDetails]": {"contactFirstName,contactLastName,contactPhone,contactEmail,demoAccountRequired,notes"}}, func(t thing) error {
		said, err := filled(t)
		j.say("contact for Apple's testers: %s", said)
		return err
	})
	single("licence for testers", "/betaLicenseAgreement", nil, func(t thing) error {
		said, err := filled(t)
		j.say("licence for testers: %s", said)
		return err
	})
	read("texts for testers", func() error {
		all, err := j.list(ctx, at+"/betaAppLocalizations", nil)
		if err != nil {
			return err
		}
		j.say("texts for testers, in so many languages: %d", len(all))
		for _, t := range all {
			var f struct{ Locale string }
			if err := t.read(&f); err != nil {
				return err
			}
			said, err := filled(t)
			if err != nil {
				return err
			}
			j.say("  %s: %s", f.Locale, said)
		}
		return nil
	})
	read("groups of testers", func() error {
		groups, err := j.groups(ctx, app.ID)
		if err != nil {
			return err
		}
		j.say("groups of testers: %d", len(groups))
		for _, g := range groups {
			with := "no"
			if t := g.has(j.plan.Tester); t != nil && t.Email != "" {
				with = "yes, " + t.State
			}
			j.say("  %q internal=%v every-build=%v public-link=%v people=%d, the tester of the plan is in it: %s",
				g.Name, g.IsInternalGroup, g.HasAccessToAllBuilds, g.PublicLinkEnabled, len(g.testers), with)
		}
		return nil
	})
}

// filled says which fields have something in them, and not what: it can be somebody's name, number or address.
func filled(t thing) (string, error) {
	var fields map[string]any
	if err := t.read(&fields); err != nil {
		return "", err
	}
	var full, empty []string
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		switch v := fields[name]; v {
		case nil, "":
			empty = append(empty, name)
		case true, false:
			full = append(full, fmt.Sprintf("%s=%v", name, v))
		default:
			full = append(full, name)
		}
	}
	return fmt.Sprintf("filled in %v, empty %v", full, empty), nil
}

// lookAtCountries: TestFlight shows an app also to somebody in whose country Apple does not have it yet, and then cannot
// install it.
func (j *job) lookAtCountries(ctx context.Context, at thing) error {
	where, err := j.list(ctx, "/v2/appAvailabilities/"+at.ID+"/territoryAvailabilities", url.Values{"include": {"territory"}})
	if err != nil {
		return err
	}
	j.say("where it is offered: %d countries on the list, %s", len(where), at.Attributes)
	countries, own := map[string]int{}, "not on the list"
	for _, t := range where {
		var f struct {
			Available       bool
			ContentStatuses []string
		}
		if err := t.read(&f); err != nil {
			return err
		}
		how := fmt.Sprintf("available=%v %v", f.Available, f.ContentStatuses)
		countries[how]++
		if t.Relationships.Territory.Data.ID == j.plan.Country {
			own = how
		}
	}
	for _, how := range slices.Sorted(maps.Keys(countries)) {
		j.say("  %d countries: %s", countries[how], how)
	}
	if j.plan.Country != "" {
		j.say("  %s: %s", j.plan.Country, own)
	}
	return nil
}

// lookAtProfiles names only those of the plan: the name of another one can be that of somebody else's app.
func (j *job) lookAtProfiles(ctx context.Context) error {
	all, err := j.some(ctx, "/v1/profiles", url.Values{"filter[profileType]": {"IOS_APP_STORE"},
		"fields[profiles]": {"name,profileState,expirationDate"}}, "200")
	if err != nil {
		return err
	}
	j.say("profiles for the App Store: %d", len(all))
	for _, t := range all {
		var f struct{ Name, ProfileState, ExpirationDate string }
		if err := t.read(&f); err != nil {
			return err
		}
		name := "another one"
		if slices.ContainsFunc(j.plan.Targets, func(t target) bool { return t.Profile == f.Name }) {
			name = fmt.Sprintf("%q of the plan", f.Name)
		}
		j.say("  %s: %s until %s", name, f.ProfileState, f.ExpirationDate)
	}
	return nil
}

func (j *job) lookAtTeam(ctx context.Context) error {
	all, err := j.list(ctx, "/v1/users", url.Values{"fields[users]": {"username,roles"}})
	if err != nil {
		return err
	}
	roles, own := map[string]int{}, "none, nobody of the team has this address. An internal group takes only people of the team"
	for _, t := range all {
		var f struct {
			Username string
			Roles    []string
		}
		if err := t.read(&f); err != nil {
			return err
		}
		for _, r := range f.Roles {
			roles[r]++
		}
		if j.plan.Tester != "" && strings.EqualFold(f.Username, j.plan.Tester) {
			own = strings.Join(f.Roles, " ")
		}
	}
	j.say("people of the team: %d", len(all))
	for _, r := range slices.Sorted(maps.Keys(roles)) {
		j.say("  %s: %d", r, roles[r])
	}
	if j.plan.Tester != "" {
		j.say("  roles of the tester of the plan: %s", own)
	}
	return nil
}

// access tells, for the team user whose address is the tester's, whether such a user exists, whether it sees all
// apps, and whether the app of the plan is among the apps it may see. It names nobody and reads only. An internal
// group takes only a team member who may see the app, so these three decide whether the tester can be added at all.
func (j *job) access(ctx context.Context, appID string) (found, allApps, appVisible bool, err error) {
	all, err := j.list(ctx, "/v1/users", url.Values{"fields[users]": {"username,allAppsVisible"}})
	if err != nil {
		return false, false, false, err
	}
	var uid string
	for _, t := range all {
		var f struct {
			Username       string
			AllAppsVisible bool
		}
		if err := t.read(&f); err != nil {
			return false, false, false, err
		}
		if strings.EqualFold(f.Username, j.plan.Tester) {
			found, allApps, uid = true, f.AllAppsVisible, t.ID
		}
	}
	if !found || allApps {
		return found, allApps, allApps, nil
	}
	vis, err := j.list(ctx, "/v1/users/"+uid+"/relationships/visibleApps", nil)
	if err != nil {
		return found, allApps, false, err
	}
	for _, v := range vis {
		if v.ID == appID {
			appVisible = true
		}
	}
	return found, allApps, appVisible, nil
}

func yesno(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func (j *job) lookAtTester(ctx context.Context) error {
	all, err := j.testerIn(ctx, "")
	if err != nil {
		return err
	}
	j.say("the tester of the plan, entries at TestFlight: %d", len(all))
	for _, t := range all {
		j.say("  state=%s inviteType=%s", t.State, t.InviteType)
	}
	return nil
}

// testerIn asks for the tester of the plan alone, so nobody else's address comes along: in all of the team, or in these groups.
func (j *job) testerIn(ctx context.Context, groups string) (found []tester, err error) {
	query := url.Values{"filter[email]": {j.plan.Tester}, "fields[betaTesters]": {"email,state,inviteType"}}
	if groups != "" {
		query.Set("filter[betaGroups]", groups)
	}
	all, err := j.list(ctx, "/v1/betaTesters", query)
	if err != nil {
		return nil, err
	}
	for _, one := range all {
		t := tester{id: one.ID}
		if err := one.read(&t); err != nil {
			return nil, err
		}
		if strings.EqualFold(t.Email, j.plan.Tester) {
			found = append(found, t)
		}
	}
	return found, nil
}

// lookAtOthers says of each other app of the team how its newest build stands, and whether the tester gets it. Some of
// these apps are somebody else's, so nothing says which one it is.
func (j *job) lookAtOthers(ctx context.Context, read func(string, func() error)) {
	var others []thing
	read("the other apps of the team", func() error {
		all, err := j.list(ctx, "/v1/apps", url.Values{"fields[apps]": {"bundleId"}})
		if err != nil {
			return err
		}
		for _, t := range all {
			var f struct{ BundleID string }
			if err := t.read(&f); err != nil {
				return err
			}
			if f.BundleID != j.plan.Targets[0].Identifier {
				others = append(others, t)
			}
		}
		j.say("other apps of the team: %d", len(others))
		return nil
	})
	slices.SortFunc(others, func(a, b thing) int { return cmp.Compare(a.ID, b.ID) }) // so that a number stays the same app
	for i, app := range others {
		what := fmt.Sprintf("  other app %d", i+1)
		read(what+", its newest build", func() error {
			all, _, err := j.builds(ctx, app.ID, "1")
			if err != nil {
				return without(err, app.ID)
			}
			said := "none"
			if len(all) > 0 {
				said = all[0].String()
			}
			j.say("%s, its newest build: %s", what, said)
			return nil
		})
		if j.plan.Tester == "" {
			continue
		}
		read(what+", the tester of the plan", func() error {
			groups, err := j.list(ctx, "/v1/betaGroups", url.Values{"filter[app]": {app.ID}, "fields[betaGroups]": {"isInternalGroup"}})
			if err != nil {
				return without(err, app.ID)
			}
			var ids []string
			for _, g := range groups {
				ids = append(ids, g.ID)
			}
			said := "in none of its groups"
			if len(ids) > 0 {
				in, err := j.testerIn(ctx, strings.Join(ids, ","))
				if err != nil {
					return without(err, app.ID)
				}
				if len(in) > 0 {
					said = "in one of its groups, " + in[0].State
				}
			}
			j.say("%s, the tester of the plan: %s", what, said)
			return nil
		})
	}
}

// without takes the number of an app out of an error: with it anybody finds the app.
func without(err error, id string) error {
	if no := (*refused)(nil); errors.As(err, &no) {
		return &refused{no.status, no.what, strings.ReplaceAll(no.text, id, "{id}")}
	}
	return errors.New(strings.ReplaceAll(err.Error(), id, "{id}"))
}

type buildFields struct {
	Version, UploadedDate, ProcessingState string
	Expired                                bool
	UsesNonExemptEncryption                *bool
	beta                                   struct{ InternalBuildState, ExternalBuildState string }
}

func (b buildFields) String() string {
	encryption := "not answered"
	if b.UsesNonExemptEncryption != nil {
		encryption = fmt.Sprint(*b.UsesNonExemptEncryption)
	}
	return fmt.Sprintf("%s, expired=%v, for internal testers %s, for external ones %s, needs papers for its encryption: %s", b.ProcessingState, b.Expired,
		cmp.Or(b.beta.InternalBuildState, "not said"), cmp.Or(b.beta.ExternalBuildState, "not said"), encryption)
}

// builds reads the newest ones of an app, with how each stands for testers, and whether there are more.
func (j *job) builds(ctx context.Context, app, most string) (all []buildFields, more bool, err error) {
	var found answer
	if err := j.do(ctx, http.MethodGet, "/v1/builds", url.Values{"filter[app]": {app}, "sort": {"-uploadedDate"}, "limit": {most}, "include": {"buildBetaDetail"},
		"fields[builds]":           {"version,uploadedDate,expired,processingState,usesNonExemptEncryption,buildBetaDetail"},
		"fields[buildBetaDetails]": {"internalBuildState,externalBuildState"}}, nil, &found); err != nil {
		return nil, false, err
	}
	for _, t := range found.Data {
		var b buildFields
		if err := t.read(&b); err != nil {
			return nil, false, err
		}
		for _, d := range found.Included {
			if d.Type == "buildBetaDetails" && d.ID == t.Relationships.BuildBetaDetail.Data.ID {
				if err := d.read(&b.beta); err != nil {
					return nil, false, err
				}
			}
		}
		all = append(all, b)
	}
	return all, found.Links.Next != "", nil
}
