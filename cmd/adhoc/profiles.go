package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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

	onlyLook bool

	certificate string   // Apple's ids
	devices     []string // sorted
	apps        []*state
	names       map[string]bool // of all profiles of the team

	made    []order // Apple's answer says so
	unknown []order // sent, and nobody knows whether they have worked
}

// order is something to be made at Apple. All of it is from the plan, so it may be told.
type order struct{ kind, name, identifier string }

const (
	anIdentifier = "identifier"
	aCapability  = "capability"
	aProfile     = "profile"
)

func (o order) String() string {
	if o.kind == anIdentifier {
		return fmt.Sprintf("identifier %s with the name %q", o.identifier, o.name)
	}
	return fmt.Sprintf("%s %q for %s", o.kind, o.name, o.identifier)
}

// state is an app of the plan and what of it is at Apple already.
type state struct {
	app
	id      string // "" while the identifier is not there
	called  string // its name at Apple
	profile string // the id of a profile that fits
	content []byte // of it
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
	if *out != "" {
		if err := checkOut(*out); err != nil {
			return wrongCall{err}
		}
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
	var notes strings.Builder // what is not for the log
	j := &job{plan: plan, out: *out, say: p.say, names: map[string]bool{}, onlyLook: !*makeThem}
	j.client = newClient(p, key, *makeThem, func(text string) { notes.WriteString(text + "\n\n") })
	err = j.run(ctx, *makeThem)
	return p.keep(*out, notes.String(), err)
}

// keep writes down what is not for the log, and returns err with what goes wrong here.
func (p *program) keep(out, notes string, err error) error {
	switch {
	case notes == "":
	case out == "":
		p.say("there is more to read; with --out DIR it is kept in a file")
	default:
		if noteErr := writePrivate(out, "apple-says.txt", []byte(notes)); noteErr != nil {
			return errors.Join(err, noteErr)
		}
		p.say("there is more to read, in apple-says.txt in the folder of --out")
	}
	return err
}

func (j *job) run(ctx context.Context, makeThem bool) error {
	if makeThem {
		j.say("dry run: no")
	} else {
		j.say("dry run: yes, nothing is made at Apple")
	}
	err := j.look(ctx)
	if j.took || j.plain {
		j.say("Apple takes a token that can only read: %s", yes(j.took))
	}
	if err != nil {
		return fmt.Errorf("nothing was made at Apple:\n%w", err)
	}
	there := j.there()
	if !makeThem {
		j.say("Whether another team has an identifier, Apple says only when it is made.")
		j.numbers(there)
		return nil
	}
	written := 0
	for _, s := range j.apps { // one after the other: what is wrong with one is not repeated with the next
		if err = j.finish(ctx, s); err != nil {
			break
		}
		written++
	}
	account := j.tell()
	j.say("profiles written: %d of %d", written, len(j.apps))
	for i, s := range j.apps {
		switch {
		case i < written:
			j.tellFinished(s)
		case i > written:
			j.say("  %s: not begun", s.Identifier)
		}
	}
	j.numbers(there)
	if err != nil { // the terminal may be closed, and then nobody has seen it
		j.note("This run stopped halfway.\n" + account + err.Error())
	}
	return err
}

// there counts what of the plan is at Apple before anything is made.
func (j *job) there() map[string]int {
	count := map[string]int{}
	for _, s := range j.apps {
		if s.id != "" {
			count[anIdentifier]++
			count[aCapability] += len(s.Capabilities)
		}
		if s.profile != "" {
			count[aProfile]++
		}
	}
	return count
}

// numbers is all that scripts/adhoc-profiles.sh lets into a log that everybody can read. It
// looks for these three lines letter by letter.
func (j *job) numbers(there map[string]int) {
	count := func(all []order, kind string) int {
		return len(slices.DeleteFunc(slices.Clone(all), func(o order) bool { return o.kind != kind }))
	}
	for _, k := range []struct{ kind, many string }{{anIdentifier, "identifiers"}, {aCapability, "capabilities"}, {aProfile, "profiles"}} {
		j.say("%s: %d made, %d there already, %d unknown", k.many, count(j.made, k.kind), there[k.kind], count(j.unknown, k.kind))
	}
}

// tell says by name what this run has made at Apple, and what it may have made. It returns the
// same as text.
func (j *job) tell() string {
	var account strings.Builder
	say := func(format string, args ...any) {
		j.say(format, args...)
		_, _ = fmt.Fprintf(&account, format+"\n", args...)
	}
	count := map[string]int{}
	for _, o := range j.made {
		count[o.kind]++
	}
	certainly := ""
	if len(j.unknown) > 0 {
		certainly = "certainly "
	}
	say("%smade: %d identifiers, %d capabilities, %d profiles", certainly, count[anIdentifier], count[aCapability], count[aProfile])
	for _, o := range j.made {
		say("  %s", o)
	}
	if len(j.unknown) > 0 {
		say("unknown: these may have been made")
	}
	for _, o := range j.unknown {
		say("  %s", o)
	}
	return account.String()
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
	all, err := j.list(ctx, "/v1/certificates", url.Values{
		"fields[certificates]": {"certificateType,serialNumber,expirationDate"},
	})
	if err != nil {
		return nil, err
	}
	if j.onlyLook { // whoever plans the next one has to know whether a place is free
		j.note(byKind(all))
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

// byKind counts certificates, with what each is for and its last day. Nothing in it says which.
func byKind(all []resource) string {
	var lines []string
	for _, c := range all {
		lines = append(lines, fmt.Sprintf("\n  %.40q until %s", c.Attributes.CertificateType, c.Attributes.ExpirationDate.UTC().Format(time.DateOnly)))
	}
	slices.Sort(lines)
	return fmt.Sprintf("Certificates of the team: %d", len(all)) + strings.Join(lines, "")
}

// lookAtDevices takes the iPhones that the plan names, and no other one.
func (j *job) lookAtDevices(ctx context.Context) (wrong []error, err error) {
	all, err := j.client.devices(ctx)
	if err != nil {
		return nil, err
	}
	bad := func(i int, text string) { wrong = append(wrong, fmt.Errorf("devices[%d] of the plan %s", i, text)) }
	for i, want := range j.plan.Devices {
		named := func(d resource) bool { return d.Attributes.Name == want }
		at := slices.IndexFunc(all, named)
		switch {
		case at < 0:
			bad(i, "is not the name of an iPhone that is registered at Apple, and this program registers none. The names have to be the same letter by letter: adhoc iphones writes them down")
		case slices.ContainsFunc(all[at+1:], named):
			bad(i, "is the name of more than one device. Give one of them another name on Apple's website (Devices)")
		case all[at].Attributes.DeviceClass != "IPHONE":
			bad(i, "is no iPhone")
		case all[at].Attributes.Status != "ENABLED":
			bad(i, "is switched off at Apple")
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
		s.id, s.called = there.ID, there.Attributes.Name
		if p := there.Attributes.Platform; p != "IOS" && p != "UNIVERSAL" {
			wrong = append(wrong, fmt.Errorf("%s is there, but not for iPhones", a.Identifier))
		}
		if err := a.differs(has); err != nil {
			wrong = append(wrong, fmt.Errorf("%w. It has the name of the plan: %s. This program does not change it: ask who uses it, then change it by hand or change the plan",
				err, yes(there.Attributes.Name == a.Name)))
		}
	}
	for _, s := range j.apps {
		if s.id != "" {
			continue
		}
		other, err := j.spelledLike(ctx, s.Identifier)
		if err != nil {
			return nil, err
		}
		if other != "" {
			wrong = append(wrong, fmt.Errorf("%s: your own team has %s already. Whether Apple takes both, nobody knows: use that one or another one", s.Identifier, other))
		}
	}
	return wrong, nil
}

// spelledLike returns the identifier of the team that is this one but for capital letters, or "".
func (j *job) spelledLike(ctx context.Context, identifier string) (string, error) {
	all, err := j.list(ctx, "/v1/bundleIds", url.Values{"fields[bundleIds]": {"identifier"}})
	if err != nil {
		return "", err
	}
	for _, r := range all {
		if strings.EqualFold(r.Attributes.Identifier, identifier) {
			return r.Attributes.Identifier, nil
		}
	}
	return "", nil
}

// compare returns what of the plan is not switched on, and what is switched on beside the plan.
func (a app) compare(has []string) (missing, more []string) {
	missing = slices.DeleteFunc(slices.Clone(a.Capabilities), func(c string) bool { return slices.Contains(has, c) })
	more = slices.DeleteFunc(slices.Clone(has), func(c string) bool {
		return slices.Contains(a.Capabilities, c) || slices.Contains(byApple, c)
	})
	return missing, more
}

// differs says how the capabilities that an identifier has are not those of the plan.
func (a app) differs(has []string) error {
	missing, more := a.compare(has)
	if len(missing)+len(more) == 0 {
		return nil
	}
	return fmt.Errorf("%s is there with other capabilities than in the plan. Missing: %s. More: %s", a.Identifier, orNone(missing), orNone(more))
}

func orNone(c []string) string {
	if len(c) == 0 {
		return "none"
	}
	return strings.Join(c, " ")
}

// readIdentifier returns nil if the team does not have it, and what is switched on for it.
func (j *job) readIdentifier(ctx context.Context, identifier string) (*resource, []string, error) {
	found, err := j.list(ctx, "/v1/bundleIds", url.Values{
		"filter[identifier]": {identifier},
		"fields[bundleIds]":  {"identifier,name,platform"},
	})
	if err != nil {
		return nil, nil, err
	}
	// Apple does not say what the filter finds; it may be org.example.app.widget as well.
	found = slices.DeleteFunc(found, func(r resource) bool { return r.Attributes.Identifier != identifier })
	if len(found) == 0 {
		return nil, nil, nil
	}
	if len(found) > 1 {
		j.saw(identifier, found)
		return nil, nil, fmt.Errorf("%s: Apple shows it %d times, so this program cannot decide", identifier, len(found))
	}
	all, err := j.list(ctx, "/v1/bundleIds/"+found[0].ID+"/bundleIdCapabilities", nil)
	if err != nil {
		return nil, nil, fmt.Errorf("%s, its capabilities: %w", identifier, err)
	}
	var has []string
	for _, r := range all {
		if c := r.Attributes.CapabilityType; harmless.MatchString(c) {
			has = append(has, c)
		}
	}
	if len(has) < len(all) {
		j.saw("The capabilities of "+identifier, all)
		return nil, nil, fmt.Errorf("%s: %d of its %d capabilities have no name that this program can read, so it cannot decide", identifier, len(all)-len(has), len(all))
	}
	slices.Sort(has)
	return &found[0], slices.Compact(has), nil
}

func (j *job) lookAtProfiles(ctx context.Context) error {
	all, err := j.readProfiles(ctx, "")
	if err != nil {
		return err
	}
	for _, p := range all {
		j.names[p.Attributes.Name] = true
	}
	if err = j.tryProfile(ctx, all); err != nil {
		return err
	}
	for _, s := range j.apps {
		if s.id != "" {
			if err = j.takeFitting(ctx, s, all); err != nil {
				return err
			}
		}
		j.say("%s", s.Identifier)
		j.say("  identifier is there with the right capabilities: %s", yes(s.id != ""))
		if s.id == "" {
			j.say("  capabilities to switch on: %d", len(s.Capabilities))
		} else {
			j.say("  it has the name of the plan: %s", yes(s.called == s.Name))
			if s.called != s.Name {
				j.note(fmt.Sprintf("The identifier %s has the name %q at Apple, not %q as in the plan. If it is not yours, ask before you make a profile for it.", s.Identifier, s.called, s.Name))
			}
		}
		j.say("  a profile that fits is there: %s", yes(s.profile != ""))
		if s.profile == "" {
			j.say("  the name of the plan is free for a new one: %s", yes(!j.names[s.Profile]))
		}
	}
	return nil
}

// tryProfile reads one profile of the team as the new ones will be read. If Apple's answers are not
// what this program thinks, that shows here and not only when something was made.
func (j *job) tryProfile(ctx context.Context, all []resource) error {
	var p *resource // an ad hoc one if there is one
	for i := range all {
		a := all[i].Attributes
		if a.ProfileState == "ACTIVE" && (p == nil || a.ProfileType == adHoc && p.Attributes.ProfileType != adHoc) {
			p = &all[i]
		}
	}
	if p == nil {
		j.say("a profile that is there can be read: none is active, so nobody knows yet")
		return nil
	}
	if _, err := p.bundle(); err != nil {
		return err
	}
	certificates, err := j.of(ctx, p, "certificates")
	if err != nil {
		return err
	}
	devices, err := j.of(ctx, p, "devices")
	if err != nil {
		return err
	}
	j.say("a profile that is there can be read: yes, certificates in it: %d, devices: %d", len(certificates), len(devices))
	return nil
}

// bundle returns the id of the identifier that a profile is for.
func (r *resource) bundle() (string, error) {
	if id := r.Relationships.BundleID.Data.ID; id != "" {
		return id, nil
	}
	return "", errors.New("one of the profiles comes without its bundleId, so this program cannot decide")
}

// of returns the ids of the certificates or devices of a profile, in order.
func (j *job) of(ctx context.Context, p *resource, kind string) ([]string, error) {
	all, err := j.list(ctx, "/v1/profiles/"+p.ID+"/"+kind, url.Values{
		"fields[" + kind + "]": {map[string]string{"certificates": "certificateType", "devices": "status"}[kind]}, // or the numbers of the devices come along
	})
	if err != nil {
		return nil, fmt.Errorf("the %s of a profile: %w", kind, err)
	}
	var ids []string
	for _, r := range all {
		ids = append(ids, r.ID)
	}
	slices.Sort(ids)
	return ids, nil
}

// readProfiles returns all profiles of the team, or with an id that one with its content.
func (j *job) readProfiles(ctx context.Context, id string) ([]resource, error) {
	fields := "name,profileType,profileState,expirationDate,bundleId"
	query := url.Values{"include": {"bundleId"}, "fields[bundleIds]": {"identifier"}}
	if id != "" {
		fields += ",profileContent"
		query.Set("filter[id]", id)
	}
	query.Set("fields[profiles]", fields)
	return j.list(ctx, "/v1/profiles", query)
}

// takeFitting looks for a profile for s that is there. The one with the name of the plan is
// taken first, then the one that lasts longest.
func (j *job) takeFitting(ctx context.Context, s *state, all []resource) error {
	var good []resource
	for i := range all {
		fits, err := j.fits(ctx, s, &all[i])
		if err != nil {
			return err
		}
		if fits {
			good = append(good, all[i])
		}
	}
	slices.SortStableFunc(good, func(a, b resource) int {
		if of := a.Attributes.Name == s.Profile; of != (b.Attributes.Name == s.Profile) {
			if of {
				return -1
			}
			return 1
		}
		return b.Attributes.ExpirationDate.Compare(a.Attributes.ExpirationDate.Time)
	})
	var useless error // one of ours with something wrong in it
	for _, p := range good {
		content, err := j.read(ctx, s, p.ID)
		if err != nil {
			return err
		}
		wrong, early := j.wrongIn(s, content)
		name := p.Attributes.Name
		switch {
		case wrong == "":
			s.profile, s.content = p.ID, content
			return nil
		case s.isNameOfPlan(name):
			useless = notUsable(s, name, wrong, early) // a new one each time would never end
		}
		j.note(fmt.Sprintf("The profile %q (Apple's id: %s) for %s would fit, but %s. It is not used, and it does no harm.", name, p.ID, s.Identifier, wrong))
	}
	return useless
}

// isNameOfPlan is true for the name of the plan, also with the number that makeProfile adds.
func (a app) isNameOfPlan(name string) bool {
	number, longer := strings.CutPrefix(name, a.Profile+" ")
	_, err := strconv.Atoi(number)
	return name == a.Profile || longer && err == nil
}

// read returns the content of a profile that fits s.
func (j *job) read(ctx context.Context, s *state, id string) ([]byte, error) {
	var content []byte
	err := j.until(ctx, s.Identifier+", its profile", func() (bool, error) {
		found, err := j.readProfiles(ctx, id)
		if err != nil || len(found) != 1 {
			return false, err
		}
		content = found[0].Attributes.ProfileContent
		return j.fits(ctx, s, &found[0])
	})
	if err == nil && len(content) == 0 {
		err = fmt.Errorf("%s: Apple gives the profile without its content", s.Identifier)
	}
	return content, err
}

// fits reports whether p is a valid ad hoc profile for s with exactly the certificate and the
// devices of the plan.
func (j *job) fits(ctx context.Context, s *state, p *resource) (bool, error) {
	a := p.Attributes
	if a.ProfileType != adHoc || a.ProfileState != "ACTIVE" || !a.ExpirationDate.After(j.now()) {
		return false, nil
	}
	if bundle, err := p.bundle(); err != nil || bundle != s.id {
		return false, err
	}
	if certificates, err := j.of(ctx, p, "certificates"); err != nil || !slices.Equal(certificates, []string{j.certificate}) {
		return false, err
	}
	devices, err := j.of(ctx, p, "devices")
	return err == nil && slices.Equal(devices, j.devices), err
}

// finish makes what is missing of s and writes the profile down.
func (j *job) finish(ctx context.Context, s *state) error {
	if s.id == "" {
		if err := j.makeIdentifier(ctx, s); err != nil {
			return err
		}
		if err := j.switchOn(ctx, s); err != nil {
			return fmt.Errorf("this run has made %s, but not all of its capabilities: %w.\n"+
				"The next run will not change it: it cannot know that it is ours. Look at it on Apple's website (Identifiers) and switch on by hand what is missing of %s, then run this again",
				s.Identifier, err, orNone(s.Capabilities))
		}
		if len(s.Capabilities) > 0 {
			if err := j.sleep(ctx, settle); err != nil {
				return fmt.Errorf("%s has no profile yet: %w. Run this again", s.Identifier, err)
			}
		}
	}
	if s.profile == "" {
		if err := j.makeProfile(ctx, s); err != nil {
			return err
		}
	}
	return writePrivate(j.out, s.Identifier+".mobileprovision", s.content)
}

// send sends an order and keeps account of it.
func (j *job) send(ctx context.Context, o order, path string, body object, look func() (bool, error)) (*resource, error) {
	made, err := j.create(ctx, path, body, look)
	var open unsure
	switch {
	case err == nil:
		j.made = append(j.made, o)
	case errors.As(err, &open) && open.maybe:
		j.unknown = append(j.unknown, o)
	}
	return made, err
}

func (j *job) makeIdentifier(ctx context.Context, s *state) error {
	var there *resource
	var has []string
	var failed error
	look := func() (bool, error) {
		there, has, failed = j.readIdentifier(ctx, s.Identifier)
		return there != nil, failed
	}
	made, err := j.send(ctx, order{anIdentifier, s.Name, s.Identifier}, "/v1/bundleIds",
		document("bundleIds", object{"identifier": s.Identifier, "name": s.Name, "platform": "IOS"}, nil), look)
	if err == nil {
		s.id = made.ID
		return nil
	}
	var open unsure
	if errors.As(err, &open) {
		if there == nil && failed == nil {
			_, _ = look()
		}
		return fmt.Errorf("%s: %w.\n%s", s.Identifier, err, j.whose(s, there, has, open.maybe))
	}
	if isConflict(err) && strings.Contains(err.Error(), "/attributes/name") {
		return fmt.Errorf("%s: %w. Apple does not take the name in the plan", s.Identifier, err)
	}
	if isConflict(err) {
		if own, failed := j.spelledLike(ctx, s.Identifier); failed == nil && own != "" {
			return fmt.Errorf("%s: %w", s.Identifier, unsure{fmt.Errorf("%w. Your own team has %s since a moment ago: somebody else has made it, or another run of this program. This run has changed nothing on it. Run this again when the other one is through", err, own), false})
		}
		return fmt.Errorf("%s: %w. The identifier is not free: another team has it, or somebody of your own team has made it a moment ago. Look on Apple's website (Identifiers) before you take another one", s.Identifier, err)
	}
	return fmt.Errorf("%s: %w", s.Identifier, err)
}

// whose says what a person has to look at when an identifier may be of this run or of somebody
// else. There is nil if it was not seen.
func (j *job) whose(s *state, there *resource, has []string, maybe bool) string {
	missing, more := s.compare(has)
	then := "run this again"
	if len(missing) > 0 {
		then = "switch on " + strings.Join(missing, " ") + " there by hand, then run this again"
	}
	if there == nil {
		return fmt.Sprintf("It was not seen at Apple up to now. In some minutes look on Apple's website (Identifiers) for %s with the name %q. If it is not there, run this again. "+
			"If it is there and nobody else of your team has made it, it is yours: %s", s.Identifier, s.Name, then)
	}
	j.note(fmt.Sprintf("The identifier %s that is there now has the name %q and Apple's id %s.", s.Identifier, there.Attributes.Name, there.ID))
	who := "This run has not made it: Apple has refused its order"
	if maybe {
		who = "Nobody can say whether this run has made it or somebody else of your team"
	}
	return fmt.Sprintf("%s is there now. %s. This run has changed nothing on it. It has the name of the plan: %s. Switched on beside the plan: %s.\n"+
		"Look at it on Apple's website (Identifiers). If somebody else has made it, it is theirs: ask them, or take another one. If nobody else has, it is yours: %s",
		s.Identifier, who, yes(there.Attributes.Name == s.Name), orNone(more), then)
}

// switchOn gives an identifier that this run has made the capabilities of the plan.
func (j *job) switchOn(ctx context.Context, s *state) error {
	var has []string
	read := func() (bool, error) {
		there, now, err := j.readIdentifier(ctx, s.Identifier)
		has = now
		if there != nil && there.ID != s.id {
			return false, unsure{errors.New("at Apple there is another entry for it than the one of this run"), false}
		}
		return there != nil, err
	}
	if err := j.until(ctx, s.Identifier, read); err != nil {
		return err
	}
	if _, more := s.compare(has); len(more) > 0 {
		return fmt.Errorf("it has %s, which nobody has ordered", strings.Join(more, " "))
	}
	for _, c := range s.Capabilities {
		if slices.Contains(has, c) {
			continue // Apple has done it already
		}
		isOn := func() (bool, error) {
			_, err := read()
			return err == nil && slices.Contains(has, c), err
		}
		o := order{aCapability, c, s.Identifier}
		_, err := j.send(ctx, o, "/v1/bundleIdCapabilities",
			document("bundleIdCapabilities", object{"capabilityType": c}, object{"bundleId": object{"data": ref("bundleIds", s.id)}}), isOn)
		var open unsure
		if errors.As(err, &open) && !errors.As(err, &odd{}) && j.until(ctx, s.Identifier, isOn) == nil {
			// An answer was lost. The identifier is ours by Apple's own, so it is enough that this is on.
			j.unknown = slices.DeleteFunc(j.unknown, func(u order) bool { return u == o })
			j.made, err = append(j.made, o), nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", c, err)
		}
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
	isThere := func() (bool, error) {
		all, err := j.readProfiles(ctx, "")
		return slices.ContainsFunc(all, func(p resource) bool { return p.Attributes.Name == name }), err
	}
	made, err := j.send(ctx, order{aProfile, name, s.Identifier}, "/v1/profiles",
		document("profiles", object{"name": name, "profileType": adHoc}, object{
			"bundleId":     object{"data": ref("bundleIds", s.id)},
			"certificates": refs("certificates", j.certificate),
			"devices":      refs("devices", j.devices...),
		}), isThere)
	var open unsure
	switch {
	case errors.As(err, &open):
		seen := "One of that name was not seen at Apple up to now"
		if there, failed := isThere(); failed == nil && there {
			seen = "One of that name is there now, and nobody can say whether this run has made it or somebody else of your team"
			if !open.maybe {
				seen = "One of that name is there now, and this run has not made it: Apple has refused its order"
			}
		}
		return fmt.Errorf("%s, its profile %q: %w.\n%s.\n"+
			"Look on Apple's website (Profiles) for that name with the App ID %s, then run this again in some minutes: it uses a profile that fits, whoever has made it, and makes one if there is none. Nothing has to be deleted",
			s.Identifier, name, err, seen, s.Identifier)
	case isConflict(err):
		return fmt.Errorf("%s, its profile %q: %w. Perhaps somebody has made one of that name a moment ago. Run this again: it then takes a name that is free", s.Identifier, name, err)
	case err != nil:
		return fmt.Errorf("%s, its profile %q: %w", s.Identifier, name, err)
	}
	s.profile = made.ID
	content, err := j.read(ctx, s, made.ID)
	if err != nil {
		return fmt.Errorf("the profile %q for %s is made, but was not written down: %w. Run this again: it is used then", name, s.Identifier, err)
	}
	if wrong, early := j.wrongIn(s, content); wrong != "" {
		return notUsable(s, name, wrong, early)
	}
	s.content = content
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
