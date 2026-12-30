package vpn

import (
	"bytes"
	"encoding/xml"
	"strings"
	"text/template"

	"github.com/google/uuid"
)

// fileType is what tells an iPhone, iPad or Mac that this is a settings file.
const fileType = "application/x-apple-aspen-config"

// settings is what a device installs: Apple's payload for a network relay, with our address, the pass in a
// header, and our own domains left out, so that our page answers also while the computer sleeps.
type settings struct {
	Device Device
	// Address is https://<our name for the devices>/.
	Address string
	Pass    string
	// Around are the domains that do not go through the home.
	Around []string
}

// UUID is one of the two that the file needs, always the same for a device.
func (s settings) UUID(what string) string {
	return strings.ToUpper(uuid.NewSHA1(uuid.NameSpaceURL, []byte("iogrid:vpn:"+what+":"+s.Device.ID)).String())
}

// Header is where the pass stands.
func (settings) Header() string { return passHeader }

// UIToggleEnabled is a switch in the settings of the device, from version 26 on; older ones leave it out.
var plist = template.Must(template.New("file").Funcs(template.FuncMap{"x": escape}).Parse(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
	<key>PayloadIdentifier</key>
	<string>org.iogrid.vpn.{{x .Device.ID}}</string>
	<key>PayloadUUID</key>
	<string>{{.UUID "file"}}</string>
	<key>PayloadDisplayName</key>
	<string>ioGrid: through {{x .Device.ComputerName}}</string>
	<key>PayloadDescription</key>
	<string>{{x .Device.Name}} goes into the internet through {{x .Device.ComputerName}}. Take this away to stop it.</string>
	<key>PayloadOrganization</key>
	<string>ioGrid</string>
	<key>PayloadRemovalDisallowed</key>
	<false/>
	<key>PayloadContent</key>
	<array>
		<dict>
			<key>PayloadType</key>
			<string>com.apple.relay.managed</string>
			<key>PayloadVersion</key>
			<integer>1</integer>
			<key>PayloadIdentifier</key>
			<string>org.iogrid.vpn.{{x .Device.ID}}.relay</string>
			<key>PayloadUUID</key>
			<string>{{.UUID "relay"}}</string>
			<key>PayloadDisplayName</key>
			<string>ioGrid: through {{x .Device.ComputerName}}</string>
			<key>Relays</key>
			<array>
				<dict>
					<key>HTTP2RelayURL</key>
					<string>{{x .Address}}</string>
					<key>AdditionalHTTPHeaderFields</key>
					<dict>
						<key>{{.Header}}</key>
						<string>{{x .Pass}}</string>
					</dict>
				</dict>
			</array>
			<key>ExcludedDomains</key>
			<array>
{{- range .Around}}
				<string>{{x .}}</string>
{{- end}}
			</array>
			<key>UIToggleEnabled</key>
			<true/>
		</dict>
	</array>
</dict>
</plist>
`))

func escape(s string) (string, error) {
	var out strings.Builder
	err := xml.EscapeText(&out, []byte(s))
	return out.String(), err
}

func (s settings) write() ([]byte, error) {
	var out bytes.Buffer
	err := plist.Execute(&out, s)
	return out.Bytes(), err
}
