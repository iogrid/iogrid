package computer

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// whole is a computer with the VPN of this version, and a place where the package of the whole ioGrid has that one. There is
// no list of it: none is asked for.
func (s *shop) whole(version string, inside map[string]string) *Whole {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files["/v"+version+"/iogrid.pkg"] = packed(inside)
	s.free = func(string) (uint64, error) { return 500 << 20, nil }
	return &Whole{s.updates, version}
}

func wholeSays(version string) map[string]string {
	return map[string]string{theWhole.program: "#!/bin/sh\necho 'iogridd " + version + " (abc1234)'\n", theWhole.app + "/Contents/Info.plist": version,
		"new/Distribution": "<installer-gui-script/>", itsPapers: papersOf("org.iogrid.daemon", version)}
}

const itsPapers = "new/iogrid-component.pkg/PackageInfo"

// As pkgbuild writes them.
func papersOf(name, version string) string {
	return `<?xml version="1.0" encoding="utf-8"?>
<pkg-info overwrite-permissions="true" relocatable="false" identifier="` + name + `" postinstall-action="none" version="` + version + `" format-version="2" auth="root">
    <payload numberOfFiles="9" installKBytes="40000"/>
</pkg-info>
`
}

func TestTheWholeIoGridComesProven(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	inside := wholeSays("0.1.25")
	inside["new/iogrid-vpn-component.pkg/PackageInfo"] = papersOf("io.iogrid.vpn", "0.1.25") // it may bring the VPN along
	w := s.whole("0.1.25", inside)
	var shares []float64
	file, err := w.Fetch(t.Context(), func(share float64) { shares = append(shares, share) })
	if err != nil {
		t.Fatal(err)
	}
	// The installer of the system takes the package, so it has to be there still.
	if file != filepath.Join(s.folder, "iogrid.pkg") || s.has(t, "service/update/iogrid.pkg") == "" {
		t.Error(file)
	}
	if !slices.IsSorted(shares) || len(shares) == 0 || shares[len(shares)-1] != 1 {
		t.Error("how far it was:", shares)
	}
	asked := s.has(t, "kit/asked")
	for _, what := range []string{"spctl --assess --type install -vv " + file, "-R=" + onlyOurs("org.iogrid.daemon", shopTeam), "-R=" + onlyOurs("org.iogrid.statusbar", shopTeam)} {
		if !strings.Contains(asked, what) {
			t.Errorf("nobody has asked %s: %s", what, asked)
		}
	}
	if got := s.paths(); !slices.Equal(got, []string{"/v0.1.25/iogrid.pkg"}) {
		t.Error("it has asked for", got)
	}
	if is, err := os.Stat(s.folder); err != nil || is.Mode().Perm() != 0o700 {
		t.Error("others can look at it, or change it:", is, err)
	}
	if err := w.Forget(); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(s.folder); err == nil {
		t.Error("it is still there")
	}
}

// Where the owner has switched off the question of macOS, the signature and the yes of Apple count, which pkgutil reads.
func TestAMacThatAsksNothing(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	w := s.whole("0.1.25", wholeSays("0.1.25"))
	s.put(t, "kit/accepts", "iogrid.pkg: accepted\noverride=security disabled\n")
	if _, err := w.Fetch(t.Context(), func(float64) {}); err != nil {
		t.Error(err)
	}
	s.put(t, "kit/said", saidUnseen)
	if _, err := w.Fetch(t.Context(), func(float64) {}); !errors.Is(err, ErrNotSigned) {
		t.Error(err)
	}
}

func TestNothingComesWithoutOurSignature(t *testing.T) {
	t.Parallel()
	const version = "0.1.25"
	with := func(name, text string) func(*testing.T, *shop, *Whole) {
		return func(_ *testing.T, s *shop, _ *Whole) {
			inside := wholeSays(version)
			if inside[name] = text; text == "" {
				delete(inside, name)
			}
			s.files["/v"+version+"/iogrid.pkg"] = packed(inside)
		}
	}
	for name, one := range map[string]struct {
		do   func(t *testing.T, s *shop, w *Whole)
		kind error
		no   string
	}{
		"without our team":      {func(_ *testing.T, s *shop, _ *Whole) { s.team = "" }, ErrNotSigned, "not built for a release"},
		"a program of somebody": {func(_ *testing.T, _ *shop, w *Whole) { w.own = "dev" }, ErrNotSigned, "not built for a release"},
		"no package":            {func(_ *testing.T, s *shop, _ *Whole) { delete(s.files, "/v"+version+"/iogrid.pkg") }, ErrOffline, "answers 404"},
		"Apple has not seen it": {func(t *testing.T, s *shop, _ *Whole) {
			s.put(t, "kit/said", saidUnseen)
		}, ErrNotSigned, "the package is not signed by us"},
		"another team": {func(_ *testing.T, s *shop, _ *Whole) { s.team = "FGHIJ67890" }, ErrNotSigned, "the package is not signed by us"},
		"macOS would not install it": {func(t *testing.T, s *shop, _ *Whole) {
			s.put(t, "kit/accepted", "3")
		}, ErrNotSigned, "macOS would not install the package"},
		"macOS accepts it for another reason": {func(t *testing.T, s *shop, _ *Whole) {
			s.put(t, "kit/accepts", "iogrid.pkg: accepted\nsource=Developer ID\n")
		}, ErrNotSigned, "macOS would not install the package: source=Developer ID"},
		"a name that only looks like it": {func(t *testing.T, s *shop, _ *Whole) {
			s.put(t, "kit/accepts", "source=Notarized Developer ID.pkg: accepted\nsource=Developer ID\n")
		}, ErrNotSigned, "macOS would not install the package"},
		"another program in it": {func(t *testing.T, s *shop, _ *Whole) { s.put(t, "kit/strange", "iogridd") }, ErrNotSigned, "org.iogrid.daemon in it is not signed by us"},
		"another app in it":     {func(t *testing.T, s *shop, _ *Whole) { s.put(t, "kit/strange", "iogridd.app") }, ErrNotSigned, "org.iogrid.statusbar in it is not signed by us"},
		"another package of ours": {with(itsPapers, papersOf("org.iogrid.tools", version)), ErrNotSigned,
			`something else in the package: "org.iogrid.tools" "0.1.25"`},
		"our older package": {with(itsPapers, papersOf("org.iogrid.daemon", "0.1.2")), ErrNotSigned,
			`something else in the package: "org.iogrid.daemon" "0.1.2"`},
		"our newer package": {with(itsPapers, papersOf("org.iogrid.daemon", "0.1.26")), ErrNotSigned,
			`something else in the package: "org.iogrid.daemon" "0.1.26"`},
		"one more in it":     {with("new/more.pkg/PackageInfo", papersOf("com.example.more", version)), ErrNotSigned, `"com.example.more"`},
		"one without a word": {with("new/more.pkg/Bom", "?"), ErrNotSigned, "no papers"},
		"papers of nobody":   {with(itsPapers, "<html>"), ErrNotSigned, "cannot be read"},
		"only the VPN":       {with(itsPapers, papersOf("io.iogrid.vpn", version)), ErrNotSigned, "the whole ioGrid is not in the package"},
		"an older program":   {with(theWhole.program, wholeSays("0.1.2")[theWhole.program]), ErrNotSigned, "there is another version in it: iogridd 0.1.2"},
		"no room": {func(_ *testing.T, s *shop, _ *Whole) {
			s.free = func(string) (uint64, error) { return 500<<20 - 1, nil }
		}, ErrNoRoom, "the disk is full"},
		"no internet":         {func(_ *testing.T, s *shop, _ *Whole) { s.from = "http://127.0.0.1:1" }, ErrOffline, "does not answer"},
		"it does not unpack":  {func(t *testing.T, s *shop, _ *Whole) { s.kitFails(t) }, nil, "it was not unpacked"},
		"a folder in its way": {func(t *testing.T, s *shop, _ *Whole) { s.put(t, "service", "a file") }, nil, "not a directory"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShop(t)
			w := s.whole(version, wholeSays(version))
			s.mu.Lock()
			one.do(t, s, w)
			s.mu.Unlock()
			file, err := w.Fetch(t.Context(), func(float64) {})
			if file != "" || err == nil || !strings.Contains(err.Error(), one.no) {
				t.Fatalf("%q: %v", file, err)
			}
			for _, kind := range []error{ErrNotSigned, ErrNoRoom, ErrOffline} {
				if errors.Is(err, kind) != (kind == one.kind) {
					t.Error(kind, "for", err)
				}
			}
			if strings.Contains(err.Error(), "127.0.0.1") {
				t.Error("there is an address in the log:", err)
			}
		})
	}
}

// As macOS is where Apple does not answer: pkgutil knows of Apple's yes only when somebody has asked whether the package may be
// installed, because that reads the ticket in it.
func TestTheTicketInThePackageCounts(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	w := s.whole("0.1.25", wholeSays("0.1.25"))
	s.put(t, "kit/unseen", saidUnseen)
	s.put(t, "kit/pkgutil", strings.Replace(s.has(t, "kit/pkgutil"), "--check-signature) ",
		`--check-signature) grep -qs "^spctl .*$2" "$here/asked" || exec cat "$here/unseen"; `, 1))
	if _, err := w.Fetch(t.Context(), func(float64) {}); err != nil {
		t.Error(err)
	}
	// The next version of the VPN too, though what spctl answers is not what counts there.
	s.put(t, "kit/accepted", "3")
	s.offer("0.1.23", says("0.1.23"))
	if n, err := s.look(t.Context(), number3("0.1.22")); err != nil || n == nil {
		t.Error(n, err)
	}
}

// Without a yes of macOS nothing is even unpacked.
func TestAPackageStaysClosedUntilItIsProven(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{"kit/said": saidUnseen, "kit/accepted": "3"} {
		s := newShop(t)
		w := s.whole("0.1.25", wholeSays("0.1.25"))
		s.put(t, name, text)
		if _, err := w.Fetch(t.Context(), func(float64) {}); !errors.Is(err, ErrNotSigned) {
			t.Error(name, err)
		}
		if _, err := os.Stat(filepath.Join(s.folder, "new")); err == nil {
			t.Error(name, "and it was unpacked")
		}
	}
}

// Whoever brings a package without an end does not fill the disk. Ours has 15 MB.
func TestAPackageWithoutAnEnd(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	s.offer("0.1.25", says("0.1.25"))
	small := theVPN
	small.most = 10
	_, err := s.get(t.Context(), small, number3("0.1.25"), func(float64) {})
	if no := notOurs(""); !errors.As(err, &no) || string(no) != "its package is too long" {
		t.Error(err)
	}
	if is, err := os.Stat(filepath.Join(s.folder, packageName)); err != nil || is.Size() > 11 {
		t.Error("so much has come:", is, err)
	}
}
