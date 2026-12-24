package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"
)

// finished is what a profile says of itself. It stands as text inside of Apple's signature.
type finished struct {
	rights map[string]value
	phones int
	ends   time.Time
}

func readFinished(content []byte) (*finished, error) {
	none := errors.New("is in a form that this program cannot read")
	from, to := bytes.Index(content, []byte("<plist")), bytes.Index(content, []byte("</plist>"))
	if from < 0 || to < from {
		return nil, none
	}
	parts, err := topOfList(content[from : to+len("</plist>")])
	if err != nil {
		return nil, none
	}
	f := &finished{}
	if f.rights, err = readEntitlements([]byte("<plist>" + parts["Entitlements"] + "</plist>")); err != nil {
		return nil, none
	}
	const devices = "ProvisionedDevices"
	list, err := readEntitlements([]byte("<plist><dict><key>" + devices + "</key>" + parts[devices] + "</dict></plist>"))
	if err != nil || list[devices].kind != "array" || list[devices].other {
		return nil, none
	}
	f.phones = len(list[devices].texts)
	date, _ := strings.CutPrefix(parts["ExpirationDate"], "<date>")
	date, _ = strings.CutSuffix(date, "</date>")
	if f.ends, err = time.Parse(time.RFC3339, date); err != nil {
		return nil, none
	}
	return f, nil
}

// topOfList cuts a property list into its entries, each as it is written.
func topOfList(list []byte) (map[string]string, error) {
	parts, open := map[string]string{}, []string{}
	key, text, start := "", "", int64(0)
	for d := xml.NewDecoder(bytes.NewReader(list)); ; {
		before := d.InputOffset()
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			return parts, nil
		}
		if err != nil {
			return nil, err
		}
		switch t := token.(type) {
		case xml.StartElement:
			if open = append(open, t.Name.Local); len(open) == 3 {
				text, start = "", before
			}
		case xml.CharData:
			text += string(t)
		case xml.EndElement:
			if len(open) == 3 && open[2] == "key" {
				key = text
			} else if len(open) == 3 {
				if _, twice := parts[key]; twice {
					return nil, errors.New("an entry is there twice")
				}
				parts[key] = string(list[start:d.InputOffset()])
			}
			open = open[:len(open)-1]
		}
	}
}

const (
	forTestFlight = "beta-reports-active"
	tunnel        = "packet-tunnel-provider"
)

// wrongIn says what in a finished profile is not as whoever signs s needs it, or nothing. It is
// early if Apple may only have made it too soon after a capability was switched on.
func (j *job) wrongIn(s *state, content []byte) (wrong string, early bool) {
	f, err := readFinished(content)
	if err != nil {
		return "it " + err.Error(), false
	}
	own := f.rights[ownIdentifier]
	team := ""
	if own.kind == "string" && !own.other && len(own.texts) == 1 {
		team, _ = strings.CutSuffix(own.texts[0], "."+s.Identifier)
	}
	of := f.rights[ofTheTeam]
	_, flight := f.rights[forTestFlight]
	switch {
	case !teamForm.MatchString(team):
		return fmt.Sprintf("its %s is not the ten signs of the team and .%s", ownIdentifier, s.Identifier), false
	case of.kind != "string" || of.other || !slices.Equal(of.texts, []string{team}):
		return fmt.Sprintf("its %s is not the team in its %s", ofTheTeam, ownIdentifier), false
	case f.rights[debugger].kind != "false":
		return debugger + " is not false in it", false
	case flight:
		return forTestFlight + " is in it, which is for TestFlight", false
	case f.phones != len(j.devices):
		return fmt.Sprintf("it holds %d iPhones and the plan %d", f.phones, len(j.devices)), false
	case !f.ends.After(j.now()):
		return "it has ended", false
	}
	for _, c := range slices.Sorted(maps.Keys(rightOf)) {
		right, has := f.rights[rightOf[c]]
		switch asked := slices.Contains(s.Capabilities, c); {
		case asked && !has:
			return "without the right for " + c, true
		case !asked && has:
			return fmt.Sprintf("it has the right for %s, which is not in the plan", c), false
		case has && c == "NETWORK_EXTENSIONS" && (right.kind != "array" || !slices.Contains(right.texts, tunnel)):
			return fmt.Sprintf("without %s in the right for %s", tunnel, c), true
		}
	}
	return "", false
}

// notUsable is the error for a profile of ours with something wrong in it.
func notUsable(s *state, name, wrong string, early bool) error {
	advice := "Look at it on Apple's website (Profiles), and at its identifier. Another run finds the same, so do not make another one before somebody has understood it. It does no harm, and nothing has to be deleted"
	if early {
		advice = "Most likely it was made before Apple had passed the capability on.\n" +
			"Give this app another \"profile\" in the plan and run this again in some minutes. The old one can stay as it is: it does no harm, and nothing has to be deleted"
	}
	return fmt.Errorf("%s: the profile %q is at Apple, but %s, so it was not written down. %s", s.Identifier, name, wrong, advice)
}

// tellFinished says in one line what somebody who gets the profile wants to know.
func (j *job) tellFinished(s *state) {
	if f, err := readFinished(s.content); err == nil {
		j.say("  %s.mobileprovision: ends %s, iPhones: %d, its rights are those of the plan: yes", s.Identifier, f.ends.UTC().Format(time.DateOnly), f.phones)
	}
}
