package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
)

// plan says what is wanted. It names people's devices, so readPlan takes none out of a
// repository, and what is wrong with it is told by the place and never by the value.
type plan struct {
	Certificate struct {
		ID     string `json:"id"`
		Serial string `json:"serial"`
	} `json:"certificate"`
	Devices []string `json:"devices"` // the names of iPhones at Apple, letter by letter
	Apps    []app    `json:"apps"`
}

// app is one identifier: an app, or an extension in one.
type app struct {
	Identifier   string   `json:"identifier"`
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities"`
	Profile      string   `json:"profile"`
}

// capabilities are the values of Apple's type CapabilityType. True: being switched on is not
// all that it needs (a setting, or something to choose on Apple's website), so this program
// takes it only where it is there already.
var capabilities = map[string]bool{
	"ACCESS_WIFI_INFORMATION":          false,
	"APPLE_ID_AUTH":                    true,
	"APPLE_PAY":                        true,
	"APP_GROUPS":                       true,
	"ASSOCIATED_DOMAINS":               false,
	"AUTOFILL_CREDENTIAL_PROVIDER":     false,
	"CLASSKIT":                         false,
	"COREMEDIA_HLS_LOW_LATENCY":        false,
	"DATA_PROTECTION":                  true,
	"GAME_CENTER":                      false,
	"HEALTHKIT":                        false,
	"HOMEKIT":                          false,
	"HOT_SPOT":                         false,
	"ICLOUD":                           true,
	"INTER_APP_AUDIO":                  false,
	"IN_APP_PURCHASE":                  false,
	"MAPS":                             false,
	"MULTIPATH":                        false,
	"NETWORK_CUSTOM_PROTOCOL":          false,
	"NETWORK_EXTENSIONS":               false,
	"NFC_TAG_READING":                  false,
	"PERSONAL_VPN":                     false,
	"PUSH_NOTIFICATIONS":               false,
	"SIRIKIT":                          false,
	"SYSTEM_EXTENSION_INSTALL":         false,
	"USER_MANAGEMENT":                  false,
	"WALLET":                           false,
	"WIRELESS_ACCESSORY_CONFIGURATION": false,
}

// rightOf is the entitlement that a profile carries for a capability.
var rightOf = map[string]string{
	"APPLE_ID_AUTH":      "com.apple.developer.applesignin",
	"APP_GROUPS":         "com.apple.security.application-groups",
	"ASSOCIATED_DOMAINS": "com.apple.developer.associated-domains",
	"NETWORK_EXTENSIONS": "com.apple.developer.networking.networkextension",
	"PUSH_NOTIFICATIONS": "aps-environment",
}

// byApple are on for every identifier that is not a wildcard, without anybody's order.
var byApple = []string{"GAME_CENTER", "IN_APP_PURCHASE"}

// mostDevices: an app that is tried is for the iPhones of the one person who tries it.
const mostDevices = 2

var (
	identifierForm = regexp.MustCompile(`^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)
	// Apple refuses names with some signs. These are safe.
	nameForm    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ]{0,49}$`)
	profileForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,49}$`)
	// The number of a device (UDID), in the old and in the new form.
	numberForm = regexp.MustCompile(`^([0-9A-Fa-f]{40}|[0-9A-Fa-f]{8}-[0-9A-Fa-f]{16})$`)
	serialForm = regexp.MustCompile(`^[0-9A-F]+$`)
)

func readPlan(path string) (*plan, error) {
	if inGit(path) {
		return nil, errors.New("the plan" + isInGit)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("the plan cannot be read")
	}
	in := json.NewDecoder(bytes.NewReader(raw))
	if err := checkFields(in); err != nil {
		return nil, planError(err, in.InputOffset())
	}
	in = json.NewDecoder(bytes.NewReader(raw))
	in.DisallowUnknownFields()
	p := &plan{}
	if err := in.Decode(p); err != nil {
		return nil, planError(err, in.InputOffset())
	}
	if _, err := in.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("the plan goes on behind its end")
	}
	return p, p.check()
}

var (
	fieldNames = []string{"certificate", "id", "serial", "devices", "apps", "identifier", "name", "capabilities", "profile"}
	errUnknown = errors.New("json: unknown field")
	errTwice   = errors.New("twice")
)

// checkFields wants each field at most once in its object, and spelled as we spell it. The
// decoder would take the last of two, and "Devices" for "devices".
func checkFields(in *json.Decoder) error {
	begin, err := in.Token()
	if err != nil {
		return err
	}
	if begin != json.Delim('{') && begin != json.Delim('[') {
		return nil
	}
	seen := map[string]bool{}
	for in.More() {
		if begin == json.Delim('{') {
			field, err := in.Token()
			if err != nil {
				return err
			}
			name, _ := field.(string)
			if !slices.Contains(fieldNames, name) {
				return errUnknown
			}
			if seen[name] {
				return errTwice
			}
			seen[name] = true
		}
		if err := checkFields(in); err != nil {
			return err
		}
	}
	_, err = in.Token()
	return err
}

// planError leaves out what the decoder quotes from the file.
func planError(err error, at int64) error {
	var kind *json.UnmarshalTypeError
	if errors.As(err, &kind) {
		return fmt.Errorf("the plan: %s is not of the right kind", kind.Field)
	}
	if errors.Is(err, errTwice) {
		return fmt.Errorf("the plan says something twice, before byte %d", at)
	}
	if strings.HasPrefix(err.Error(), "json: unknown field") {
		return fmt.Errorf("the plan has a field that is not known, before byte %d", at)
	}
	return fmt.Errorf("the plan is no JSON, near byte %d", at)
}

func (p *plan) check() error {
	var wrong []error
	bad := func(format string, args ...any) { wrong = append(wrong, fmt.Errorf("the plan: "+format, args...)) }

	if p.Certificate.ID == "" && p.Certificate.Serial == "" {
		bad("certificate needs the id or the serial of the one certificate that is meant")
	}
	if p.Certificate.Serial != "" && !serialForm.MatchString(plainSerial(p.Certificate.Serial)) {
		bad("certificate.serial is no serial number")
	}

	if len(p.Devices) == 0 {
		bad("devices is empty")
	}
	if len(p.Devices) > mostDevices {
		bad("devices has more than %d entries. It is for the iPhones of the one person who tries the app, never for those of others", mostDevices)
	}
	for i, d := range p.Devices {
		switch {
		case strings.TrimSpace(d) == "":
			bad("devices[%d] is empty", i)
		case d == "*" || strings.EqualFold(d, "all"):
			bad("devices[%d]: there is no way to say all devices, name each one", i)
		case numberForm.MatchString(d):
			bad("devices[%d] is the number of a device (UDID); give its name at Apple", i)
		case slices.Index(p.Devices, d) < i:
			bad("devices[%d] is there twice", i)
		}
	}

	if len(p.Apps) == 0 {
		bad("apps is empty")
	}
	identifiers, profiles := map[string]bool{}, map[string]bool{}
	for i, a := range p.Apps {
		switch {
		case strings.Contains(a.Identifier, "*"):
			bad("apps[%d].identifier is a wildcard; an ad hoc profile here is for one app", i)
		case !identifierForm.MatchString(a.Identifier):
			bad("apps[%d].identifier is not like org.example.app", i)
		case identifiers[strings.ToLower(a.Identifier)]:
			bad("apps[%d].identifier is there twice", i)
		}
		identifiers[strings.ToLower(a.Identifier)] = true
		if !nameForm.MatchString(a.Name) {
			bad("apps[%d].name has to be 1 to 50 letters, digits and spaces", i)
		}
		if !profileForm.MatchString(a.Profile) {
			bad("apps[%d].profile has to be 1 to 50 letters, digits, spaces and . _ -", i)
		} else if profiles[a.Profile] {
			bad("apps[%d].profile is there twice", i)
		}
		profiles[a.Profile] = true
		for j, c := range a.Capabilities {
			if _, known := capabilities[c]; !known {
				bad("apps[%d].capabilities[%d] is no capability that Apple's API knows, such as NETWORK_EXTENSIONS", i, j)
			} else if slices.Index(a.Capabilities, c) < j {
				bad("apps[%d].capabilities[%d] is there twice", i, j)
			}
		}
	}
	return errors.Join(wrong...)
}

// plainSerial takes away what differs between the places that show a serial number: colons,
// spaces, small letters, and a zero in front.
func plainSerial(s string) string {
	return strings.TrimLeft(strings.ToUpper(strings.NewReplacer(":", "", " ", "").Replace(s)), "0")
}
