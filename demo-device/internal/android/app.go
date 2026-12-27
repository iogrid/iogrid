package android

import (
	"context"
	"errors"
	"fmt"
	"os"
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
	{"INSTALL_FAILED_UPDATE_INCOMPATIBLE", errOther},
	{"INSTALL_FAILED_VERSION_DOWNGRADE", errors.New("this phone has a later version of the app, and Android does not go back to an earlier one. Give the app at least that versionCode, or open it on a new phone")},
	{"INSTALL_PARSE_FAILED", errors.New("Android cannot read this APK")},
}

var (
	errUnsigned = errors.New("the app is not signed")
	errOther    = errors.New("this phone has the app with another signature, and Android gives the data of an app only to a version with the same one. Sign it with the key of the one before, or open it on a new phone")
)

var (
	installer = regexp.MustCompile(`INSTALL_[A-Z_]+`)
	itsReason = regexp.MustCompile(`Failure \[(INSTALL_[^\n]*?)\]?\s*(\n|$)`) // the whole of what it says
)

// put installs a file, over another version of the same maker, also over a later one.
func put(ctx context.Context, most time.Duration, apk string) error {
	out, wrong, err := command.All(ctx, most, "", "adb", "-s", Serial, "install", "-r", "-t", "-d", apk)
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
	if m := itsReason.FindStringSubmatch(out + "\n" + wrong); m != nil {
		said = fmt.Sprintf("%.300s", m[1])
	}
	for _, r := range refusals {
		if strings.HasPrefix(said, r.name) {
			return fmt.Errorf("%w (%s)", r.err, said)
		}
	}
	if said != "" {
		return fmt.Errorf("the phone does not take this app (%s)", said)
	}
	return fmt.Errorf("the app does not get into the phone: %w: %s", err, command.Tail(wrong+out, 400))
}

// Ours puts our own app into the phone: the sign and the empty home screen. It comes before any other, so no other can have its name.
func (p *Phone) Ours(ctx context.Context) error {
	apk := filepath.Join(p.Programs, ourAPK)
	err := put(ctx, 2*time.Minute, apk)
	if errors.Is(err, errOther) {
		// A phone that is kept has the one of an earlier build of ours, and each build has a key of its own. There is nothing in it to keep.
		if _, err := adb(ctx, time.Minute, "uninstall", ours); err != nil {
			return err
		}
		err = put(ctx, 2*time.Minute, apk)
	}
	return err
}

// Install puts the visitor's app into the phone, or its next version. One that nobody has signed gets a signature here, with a key that is
// made for this phone (Signer).
func (p *Phone) Install(ctx context.Context, apk, work string) (App, error) {
	before, err := p.places(ctx)
	if err != nil {
		return App{}, err
	}
	from := time.Now()
	if err = put(ctx, 5*time.Minute, apk); errors.Is(err, errUnsigned) {
		if apk, err = p.signed(ctx, apk, work); err != nil {
			return App{}, err
		}
		p.Log("nobody has signed the app: it has a signature for this one phone")
		err = put(ctx, 5*time.Minute, apk)
	}
	if err != nil {
		return App{}, err
	}
	p.Log("the app is installed: %.1f s", time.Since(from).Seconds())
	after, err := p.places(ctx)
	if err != nil {
		return App{}, err
	}
	// Android puts each version into a folder with a name of its own. So this is the app, whether an older one was there or not.
	var fresh []string
	for name, place := range after {
		if before[name] != place {
			fresh = append(fresh, name)
		}
	}
	if len(fresh) != 1 {
		return App{}, fmt.Errorf("Android has %d new apps, and it should be one", len(fresh))
	}
	app, err := p.looks(ctx, fresh[0])
	if err != nil && before[fresh[0]] == "" {
		// Nothing of it has run. It goes, because an app that is there already is not looked at again (Bring).
		err = errors.Join(err, p.Remove(context.WithoutCancel(ctx), fresh[0]))
	}
	return app, err
}

// looks says whether an app that is in the phone may be there, and what opens it.
func (p *Phone) looks(ctx context.Context, app string) (App, error) {
	if err := stranger(ctx, app); err != nil {
		return App{}, err
	}
	// It can have several icons: a library for the maker brings its own. The first one is the app's, as for whoever asks Android for
	// "the" start of an app (getLaunchIntentForPackage).
	starts, err := p.who(ctx, icons+" -p "+app)
	if err != nil {
		return App{}, err
	}
	if len(starts) == 0 || packageOf(starts[0]) != app {
		return App{}, errors.New("this app has no screen that an icon opens (an activity with MAIN and LAUNCHER)")
	}
	return App{Package: app, Start: starts[0]}, nil
}

// Named is the app with this name, as its icon opens it. ErrNoActivity: the phone has none, or it has no icon.
func (p *Phone) Named(ctx context.Context, name string) (App, error) {
	if !packageName.MatchString(name) {
		return App{}, ErrNoActivity
	}
	starts, err := p.who(ctx, icons+" -p "+name)
	if err != nil {
		return App{}, err
	}
	if len(starts) == 0 || packageOf(starts[0]) != name {
		return App{}, ErrNoActivity
	}
	return App{Package: name, Start: starts[0]}, nil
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

// places says where each of them lies.
func (p *Phone) places(ctx context.Context) (map[string]string, error) {
	said, err := adb(ctx, time.Minute, "shell", "cmd package list packages -3 -f")
	if err != nil {
		return nil, err
	}
	all := map[string]string{}
	for line := range strings.Lines(said) {
		one, ok := strings.CutPrefix(strings.TrimSpace(line), "package:")
		if at := strings.LastIndex(one, "="); ok && at > 0 && packageName.MatchString(one[at+1:]) { // the folder has some of these, too
			all[one[at+1:]] = one[:at]
		}
	}
	return all, nil
}

func packages(said string) (all []string) {
	for line := range strings.Lines(said) {
		if one, ok := strings.CutPrefix(strings.TrimSpace(line), "package:"); ok && packageName.MatchString(one) {
			all = append(all, one)
		}
	}
	return all
}

// signed makes a copy of an app with a signature. No certificate of anybody has to do with it. Android takes the next version of the app
// only with the same one, so the key goes with the data of a phone that is kept.
func (p *Phone) signed(ctx context.Context, apk, work string) (string, error) {
	key, to := filepath.Join(work, "key-of-this-phone"), filepath.Join(work, "signed.apk")
	const word = "of-this-phone" // it protects nothing: the key is worth nothing outside of this phone
	if p.Signer != nil {
		if err := os.WriteFile(key, p.Signer, 0o600); err != nil {
			return "", err
		}
	} else {
		if _, err := command.Run(ctx, time.Minute, "", "keytool", "-genkeypair", "-keystore", key, "-storepass", word, "-keypass", word,
			"-alias", "demo", "-dname", "CN=demo", "-keyalg", "EC", "-groupname", "secp256r1", "-validity", "18250"); err != nil {
			return "", err
		}
		var err error
		if p.Signer, err = os.ReadFile(key); err != nil {
			return "", err
		}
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
