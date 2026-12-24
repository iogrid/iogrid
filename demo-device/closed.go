package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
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
// It is done from outside and before iOS runs, so it does not depend on what the visitor or the app does later. When one
// program cannot be covered there is no demo.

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
	"com.apple.mobileslideshow":   "apps let a person choose a photo with a part of it. It has only the sample photos",
}

var errOpen = errors.New("the rest of the phone cannot be closed, so there is no demo")

// program is one of the phone's own.
type program struct {
	folder string
	id     string
	info   map[string]any
	stays  bool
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
	err = each(len(all), func(i int) error {
		raw, err := run(ctx, time.Minute, "", "plutil", "-convert", "xml1", "-o", "-", filepath.Join(all[i].folder, "Info.plist"))
		if err != nil {
			return err
		}
		if all[i].info, err = readPlist(raw); err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(all[i].folder), err)
		}
		all[i].id, _ = all[i].info["CFBundleIdentifier"].(string)
		all[i].stays = kept[all[i].id] != "" || hidden(all[i].info)
		return nil
	})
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

func (o program) cover(ctx context.Context, sign []byte, mark string) error {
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
	return nil
}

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

// list is for the results of an order: what is covered with which parts of it, and what stays.
func list(p *phone) []byte {
	var lines []string
	for _, o := range p.others {
		what := "covered"
		if o.stays {
			what = "stays  " + cmp.Or(kept[o.id], "hidden")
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
	return errors.Join(wrong...)
}
