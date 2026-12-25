package android

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/command"
)

// App is the visitor's app, as Android knows it.
type App struct {
	Package string
	Start   string // the activity that its icon would open: package/class
}

// Android's own names for what is wrong with an app, and our words for the one who has made it: he reads the log of the order.
var refusals = []struct {
	name string
	err  error
}{
	{"INSTALL_FAILED_NO_MATCHING_ABIS", errors.New("this app has no code for arm64-v8a: a phone of a demo runs only 64-bit code for ARM. Build it with abiFilters \"arm64-v8a\"")},
	{"INSTALL_FAILED_OLDER_SDK", errors.New("this app needs a newer Android than 14 (its minSdk is above 34)")},
	{"INSTALL_FAILED_MISSING_SHARED_LIBRARY", errors.New("this app needs a library that this phone does not have. There are no Google services in it")},
	{"INSTALL_FAILED_MISSING_SPLIT", errors.New("this APK is one part of an app. A demo needs one APK with all of it")},
	{"INSTALL_FAILED_TEST_ONLY", errors.New("this app is marked as testOnly. Build it with assembleDebug or assembleRelease")},
	{"INSTALL_FAILED_INSUFFICIENT_STORAGE", errors.New("this app is too large for the phone")},
	{"INSTALL_PARSE_FAILED", errors.New("Android cannot read this APK")},
}

var errUnsigned = errors.New("the app is not signed")

var installer = regexp.MustCompile(`INSTALL_[A-Z_]+`)

// put installs a file, over an older one of the same maker.
func put(ctx context.Context, most time.Duration, apk string) error {
	out, wrong, err := command.All(ctx, most, "", "adb", "-s", Serial, "install", "-r", "-t", apk)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	said := installer.FindString(out + wrong)
	if strings.HasPrefix(said, "INSTALL_PARSE_FAILED_NO_CERTIFICATES") {
		return errUnsigned
	}
	for _, r := range refusals {
		if strings.HasPrefix(said, r.name) {
			return fmt.Errorf("%w (%s)", r.err, said)
		}
	}
	return fmt.Errorf("the app does not get into the phone: %w: %s", err, command.Tail(wrong+out, 400))
}

// Ours puts our own app into the phone: the sign and the empty home screen. It comes before any other, so no other can have its name.
func (p *Phone) Ours(ctx context.Context) error {
	return put(ctx, 2*time.Minute, filepath.Join(p.Programs, ourAPK))
}

// Install puts the visitor's app into the phone. One that nobody has signed gets a signature here, with a key that is made for it
// and lives in the folder work, as long as this order.
func (p *Phone) Install(ctx context.Context, apk, work string) (App, error) {
	before, err := p.installed(ctx)
	if err != nil {
		return App{}, err
	}
	from := time.Now()
	if err = put(ctx, 5*time.Minute, apk); errors.Is(err, errUnsigned) {
		if apk, err = signed(ctx, apk, work); err != nil {
			return App{}, err
		}
		p.Log("nobody has signed the app: it has a signature for this one demo")
		err = put(ctx, 5*time.Minute, apk)
	}
	if err != nil {
		return App{}, err
	}
	p.Log("the app is installed: %.1f s", time.Since(from).Seconds())
	after, err := p.installed(ctx)
	if err != nil {
		return App{}, err
	}
	fresh := slices.DeleteFunc(after, func(one string) bool { return slices.Contains(before, one) })
	if len(fresh) != 1 {
		return App{}, fmt.Errorf("Android has %d new apps, and it should be one", len(fresh))
	}
	if err := stranger(ctx, fresh[0]); err != nil {
		return App{}, err
	}
	// It can have several icons: a library for the maker brings its own. The first one is the app's, as for whoever asks Android for
	// "the" start of an app (getLaunchIntentForPackage).
	starts, err := p.who(ctx, icons+" -p "+fresh[0])
	if err != nil {
		return App{}, err
	}
	if len(starts) == 0 || packageOf(starts[0]) != fresh[0] {
		return App{}, errors.New("this app has no screen that an icon opens (an activity with MAIN and LAUNCHER)")
	}
	return App{Package: fresh[0], Start: starts[0]}, nil
}

var keys = regexp.MustCompile(`signatures:\[([^\]]+)\]`) // also "past signatures", each with its flags

// stranger makes sure that an app is none of Android's own: such a one has more rights than an app of a visitor may have here. Nothing
// of it has run yet.
func stranger(ctx context.Context, app string) error {
	of := func(name string) (all []string, err error) {
		said, err := adb(ctx, time.Minute, "shell", "dumpsys package "+name+" | grep signatures=")
		if err != nil {
			return nil, err
		}
		for _, list := range keys.FindAllStringSubmatch(said, -1) {
			for one := range strings.SplitSeq(list[1], ", ") {
				key, _, _ := strings.Cut(one, " ")
				all = append(all, key)
			}
		}
		if len(all) == 0 {
			return nil, fmt.Errorf("Android does not say who has signed %s", name)
		}
		return all, nil
	}
	its, err := of(app)
	if err != nil {
		return err
	}
	androids, err := of("android")
	if err != nil {
		return err
	}
	if slices.ContainsFunc(its, func(key string) bool { return slices.Contains(androids, key) }) {
		return errors.New("this app is signed with a key of Android itself (the platform key of its project). Sign it with a key of your own")
	}
	return nil
}

// A name of Android's. What does not look like one never gets into a command.
var (
	packageName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)*$`)
	component   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.]*/[A-Za-z0-9_.$]+$`) // in single quotes
)

// installed gives the apps that did not come with Android.
func (p *Phone) installed(ctx context.Context) ([]string, error) {
	said, err := adb(ctx, time.Minute, "shell", "cmd package list packages -3")
	return packages(said), err
}

func packages(said string) (all []string) {
	for line := range strings.Lines(said) {
		if one, ok := strings.CutPrefix(strings.TrimSpace(line), "package:"); ok && packageName.MatchString(one) {
			all = append(all, one)
		}
	}
	return all
}

// signed makes a copy of an app with a signature. No certificate of anybody has to do with it.
func signed(ctx context.Context, apk, work string) (string, error) {
	key, to := filepath.Join(work, "key-of-this-demo"), filepath.Join(work, "signed.apk")
	const word = "of-this-demo" // it protects nothing: the key is worth nothing
	if _, err := command.Run(ctx, time.Minute, "", "keytool", "-genkeypair", "-keystore", key, "-storepass", word, "-keypass", word,
		"-alias", "demo", "-dname", "CN=demo", "-keyalg", "EC", "-groupname", "secp256r1", "-validity", "30"); err != nil {
		return "", err
	}
	_, err := command.Run(ctx, 5*time.Minute, "", "apksigner", "sign", "--ks", key, "--ks-pass", "pass:"+word, "--out", to, apk)
	return to, err
}

// Open brings the app to the front: as it was when it runs, or from its beginning with fresh.
func (p *Phone) Open(ctx context.Context, app App, fresh bool) error {
	script := "am start -W -a android.intent.action.MAIN -c android.intent.category.LAUNCHER -n '" + app.Start + "'"
	if fresh {
		script = "am force-stop " + app.Package + " && " + script
	}
	said, err := adb(ctx, 2*time.Minute, "shell", script)
	if err != nil {
		return err
	}
	if !strings.Contains(said, "Status: ok") && !strings.Contains(said, "Status: timeout") {
		return fmt.Errorf("the app does not open: %s", command.Tail(said, 300))
	}
	return nil
}

// Turn holds the phone upright or on its side. The app decides whether it goes along.
func (p *Phone) Turn(ctx context.Context, wide bool) error {
	how := "0"
	if wide {
		how = "1"
	}
	_, err := adb(ctx, 30*time.Second, "shell", "wm user-rotation lock "+how)
	return err
}
