package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// byApple are the capabilities that Apple switches on for every identifier, without anybody's order.
var byApple = []string{"GAME_CENTER", "IN_APP_PURCHASE"}

// switches are the capabilities of which being switched on is all. The other ones of Apple want a setting or a choice too,
// which a person makes on Apple's website.
var switches = []string{"ACCESS_WIFI_INFORMATION", "ASSOCIATED_DOMAINS", "AUTOFILL_CREDENTIAL_PROVIDER", "CLASSKIT",
	"COREMEDIA_HLS_LOW_LATENCY", "HEALTHKIT", "HOMEKIT", "HOT_SPOT", "INTER_APP_AUDIO", "MAPS", "MULTIPATH",
	"NETWORK_CUSTOM_PROTOCOL", "NETWORK_EXTENSIONS", "NFC_TAG_READING", "PERSONAL_VPN", "PUSH_NOTIFICATIONS", "SIRIKIT",
	"SYSTEM_EXTENSION_INSTALL", "USER_MANAGEMENT", "WALLET", "WIRELESS_ACCESSORY_CONFIGURATION"}

var (
	identifierForm = regexp.MustCompile(`^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)
	nameForm       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ]{0,49}$`) // Apple refuses names with some signs. These are safe.
)

// checkNew finds what Apple would refuse only when one part of the plan is made already.
func (p *plan) checkNew() (wrong []error) {
	seen, named := map[string]bool{}, false
	for _, t := range p.Targets {
		if t.Name == "" {
			continue
		}
		named = true
		if !identifierForm.MatchString(t.Identifier) || seen[strings.ToLower(t.Identifier)] {
			wrong = append(wrong, fmt.Errorf("the identifier %q is none, or stands twice in the plan", t.Identifier))
		}
		seen[strings.ToLower(t.Identifier)] = true
		if !nameForm.MatchString(t.Name) {
			wrong = append(wrong, fmt.Errorf("the name %q for %s has to be letters, digits and spaces, at most 50", t.Name, t.Identifier))
		}
		if t.Capabilities == nil {
			wrong = append(wrong, fmt.Errorf("the plan does not say the capabilities of %s: [] is for none", t.Identifier))
		}
		for _, c := range t.Capabilities {
			if !slices.Contains(switches, c) {
				wrong = append(wrong, fmt.Errorf("%s for %s is no capability that this program can switch on", c, t.Identifier))
			}
		}
	}
	if !named {
		wrong = append(wrong, errors.New("no target of the plan has a name, so there is no identifier to make"))
	}
	return wrong
}

// state is a target and what Apple has of it.
type state struct {
	target
	id                        string // "" while the identifier is not there
	spelled, called, platform string
	has                       []string // the capabilities that are on
}

// identifier reads what Apple has of a target.
func (j *job) identifier(ctx context.Context, t target) (*state, error) {
	all, err := j.list(ctx, "/v1/bundleIds", url.Values{"filter[identifier]": {t.Identifier}, "fields[bundleIds]": {"identifier,name,platform"}})
	if err != nil {
		return nil, err
	}
	s := &state{target: t}
	for _, b := range all {
		var f struct{ Identifier, Name, Platform string }
		if err := b.read(&f); err != nil {
			return nil, err
		}
		if !strings.EqualFold(f.Identifier, t.Identifier) { // the filter also finds longer ones
			continue
		}
		if s.id != "" {
			return nil, fmt.Errorf("%s is there twice, so this program cannot decide", t.Identifier)
		}
		s.id, s.spelled, s.called, s.platform = b.ID, f.Identifier, f.Name, f.Platform
	}
	if s.id != "" {
		s.has, err = j.capabilities(ctx, s.id)
	}
	return s, err
}

// capabilities reads what is switched on for an identifier. Apple refuses a limit for this list (400), and gives all of it.
func (j *job) capabilities(ctx context.Context, id string) (has []string, err error) {
	all, err := j.whole(ctx, "/v1/bundleIds/"+id+"/bundleIdCapabilities", nil)
	if err != nil {
		return nil, err
	}
	for _, t := range all {
		var f struct{ CapabilityType string }
		if err := t.read(&f); err != nil {
			return nil, err
		}
		has = append(has, f.CapabilityType)
	}
	slices.Sort(has)
	return has, nil
}

// differs says that the identifier is there and is not the one of the plan. Apple shows UNIVERSAL also where IOS was ordered.
func (s *state) differs() error {
	if s.id == "" || s.spelled == s.Identifier && s.called == s.Name && (s.platform == "IOS" || s.platform == "UNIVERSAL") {
		return nil
	}
	return fmt.Errorf("%s is there already as something else: %s with the name %q for %s, and the plan says %q for IOS. It is left as it is",
		s.Identifier, s.spelled, s.called, s.platform, s.Name)
}

func missing(want, has []string) []string {
	return slices.DeleteFunc(slices.Clone(want), func(c string) bool { return slices.Contains(has, c) })
}

// tell says what is switched on, and by whom.
func (j *job) tell(s *state) {
	for _, c := range s.has {
		switch {
		case slices.Contains(s.Capabilities, c):
			j.say("  %s is on, as in the plan", c)
		case slices.Contains(byApple, c):
			j.say("  %s is on and not in the plan. That is normal: Apple does it for every identifier", c)
		default:
			j.say("  %s is on and not in the plan, by somebody's order. It is left as it is", c)
		}
	}
	for _, c := range missing(s.Capabilities, s.has) {
		j.say("  %s is not on, and it is in the plan", c)
	}
}

// identifiers makes those of the plan that are not there, with their capabilities. It reads everything first, and makes
// nothing at all when something there is not as the plan says.
func (j *job) identifiers(ctx context.Context) error {
	var all []*state
	var wrong []error
	for _, t := range j.plan.Targets {
		if t.Name == "" {
			j.say("%s: the plan has no name for it, so it is left as it is", t.Identifier)
			continue
		}
		s, err := j.identifier(ctx, t)
		if err != nil {
			return fmt.Errorf("nothing was made: %w", err)
		}
		if err := s.differs(); err != nil {
			wrong = append(wrong, err)
		} else if err := j.harms(ctx, s); err != nil {
			wrong = append(wrong, err)
		}
		all = append(all, s)
	}
	if len(wrong) > 0 {
		return fmt.Errorf("nothing was made: %w", errors.Join(wrong...))
	}
	for i, s := range all {
		if err := j.complete(ctx, s); err != nil {
			for _, later := range all[i+1:] {
				j.say("%s: not begun", later.Identifier)
			}
			return err
		}
	}
	return nil
}

// harms says that a missing capability would change something that is in use: an app with an entry of its own, or a profile,
// which Apple makes invalid with a new capability.
func (j *job) harms(ctx context.Context, s *state) error {
	lacks := missing(s.Capabilities, s.has)
	if s.id == "" || len(lacks) == 0 {
		return nil
	}
	entries, err := j.matching(ctx, "/v1/apps", "bundleId", "bundleId", s.Identifier)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("%s lacks %s and has an entry in App Store Connect, so it is in use. A person has to do it, on Apple's website",
			s.Identifier, strings.Join(lacks, " "))
	}
	all, err := j.whole(ctx, "/v1/bundleIds/"+s.id+"/profiles", url.Values{"fields[profiles]": {"profileState"}})
	if err != nil {
		return err
	}
	for _, p := range all {
		var f struct{ ProfileState string }
		if err := p.read(&f); err != nil {
			return err
		}
		if f.ProfileState != "INVALID" {
			return fmt.Errorf("%s lacks %s and has a profile, which Apple makes invalid when that is switched on. A person has to do it, on Apple's website",
				s.Identifier, strings.Join(lacks, " "))
		}
	}
	return nil
}

// complete makes what is missing of one identifier, and says each thing that it has made.
func (j *job) complete(ctx context.Context, s *state) error {
	if s.id != "" {
		j.say("%s: there already, with the name %q", s.Identifier, s.called)
	} else {
		made, err := j.send(ctx, http.MethodPost, "/v1/bundleIds", map[string]any{"type": "bundleIds",
			"attributes": map[string]string{"identifier": s.Identifier, "name": s.Name, "platform": "IOS"}})
		if err != nil {
			return fmt.Errorf("%s: %w", s.Identifier, taken(err))
		}
		s.id = made.ID
		j.say("%s: made now, with the name %q", s.Identifier, s.Name)
		if err := j.shows(ctx, s, nil); err != nil {
			return err
		}
	}
	lacks := missing(s.Capabilities, s.has)
	for i, c := range lacks {
		if _, err := j.send(ctx, http.MethodPost, "/v1/bundleIdCapabilities", map[string]any{"type": "bundleIdCapabilities",
			"attributes":    map[string]string{"capabilityType": c},
			"relationships": map[string]any{"bundleId": map[string]any{"data": link{"bundleIds", s.id}}}}); err != nil {
			return fmt.Errorf("%s is there, but without %s: %w", s.Identifier, strings.Join(lacks[i:], " "), taken(err))
		}
		j.say("  %s: switched on now", c)
	}
	if len(lacks) > 0 {
		if err := j.shows(ctx, s, s.Capabilities); err != nil {
			return err
		}
	}
	j.tell(s)
	return nil
}

// taken adds to the error of an order whether Apple has done it.
func taken(err error) error {
	if no := (*refused)(nil); errors.As(err, &no) && no.status < 500 {
		return fmt.Errorf("%w. Apple has not done it", err)
	}
	return fmt.Errorf("%w. Nobody knows whether Apple has done it. Start the step again: it takes what is there", err)
}

// shows waits until Apple shows the identifier with these capabilities: its lists show what was made only after a while.
func (j *job) shows(ctx context.Context, s *state, want []string) error {
	for range 20 {
		has, err := j.capabilities(ctx, s.id)
		if no := (*refused)(nil); err != nil && (!errors.As(err, &no) || no.status != http.StatusNotFound) {
			return fmt.Errorf("%s is there, and what is switched on was not read: %w. Start the step again: it takes what is there", s.Identifier, err)
		}
		if s.has = has; err == nil && len(missing(want, has)) == 0 {
			return nil
		}
		if err := j.pause(ctx, lookAgain); err != nil {
			return fmt.Errorf("%s is there, and the run was cut before Apple showed it as ordered: %w", s.Identifier, err)
		}
	}
	return fmt.Errorf("%s is there, and Apple does not show it as ordered yet. Start the step again: it takes what is there", s.Identifier)
}
