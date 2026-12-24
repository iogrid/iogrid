package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const adHoc = "IOS_APP_ADHOC"

// settle is how long a capability gets to reach new profiles. Without a wait
// mobile-ios-ci.yml got some that lacked it (#575).
const settle = 30 * time.Second

// job is one run of "adhoc profiles". It reads everything first. If anything is not as the
// plan says, it makes nothing at all.
type job struct {
	*client
	plan *plan
	out  string
	say  func(string, ...any) // for a public log: counts, identifiers, yes and no

	certificate string   // Apple's ids
	devices     []string // sorted
	apps        []*state
	names       map[string]bool // of all profiles of the team
	made        struct{ identifiers, capabilities, profiles int }
}

// state is an app of the plan and what of it is at Apple already.
type state struct {
	app
	id      string // "" while the identifier is not there
	profile string // the id of a profile that fits
}

func (p *program) profiles(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("profiles", flag.ContinueOnError)
	planFile, out, makeThem := fs.String("plan", "", ""), fs.String("out", "", ""), fs.Bool("make", false, "")
	if err := parse(fs, args, "plan"); err != nil {
		return err
	}
	if *makeThem && *out == "" {
		return wrongCall{errors.New("--make needs --out, a folder for the profiles")}
	}
	plan, err := readPlan(*planFile)
	if err != nil {
		return wrongCall{err}
	}
	key, err := readKey(p.getenv)
	if err != nil {
		return wrongCall{err}
	}
	if *makeThem { // before anything is made that could not be written down then
		if err := writePrivate(*out, ".try", nil); err != nil {
			return err
		}
		if err := os.Remove(filepath.Join(*out, ".try")); err != nil {
			return errors.New("the folder of --out does not take files")
		}
	}
	var notes strings.Builder
	j := &job{plan: plan, out: *out, say: p.say, names: map[string]bool{}}
	j.client = newClient(p, key, *makeThem, func(text string) { notes.WriteString(text + "\n\n") })
	err = j.run(ctx, *makeThem)
	switch {
	case notes.Len() == 0:
	case *out == "":
		p.say("Apple said more; with --out DIR it is kept in a file")
	default:
		if noteErr := writePrivate(*out, "apple-says.txt", []byte(notes.String())); noteErr != nil {
			return errors.Join(err, noteErr)
		}
		p.say("Apple said more; it is in apple-says.txt in the folder of --out")
	}
	return err
}

func (j *job) run(ctx context.Context, makeThem bool) error {
	if makeThem {
		j.say("dry run: no")
	} else {
		j.say("dry run: yes, nothing is made at Apple")
	}
	if err := j.look(ctx); err != nil {
		return fmt.Errorf("nothing was made at Apple:\n%w", err)
	}
	if !makeThem {
		j.say("Whether another team has an identifier, Apple says only when it is made.")
		return nil
	}
	written := 0
	var err error
	for _, s := range j.apps {
		if err = j.finish(ctx, s); err != nil {
			break
		}
		written++
	}
	j.say("made: %d identifiers, %d capabilities, %d profiles", j.made.identifiers, j.made.capabilities, j.made.profiles)
	j.say("profiles written: %d of %d", written, len(j.apps))
	return err
}

// look reads what is there and returns everything that does not fit the plan.
func (j *job) look(ctx context.Context) error {
	var wrong []error
	for _, step := range []func(context.Context) ([]error, error){j.lookAtCertificate, j.lookAtDevices, j.lookAtApps} {
		more, err := step(ctx)
		if err != nil {
			return err
		}
		wrong = append(wrong, more...)
	}
	if len(wrong) > 0 {
		return errors.Join(wrong...) // without the right certificate or devices no profile can be judged
	}
	return j.lookAtProfiles(ctx)
}

func (j *job) lookAtCertificate(ctx context.Context) (wrong []error, err error) {
	all, _, err := j.list(ctx, "/v1/certificates", url.Values{
		"fields[certificates]": {"certificateType,serialNumber,expirationDate"},
	})
	if err != nil {
		return nil, err
	}
	want := j.plan.Certificate
	all = slices.DeleteFunc(all, func(c resource) bool {
		return want.ID != "" && c.ID != want.ID ||
			want.Serial != "" && plainSerial(c.Attributes.SerialNumber) != plainSerial(want.Serial)
	})
	j.say("certificate of the plan is there: %s", yes(len(all) == 1))
	if len(all) != 1 {
		return []error{errors.New("the certificate of the plan is not there. No other one is taken, and none is made")}, nil
	}
	c := all[0]
	distributes := slices.Contains([]string{"DISTRIBUTION", "IOS_DISTRIBUTION"}, c.Attributes.CertificateType)
	j.say("it is for distribution: %s", yes(distributes))
	if !distributes {
		wrong = append(wrong, errors.New("the certificate of the plan is not for distribution"))
	}
	left := c.Attributes.ExpirationDate.Sub(j.now())
	j.say("it is valid: %s, days left: %d", yes(left > 0), max(0, int(left/(24*time.Hour))))
	if left <= 0 {
		wrong = append(wrong, errors.New("the certificate of the plan has ended"))
	}
	j.certificate = c.ID
	return wrong, nil
}

// lookAtDevices does not ask for the numbers of the devices, so this program never has them.
func (j *job) lookAtDevices(ctx context.Context) (wrong []error, err error) {
	all, _, err := j.list(ctx, "/v1/devices", url.Values{"fields[devices]": {"name,deviceClass,status"}})
	if err != nil {
		return nil, err
	}
	bad := func(i int, text string) { wrong = append(wrong, fmt.Errorf("devices[%d] of the plan %s", i, text)) }
	for i, want := range j.plan.Devices {
		at := slices.IndexFunc(all, func(d resource) bool { return d.ID == want })
		if at < 0 {
			named := func(d resource) bool { return d.Attributes.Name == want }
			if at = slices.IndexFunc(all, named); at >= 0 && slices.ContainsFunc(all[at+1:], named) {
				bad(i, "is the name of more than one device; give Apple's id")
				continue
			}
		}
		switch {
		case at < 0:
			bad(i, "is not registered at Apple, and this program registers none")
		case all[at].Attributes.DeviceClass != "IPHONE":
			bad(i, "is no iPhone")
		case all[at].Attributes.Status != "ENABLED":
			bad(i, "is switched off at Apple")
		case slices.Contains(j.devices, all[at].ID):
			bad(i, "is there twice, by its id and by its name")
		default:
			j.devices = append(j.devices, all[at].ID)
		}
	}
	slices.Sort(j.devices)
	j.say("devices of the plan that are registered iPhones: %d of %d", len(j.devices), len(j.plan.Devices))
	return wrong, nil
}

func (j *job) lookAtApps(ctx context.Context) (wrong []error, err error) {
	for _, a := range j.plan.Apps {
		s := &state{app: a}
		j.apps = append(j.apps, s)
		there, has, err := j.readIdentifier(ctx, a.Identifier)
		if err != nil {
			return nil, err
		}
		if there == nil {
			for _, c := range a.Capabilities {
				if capabilities[c] {
					wrong = append(wrong, fmt.Errorf("%s: %s takes more than being switched on. Make this identifier by hand on Apple's website", a.Identifier, c))
				}
			}
			continue
		}
		s.id = there.ID
		if p := there.Attributes.Platform; p != "IOS" && p != "UNIVERSAL" {
			wrong = append(wrong, fmt.Errorf("%s is there, but not for iPhones", a.Identifier))
		}
		if err := a.differs(has); err != nil {
			wrong = append(wrong, fmt.Errorf("%w. This program does not change it: ask who uses it, then change it by hand or change the plan", err))
		}
	}
	return wrong, nil
}

// differs says how the capabilities that an identifier has are not those of the plan.
func (a app) differs(has []string) error {
	missing := slices.DeleteFunc(slices.Clone(a.Capabilities), func(c string) bool { return slices.Contains(has, c) })
	more := slices.DeleteFunc(slices.Clone(has), func(c string) bool {
		return slices.Contains(a.Capabilities, c) || slices.Contains(byApple, c)
	})
	if len(missing)+len(more) == 0 {
		return nil
	}
	list := func(c []string) string {
		if len(c) == 0 {
			return "none"
		}
		return strings.Join(c, " ")
	}
	return fmt.Errorf("%s is there with other capabilities than in the plan. Missing: %s. More: %s", a.Identifier, list(missing), list(more))
}

// readIdentifier returns nil if the team does not have it, and what is switched on for it.
func (j *job) readIdentifier(ctx context.Context, identifier string) (*resource, []string, error) {
	found, included, err := j.list(ctx, "/v1/bundleIds", url.Values{
		"filter[identifier]":           {identifier},
		"fields[bundleIds]":            {"identifier,platform,bundleIdCapabilities"},
		"include":                      {"bundleIdCapabilities"},
		"fields[bundleIdCapabilities]": {"capabilityType"},
		"limit[bundleIdCapabilities]":  {fmt.Sprint(mostRelated)},
	})
	if err != nil {
		return nil, nil, err
	}
	// Apple does not say what the filter finds; it may be org.example.app.widget as well.
	found = slices.DeleteFunc(found, func(r resource) bool { return r.Attributes.Identifier != identifier })
	if len(found) == 0 {
		return nil, nil, nil
	}
	ids, all, err := found[0].related("bundleIdCapabilities")
	if err != nil {
		return nil, nil, err
	}
	var has []string
	for _, r := range included {
		if c := r.Attributes.CapabilityType; slices.Contains(ids, r.ID) && harmless.MatchString(c) {
			has = append(has, c)
		}
	}
	slices.Sort(has)
	if has = slices.Compact(has); !all || len(found) > 1 || len(has) != len(ids) {
		return nil, nil, fmt.Errorf("%s: Apple does not show all of its capabilities, so this program cannot decide", identifier)
	}
	return &found[0], has, nil
}

func (j *job) lookAtProfiles(ctx context.Context) error {
	all, err := j.readProfiles(ctx, "")
	if err != nil {
		return err
	}
	for _, p := range all {
		j.names[p.Attributes.Name] = true
	}
	for _, s := range j.apps {
		if s.id != "" {
			if s.profile, err = j.fitting(s, all); err != nil {
				return err
			}
		}
		j.say("%s", s.Identifier)
		j.say("  identifier is there with the right capabilities: %s", yes(s.id != ""))
		if s.id == "" {
			j.say("  capabilities to switch on: %d", len(s.Capabilities))
		}
		j.say("  a profile that fits is there: %s", yes(s.profile != ""))
		if s.profile == "" {
			j.say("  the name of the plan is free for a new one: %s", yes(!j.names[s.Profile]))
		}
	}
	return nil
}

// readProfiles returns all profiles of the team, or with an id that one with its content.
func (j *job) readProfiles(ctx context.Context, id string) ([]resource, error) {
	fields := "name,profileType,profileState,expirationDate,bundleId,devices,certificates"
	query := url.Values{
		"include":              {"bundleId,devices,certificates"},
		"fields[bundleIds]":    {"identifier"},
		"fields[certificates]": {"certificateType"},
		"fields[devices]":      {"status"}, // or their numbers come along
		"limit[certificates]":  {fmt.Sprint(mostRelated)},
		"limit[devices]":       {fmt.Sprint(mostRelated)},
	}
	if id != "" {
		fields += ",profileContent"
		query.Set("filter[id]", id)
	}
	query.Set("fields[profiles]", fields)
	found, _, err := j.list(ctx, "/v1/profiles", query)
	return found, err
}

// fitting returns the id of a profile for s, or "". The one with the name of the plan is
// taken first, then the one that lasts longest.
func (j *job) fitting(s *state, all []resource) (string, error) {
	var best *resource
	for i := range all {
		p := &all[i]
		fits, err := j.fits(s, p)
		if err != nil {
			return "", err
		}
		if !fits || p.Attributes.Name != s.Profile && best != nil &&
			(best.Attributes.Name == s.Profile || !p.Attributes.ExpirationDate.After(best.Attributes.ExpirationDate.Time)) {
			continue
		}
		best = p
	}
	if best == nil {
		return "", nil
	}
	return best.ID, nil
}

// fits reports whether p is a valid ad hoc profile for s with exactly the certificate and the
// devices of the plan.
func (j *job) fits(s *state, p *resource) (bool, error) {
	a := p.Attributes
	if a.ProfileType != adHoc || a.ProfileState != "ACTIVE" || !a.ExpirationDate.After(j.now()) {
		return false, nil
	}
	for _, want := range []struct {
		name string
		ids  []string
	}{{"bundleId", []string{s.id}}, {"certificates", []string{j.certificate}}, {"devices", j.devices}} {
		ids, all, err := p.related(want.name)
		if err != nil {
			return false, err
		}
		ids = slices.Clone(ids)
		slices.Sort(ids)
		if !all || !slices.Equal(ids, want.ids) {
			return false, nil
		}
	}
	return true, nil
}

// finish makes what is missing of s and writes the profile down.
func (j *job) finish(ctx context.Context, s *state) error {
	if s.id == "" {
		if err := j.makeIdentifier(ctx, s); err != nil {
			return err
		}
		if err := j.switchOn(ctx, s); err != nil {
			return fmt.Errorf("%s was made, but not all of its capabilities: %w.\n"+
				"This program does not change an identifier that is there. Switch them on by hand on Apple's website (Identifiers), then run this again", s.Identifier, err)
		}
		if len(s.Capabilities) > 0 {
			if err := j.sleep(ctx, settle); err != nil {
				return err
			}
		}
	}
	if s.profile == "" {
		if err := j.makeProfile(ctx, s); err != nil {
			return err
		}
	}
	var content []byte
	err := j.until(ctx, s.Identifier+", its profile", func() (bool, error) {
		found, err := j.readProfiles(ctx, s.profile)
		if err != nil || len(found) != 1 {
			return false, err
		}
		content = found[0].Attributes.ProfileContent
		return j.fits(s, &found[0])
	})
	if err != nil {
		return err
	}
	if len(content) == 0 {
		return fmt.Errorf("%s: Apple gives the profile without its content", s.Identifier)
	}
	for _, c := range s.Capabilities {
		// The list of rights stands in the profile as text.
		if right := rightOf[c]; right != "" && !bytes.Contains(content, []byte("<key>"+right+"</key>")) {
			return fmt.Errorf("%s: its profile is there, but without the right for %s. Most likely it was made before Apple had passed the capability on.\n"+
				"This program deletes nothing: delete that profile by hand on Apple's website (Profiles), then run this again", s.Identifier, c)
		}
	}
	return writePrivate(j.out, s.Identifier+".mobileprovision", content)
}

func (j *job) makeIdentifier(ctx context.Context, s *state) error {
	made, err := j.create(ctx, "/v1/bundleIds",
		document("bundleIds", object{"identifier": s.Identifier, "name": s.Name, "platform": "IOS"}, nil),
		func() (*resource, error) {
			there, _, err := j.readIdentifier(ctx, s.Identifier)
			return there, err
		})
	switch {
	case isConflict(err) && strings.Contains(err.Error(), "/attributes/name"):
		return fmt.Errorf("%s: %w. Apple does not take the name in the plan", s.Identifier, err)
	case isConflict(err):
		return fmt.Errorf("%s: %w. The identifier is not free: most likely another team has it. Take another one", s.Identifier, err)
	case err != nil:
		return fmt.Errorf("%s: %w", s.Identifier, err)
	}
	s.id = made.ID
	j.made.identifiers++
	return nil
}

// switchOn gives an identifier that this run has made the capabilities of the plan.
func (j *job) switchOn(ctx context.Context, s *state) error {
	var has []string
	read := func() (bool, error) {
		there, now, err := j.readIdentifier(ctx, s.Identifier)
		has = now
		return there != nil, err
	}
	if err := j.until(ctx, s.Identifier, read); err != nil {
		return err
	}
	for _, c := range s.Capabilities {
		if slices.Contains(has, c) {
			continue // Apple has done it already
		}
		_, err := j.create(ctx, "/v1/bundleIdCapabilities",
			document("bundleIdCapabilities", object{"capabilityType": c}, object{"bundleId": object{"data": ref("bundleIds", s.id)}}),
			func() (*resource, error) {
				if _, err := read(); err != nil || !slices.Contains(has, c) {
					return nil, err
				}
				return &resource{}, nil
			})
		if err != nil {
			return fmt.Errorf("%s: %w", c, err)
		}
		j.made.capabilities++
	}
	err := j.until(ctx, s.Identifier, func() (bool, error) {
		there, err := read()
		return there && s.differs(has) == nil, err
	})
	if differs := s.differs(has); err != nil && differs != nil {
		return differs // it says more
	}
	return err
}

func (j *job) makeProfile(ctx context.Context, s *state) error {
	name := s.Profile
	for n := 2; j.names[name]; n++ { // the old one stays as it is
		if n > 99 {
			return fmt.Errorf("%s: too many profiles have the name of the plan", s.Identifier)
		}
		name = fmt.Sprintf("%s %d", s.Profile, n)
	}
	j.names[name] = true
	refs := func(kind string, ids ...string) object {
		data := []object{}
		for _, id := range ids {
			data = append(data, ref(kind, id))
		}
		return object{"data": data}
	}
	made, err := j.create(ctx, "/v1/profiles",
		document("profiles", object{"name": name, "profileType": adHoc}, object{
			"bundleId":     object{"data": ref("bundleIds", s.id)},
			"certificates": refs("certificates", j.certificate),
			"devices":      refs("devices", j.devices...),
		}),
		func() (*resource, error) {
			all, err := j.readProfiles(ctx, "")
			if err != nil {
				return nil, err
			}
			id, err := j.fitting(s, all)
			if id == "" {
				return nil, err
			}
			return &resource{ID: id}, nil
		})
	if err != nil {
		return fmt.Errorf("%s, its profile: %w", s.Identifier, err)
	}
	s.profile = made.ID
	j.made.profiles++
	return nil
}

type object = map[string]any

func ref(kind, id string) object { return object{"type": kind, "id": id} }

func document(kind string, attributes, relationships object) object {
	data := object{"type": kind, "attributes": attributes}
	if relationships != nil {
		data["relationships"] = relationships
	}
	return object{"data": data}
}

func yes(is bool) string {
	if is {
		return "yes"
	}
	return "no"
}

// writePrivate puts a file into dir that only its owner can read, whole or not at all.
func writePrivate(dir, name string, content []byte) error {
	failed := func() error { return fmt.Errorf("%s could not be written to the folder of --out", name) }
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return failed()
	}
	f, err := os.CreateTemp(dir, ".new-*") // mode 600
	if err != nil {
		return failed()
	}
	_, err = f.Write(content)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), filepath.Join(dir, name))
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return failed()
	}
	return nil
}
