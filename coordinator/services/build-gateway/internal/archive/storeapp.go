package archive

import (
	"bytes"
	"io"
	"strings"
)

// StoreApp is what a finished .ipa says to Apple about itself, each text as it stands there.
type StoreApp struct {
	BundleID string
	Version  string // CFBundleShortVersionString
	Build    string // CFBundleVersion
	Signed   Signed
}

// Signed is what the profile in an app is good for.
type Signed int

const (
	// SignedUnknown: there is a profile, and nobody can read here what it is for.
	SignedUnknown Signed = iota
	// Unsigned: there is no signature or no profile.
	Unsigned
	// ForStore is for TestFlight and the App Store.
	ForStore
	// ForPhones is for the iPhones on its list, or for those of one company.
	ForPhones
)

const (
	profileName = "embedded.mobileprovision"
	// largestProfile is far above any: one with thousands of iPhones has some hundred KB.
	largestProfile = 4 << 20
	longestNumber  = 100 // of a version; Apple takes 18 characters
)

// ReadStoreApp looks into an .ipa of size bytes without unpacking it. A *Problem says that it is none, or that it
// does not name its app.
func ReadStoreApp(f io.ReadSeeker, size int64) (*StoreApp, error) {
	c := &checker{f: f, size: uint64(max(size, 0)), app: true, most: forOneApp, damaged: Damaged}
	entries, listStart, err := c.list()
	if err != nil {
		return nil, err
	}
	if err := paths(entries); err != nil {
		return nil, err
	}
	root, err := findApp(entries)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(root, "Payload/") {
		return nil, problem(NotAnApp, "it is no .ipa: the app has to lie in the folder Payload")
	}
	// content returns nil if there is no such file, or if it is larger than most.
	content := func(name string, most int64) ([]byte, error) {
		for i := range entries {
			e := &entries[i]
			if e.kind != file || e.path != root+"/"+name || e.size > uint64(most) {
				continue
			}
			next := listStart
			if i+1 < len(entries) {
				next = entries[i+1].start
			}
			r, err := c.at(e.start)
			if err != nil {
				return nil, err
			}
			var b []byte
			err = c.file(r, e, next-e.start, nil, func(content io.Reader) { b, _ = io.ReadAll(content) })
			return b, err
		}
		return nil, nil
	}
	b, err := content(infoList, forOneApp.infoList)
	if err != nil {
		return nil, err
	}
	left := room(forOneApp.values)
	l, _ := readList(b, &left)
	app := &StoreApp{BundleID: l.text("CFBundleIdentifier"), Version: l.text("CFBundleShortVersionString"), Build: l.text("CFBundleVersion")}
	if !isBundleID(app.BundleID) {
		return nil, problem(NotAnApp, "its %s names no identifier that can be right", infoList)
	}
	for _, number := range []string{app.Version, app.Build} {
		if number == "" || len(number) > longestNumber || OneLine(number, longestNumber) != number {
			return nil, problem(NotAnApp, "its %s names no version and no build number that can be right", infoList)
		}
	}
	app.Signed = Unsigned
	for i := range entries {
		if entries[i].kind == file && entries[i].path == root+"/"+seals+"/CodeResources" {
			app.Signed = SignedUnknown
		}
	}
	profile, err := content(profileName, largestProfile)
	if err != nil {
		return nil, err
	}
	if app.Signed != Unsigned {
		app.Signed = profileFor(profile)
	}
	return app, nil
}

// profileFor reads what a profile is good for. It is a property list inside a signature, which Apple checks and we do not:
// this is only to say at once what Apple would say after the upload.
func profileFor(b []byte) Signed {
	if len(b) == 0 {
		return Unsigned
	}
	start, end := bytes.Index(b, []byte("<?xml")), bytes.LastIndex(b, []byte("</plist>"))
	if start < 0 || end < start {
		return SignedUnknown
	}
	left := room(forOneApp.values)
	l, err := readList(b[start:end+len("</plist>")], &left)
	if err != nil {
		return SignedUnknown
	}
	_, phones := l["ProvisionedDevices"]
	_, company := l["ProvisionsAllDevices"]
	if phones || company {
		return ForPhones
	}
	return ForStore
}
