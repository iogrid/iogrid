package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The rest of the phone is closed. A visitor is a stranger, and the phone uses the internet with the address of the
// Mac's owner: he gets the app and no other program. So before the phone starts, each program of iOS that a person can
// open is covered: an empty file system in the memory of the machine lies over its folder, and in it stands our sign
// (sign/sign.m) under the same name, with the same links. Safari is not there any more. Whatever leads to it, a link in
// the app, the share sheet, a button of iOS, leads to the sign, and from there back to the app.
//
// It is done from outside and before iOS runs, so it does not depend on what the visitor does later. When one program cannot
// be covered there is no demo, and when a cover is gone later the demo is over.

const (
	safari      = "com.apple.mobilesafari"
	preferences = "com.apple.Preferences"

	// signFile is the key in the Info.plist of a cover: the file that the sign makes when somebody sees it.
	signFile = "DemoSignFile"
)

// kept is what stays as it is all the same.
var kept = map[string]string{
	"com.apple.PosterBoard":       "draws the background",
	"com.apple.Spotlight":         "the home screen is made of it, and its way to the net is switched off (services.go)",
	"com.apple.SafariViewService": "apps show a page of the web in it, also to sign in. It has no field for an address",
	"com.apple.springboard":       "the home screen itself",

	// These are hidden and take links. With iOS 26.5 none of their links leads out of the app (measured): iOS refuses it,
	// or nothing is to be seen, or a sheet comes over the app and goes away with its X. iOS shows them inside of an app: a
	// purchase, a passkey, a pass.
	"com.apple.AMSEngagementViewService":          "hidden, and a link opens a sheet over the app, with an X",
	"com.apple.AuthenticationServicesUI":          "hidden, and a link opens a sheet over the app, with an X",
	"com.apple.accessibility.AccessibilityReader": noWay,
	"com.apple.CredentialSharingService":          noWay,
	"com.apple.FaceTimeLinkTrampoline":            noWay,
	"com.apple.family":                            noWay,
	"com.apple.Home.HomeControlService":           noWay,
	"com.apple.PassbookUIService":                 noWay,
	"com.apple.ios.StoreKitUIService":             noWay,
	"com.apple.SubcredentialUIService":            noWay,
	"com.apple.SupportFlow":                       noWay,
}

const noWay = "hidden, and no link opens it"

var errOpen = errors.New("the rest of the phone cannot be closed, so there is no demo")

// program is one of the phone's own.
type program struct {
	folder string
	id     string
	info   map[string]any // nil: only a name
	stays  bool
	there  os.FileInfo // our sign in its place
}

// programs finds what iOS has beside the app. The runtime is an image that nobody can write to.
func (p *phone) programs(ctx context.Context) ([]program, error) {
	root, err := filepath.EvalSymlinks(p.root)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errOpen, err)
	}
	var all []program
	for _, place := range []string{"Applications", "System/Cryptexes/App/Applications"} {
		entries, err := os.ReadDir(filepath.Join(root, place))
		if err != nil && (place == "Applications" || !errors.Is(err, fs.ErrNotExist)) {
			return nil, fmt.Errorf("%w: %w", errOpen, err)
		}
		for _, e := range entries {
			if filepath.Ext(e.Name()) != ".app" {
				continue
			}
			// Some are only links into the other place.
			folder, err := filepath.EvalSymlinks(filepath.Join(root, place, e.Name()))
			if err != nil || !strings.HasPrefix(folder, root+"/") {
				return nil, fmt.Errorf("%w: %s leads out of the phone: %v", errOpen, e.Name(), err)
			}
			if !slices.ContainsFunc(all, func(o program) bool { return o.folder == folder }) {
				all = append(all, program{folder: folder})
			}
		}
	}
	err = each(len(all), func(i int) error { return all[i].read(ctx) })
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errOpen, err)
	}
	// These two are in every iPhone. When they are not where we look, we do not know where the others are.
	for _, id := range []string{safari, preferences} {
		if !slices.ContainsFunc(all, func(o program) bool { return o.id == id && !o.stays }) {
			return nil, fmt.Errorf("%w: %s is not where it should be", errOpen, id)
		}
	}
	return all, nil
}

// read finds out what the folder holds.
func (o *program) read(ctx context.Context) error {
	if _, err := os.Lstat(filepath.Join(o.folder, "Info.plist")); errors.Is(err, fs.ErrNotExist) {
		o.stays = true
		return o.onlyAName()
	}
	var err error
	if o.info, err = infoOf(ctx, o.folder); err != nil {
		return err
	}
	o.id, _ = o.info["CFBundleIdentifier"].(string)
	// A link opens some of the hidden ones, as the settings for a car: another program in front of the visitor.
	o.stays = kept[o.id] != "" || hidden(o.info) && len(o.links()) == 0
	return nil
}

func infoOf(ctx context.Context, folder string) (map[string]any, error) {
	raw, err := run(ctx, time.Minute, "", "plutil", "-convert", "xml1", "-o", "-", filepath.Join(folder, "Info.plist"))
	if err != nil {
		return nil, err
	}
	info, err := readPlist(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(folder), err)
	}
	return info, nil
}

// onlyAName: iOS 26.5 has 86 folders with the name of a program that only a real iPhone has (Camera, FaceTime). They hold
// translations. Without an Info.plist iOS knows no program there; but when something in it could run, we have not understood it.
func (o *program) onlyAName() error {
	entries, err := os.ReadDir(o.folder)
	if err != nil {
		return err
	}
	name := strings.TrimSuffix(filepath.Base(o.folder), ".app")
	for _, e := range entries {
		file := filepath.Join(o.folder, e.Name())
		// A link counts as what it leads to.
		what, err := os.Stat(file)
		if errors.Is(err, fs.ErrNotExist) || err == nil && !what.Mode().IsRegular() {
			continue
		}
		if err != nil {
			return err
		}
		runs, err := isProgram(file)
		if err != nil {
			return err
		}
		if runs || strings.EqualFold(e.Name(), name) {
			return fmt.Errorf("%s has no Info.plist, but a program: %s", filepath.Base(o.folder), e.Name())
		}
	}
	return nil
}

// isProgram looks at the first bytes of a file.
func isProgram(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, 4)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return false, err
	}
	return slices.Contains([]string{"\xcf\xfa\xed\xfe", "\xca\xfe\xba\xbe", "\xca\xfe\xba\xbf"}, string(head[:n])), nil
}

// hidden: iOS itself never shows it to a person, neither on the home screen nor in its search.
func hidden(info map[string]any) bool {
	tags, _ := info["SBAppTags"].([]any)
	return slices.Contains(tags, any("hidden"))
}

// cover puts the sign in the place of each program that does not stay. mark is the file that it makes when it is seen.
func cover(ctx context.Context, all []program, sign []byte, mark string) error {
	if len(sign) == 0 {
		return fmt.Errorf("%w: there is no sign", errOpen)
	}
	err := each(len(all), func(i int) error {
		if all[i].stays {
			return nil
		}
		return all[i].cover(ctx, sign, mark)
	})
	if err != nil {
		return fmt.Errorf("%w: %w", errOpen, err)
	}
	return nil
}

func (o *program) cover(ctx context.Context, sign []byte, mark string) error {
	if o.info[signFile] == nil { // else a demo before this one has covered it, on the same machine
		if _, err := run(ctx, time.Minute, "", "sudo", "-n", "/sbin/mount_tmpfs", "-s", "4m", o.folder); err != nil {
			return err
		}
		if _, err := run(ctx, time.Minute, "", "sudo", "-n", "/usr/sbin/chown", strconv.Itoa(os.Getuid()), o.folder); err != nil {
			return err
		}
	}
	name, _ := o.info["CFBundleExecutable"].(string)
	if name == "" || o.id == "" {
		return nil // an empty folder: nothing to start
	}
	file := filepath.Join(o.folder, filepath.Base(name))
	// macOS remembers the signature of a program that has run, so it does not get other bytes, but a new file.
	if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := errors.Join(os.WriteFile(file, sign, 0o755), os.WriteFile(filepath.Join(o.folder, "Info.plist"), o.signInfo(mark), 0o644)); err != nil {
		return err
	}
	if there, err := os.ReadFile(file); err != nil || !bytes.Equal(there, sign) {
		return fmt.Errorf("%s is not covered: %v", filepath.Base(o.folder), err)
	}
	var err error
	o.there, err = os.Stat(file)
	return err
}

// stillClosed says whether each sign is where it was put. Without its cover another file has that name.
func (p *phone) stillClosed() error {
	for _, o := range p.others {
		if o.there == nil {
			continue
		}
		name, _ := o.info["CFBundleExecutable"].(string)
		if now, err := os.Stat(filepath.Join(o.folder, filepath.Base(name))); err != nil || !os.SameFile(o.there, now) {
			return fmt.Errorf("%w any more: the cover of %s is gone", errOpen, o.id)
		}
	}
	return nil
}

// proof asks the phone, now that it runs. What lies in the folders is only our side of it: iOS has a list of its own of the
// programs, and may know one in a place where we did not look. So nobody gets the phone before that list has no other
// program, and before the sign was seen when iOS was told to open Safari. said is that list.
func (p *phone) proof(ctx context.Context, said, mark string) error {
	left, err := p.compare(ctx, said)
	if err != nil {
		return fmt.Errorf("%w: %w", errOpen, err)
	}
	for _, id := range left {
		if _, err := simctl(ctx, 5*time.Minute, "uninstall", p.udid, id); err != nil {
			return fmt.Errorf("%w: an app is still here from before: %w", errOpen, err)
		}
	}
	// As long as for the app itself: iOS keeps the machine busy after its start.
	if _, err := p.open(ctx, 5*time.Minute, p.udid, safari); err != nil {
		return fmt.Errorf("%w: %w", errOpen, err)
	}
	for end := time.Now().Add(signTime); os.Remove(mark) != nil; wait(ctx, 100*time.Millisecond) {
		if ctx.Err() != nil || time.Now().After(end) {
			return fmt.Errorf("%w: the sign does not come for Safari", errOpen)
		}
	}
	return nil
}

// signTime is from the start of the sign until it is seen.
var signTime = time.Minute // another one in tests

// compare looks for programs in iOS's list that nobody has covered. An app that a demo before this one has left on the
// machine is no program of iOS: left has their names. A list that is not as we know it is an error, with its words.
func (p *phone) compare(ctx context.Context, said string) (left []string, err error) {
	strange := func(what error) error {
		return fmt.Errorf("iOS's list of its programs is not as we know it, %w: %.300q", what, said)
	}
	apps, err := known(ctx, said)
	if err != nil {
		return nil, strange(err)
	}
	root, err := filepath.EvalSymlinks(p.root)
	if err != nil {
		return nil, err
	}
	var open []string
	for _, id := range slices.Sorted(maps.Keys(apps)) {
		// The app itself goes in at the same time: then it may be in the list without a place, or with one that is gone.
		if id == p.bundle && !slices.ContainsFunc(p.others, func(o program) bool { return o.id == id }) {
			continue
		}
		about, _ := apps[id].(map[string]any)
		path, _ := about["Path"].(string)
		if path == "" {
			return nil, strange(errors.New("no Path for " + id))
		}
		at, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, err
		}
		inside, isOfIOS := strings.CutPrefix(at, root+"/")
		if !isOfIOS {
			left = append(left, id)
			continue
		}
		if slices.ContainsFunc(p.others, func(o program) bool { return o.folder == at && o.info != nil }) || kept[id] != "" || hidden(about) {
			continue
		}
		if info, err := infoOf(ctx, at); err != nil || !hidden(info) {
			open = append(open, id+" in "+inside)
		}
	}
	if len(open) > 0 {
		return nil, fmt.Errorf("iOS knows programs where we did not look: %s", strings.Join(open, ", "))
	}
	return left, nil
}

// known reads iOS's list of its programs. Safari and Settings are in every one.
func known(ctx context.Context, said string) (map[string]any, error) {
	raw, err := run(ctx, time.Minute, said, "plutil", "-convert", "xml1", "-o", "-", "-")
	if err != nil {
		return nil, err
	}
	apps, err := readPlist(raw)
	if err == nil && (apps[safari] == nil || apps[preferences] == nil) {
		err = errForgot
	}
	return apps, err
}

// errForgot is a phone whose first start was cut short, or was with covers. It stays so in all later starts.
var errForgot = errors.New("it names no Safari or no Settings")

// names asks iOS for its list, for as long as that names no Safari. said is empty when there is no answer at all.
func (p *phone) names(ctx context.Context, most time.Duration) (said string, err error) {
	for end := time.Now().Add(most); ; wait(ctx, time.Second) {
		if said, err = simctl(ctx, 5*time.Minute, "listapps", p.udid); err == nil {
			_, err = known(ctx, said)
		}
		if err == nil || ctx.Err() != nil || time.Now().After(end) {
			return said, err
		}
	}
}

// learn is for a phone that never ran: it runs once without covers, before anybody can see it. iOS makes the list of its
// programs in its first start, and leaves out a folder that something lies over. Then no link would lead to the sign, and
// nothing would tell the visitor why. The list stays for each start that follows. A prepared machine has done that already.
func (p *phone) learn(ctx context.Context, log func(format string, args ...any)) error {
	from := time.Now()
	keeps := p.keeps
	p.keeps = nil // the data goes into a phone that has been on
	defer func() { p.keeps = keeps }()
	for _, o := range p.others {
		if o.info[signFile] == nil && o.there == nil {
			continue // else a demo with another phone has covered it, or this one just now
		}
		if _, err := run(ctx, time.Minute, "", "sudo", "-n", "/sbin/umount", "-f", o.folder); err != nil {
			return fmt.Errorf("%w: %w", errOpen, err)
		}
	}
	if err := p.begin(ctx); err != nil {
		return err
	}
	if err := p.ready(ctx); err != nil {
		return err
	}
	if _, err := p.names(ctx, toLearn); err != nil {
		return fmt.Errorf("%w: iOS does not name its programs after its first start: %w", errOpen, err)
	}
	log("iOS has started for the first time, unseen, and names its programs: %.0f s", time.Since(from).Seconds())
	wait(ctx, toWrite)
	if _, err := simctl(ctx, 2*time.Minute, "shutdown", p.udid); err != nil {
		return err
	}
	p.runs = false
	var err error
	p.others, err = p.programs(ctx)
	return err
}

// anew puts a phone right that ran before and names no Safari. iOS would never make its list again, so the phone is erased and
// is as new then. The app must not go in meanwhile.
func (d *demo) anew(ctx context.Context, p *phone, signProgram string, installed <-chan error) (said string, err error) {
	if _, err := simctl(ctx, 2*time.Minute, "shutdown", p.udid); err != nil {
		return "", err
	}
	p.runs = false
	select {
	case <-installed: // into the phone as it was
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if _, err := simctl(ctx, 2*time.Minute, "erase", p.udid); err != nil {
		return "", err
	}
	if err := p.learn(ctx, d.log); err != nil {
		return "", err
	}
	if err := d.close(ctx, p, signProgram); err != nil {
		return "", err
	}
	if err := p.begin(ctx); err != nil {
		return "", err
	}
	if err := p.ready(ctx); err != nil {
		return "", err
	}
	return p.names(ctx, soon)
}

// For so long a phone may name no Safari: in its first start, and in a later one. Others in tests.
var toLearn, soon = 2 * time.Minute, 5 * time.Second

// toWrite is for iOS to write its list down before it ends. On the Mac 24 s were enough; how many it needs nobody knows.
var toWrite = 20 * time.Second // another one in tests

// signInfo is the Info.plist of the sign in the place of this program. With its links: else iOS would find nobody for
// them, and a visitor who taps on one would see nothing at all.
func (o program) signInfo(mark string) []byte {
	info := map[string]any{
		"CFBundlePackageType": "APPL", "CFBundleInfoDictionaryVersion": "6.0", "CFBundleSupportedPlatforms": []any{"iPhoneSimulator"},
		"DTPlatformName": "iphonesimulator", "LSRequiresIPhoneOS": true, "UIDeviceFamily": []any{1, 2}, "UILaunchScreen": map[string]any{},
		"UISupportedInterfaceOrientations": []any{"UIInterfaceOrientationPortrait", "UIInterfaceOrientationLandscapeLeft",
			"UIInterfaceOrientationLandscapeRight"},
		"UIApplicationSceneManifest": map[string]any{"UIApplicationSupportsMultipleScenes": false, "UISceneConfigurations": map[string]any{
			"UIWindowSceneSessionRoleApplication": []any{map[string]any{"UISceneConfigurationName": "Sign", "UISceneDelegateClassName": "Sign"}}}},
		signFile: mark,
	}
	for _, key := range []string{"CFBundleIdentifier", "CFBundleExecutable", "CFBundleName", "CFBundleDisplayName", "CFBundleVersion",
		"CFBundleShortVersionString", "MinimumOSVersion", "CFBundleURLTypes"} {
		if value := o.info[key]; value != nil {
			info[key] = value
		}
	}
	return writePlist(info)
}

// links are the first parts of the addresses that this program takes.
func (o program) links() (all []string) {
	types, _ := o.info["CFBundleURLTypes"].([]any)
	for _, t := range types {
		t, _ := t.(map[string]any)
		schemes, _ := t["CFBundleURLSchemes"].([]any)
		for _, s := range schemes {
			if s, ok := s.(string); ok {
				all = append(all, s)
			}
		}
	}
	return all
}

// list is for the results of an order: what is covered with which parts of it, and what stays.
func list(p *phone) []byte {
	var lines []string
	for _, o := range p.others {
		what := "covered"
		if o.stays {
			what = "stays  " + cmp.Or(kept[o.id], "hidden")
			if o.info == nil {
				what = "stays  only a name"
			}
			if links := o.links(); len(links) > 0 {
				what += ", links: " + strings.Join(links, " ")
			}
		}
		var parts []string
		for _, folder := range []string{"PlugIns", "Extensions"} {
			entries, _ := os.ReadDir(filepath.Join(o.folder, folder))
			for _, e := range entries {
				parts = append(parts, e.Name())
			}
		}
		lines = append(lines, fmt.Sprintf("%-40s %s  %s", cmp.Or(o.id, filepath.Base(o.folder)), what, strings.Join(parts, " ")))
	}
	slices.Sort(lines)
	return []byte("phone " + p.udid + "\n" + strings.Join(lines, "\n") + "\n")
}

// rootOf reads from the list of simctl where the files of an iOS are.
func rootOf(said, id string) (string, error) {
	var all struct {
		Runtimes []struct {
			ID   string `json:"identifier"`
			Root string `json:"runtimeRoot"`
		} `json:"runtimes"`
	}
	if err := json.Unmarshal([]byte(said), &all); err != nil {
		return "", fmt.Errorf("%w: the list of runtimes: %w", errOpen, err)
	}
	for _, r := range all.Runtimes {
		if r.ID == id && filepath.IsAbs(r.Root) {
			return r.Root, nil
		}
	}
	return "", fmt.Errorf("%w: nobody says where the files of iOS are", errOpen)
}

// each does something n times, as many at once as there are processors.
func each(n int, do func(int) error) error {
	wrong := make([]error, n)
	free := make(chan struct{}, runtime.NumCPU())
	var all sync.WaitGroup
	for i := range n {
		free <- struct{}{}
		all.Go(func() {
			wrong[i] = do(i)
			<-free
		})
	}
	all.Wait()
	wrong = slices.DeleteFunc(wrong, func(err error) bool { return err == nil })
	if len(wrong) > 1 {
		return fmt.Errorf("%w (and %d more)", wrong[0], len(wrong)-1)
	}
	return errors.Join(wrong...)
}
