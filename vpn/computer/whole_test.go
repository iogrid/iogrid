package computer

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// whole is a computer with the VPN of this version, and a place where the package of the whole ioGrid has that one.
func (s *shop) whole(own, version string, inside map[string]string) *Whole {
	s.offer(version, nil)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files["/v"+version+"/iogrid.pkg"] = packed(inside)
	delete(s.files, "/v"+version+"/"+packageName)
	return &Whole{s.updates, own}
}

func wholeSays(version string) map[string]string {
	return map[string]string{theWhole.program: "#!/bin/sh\necho 'iogridd " + version + " (abc1234)'\n", theWhole.app + "/Contents/Info.plist": version}
}

func TestTheWholeIoGridComesProven(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	w := s.whole("0.1.24", "0.1.25", wholeSays("0.1.25"))
	var shares []float64
	s.free = func(string) (uint64, error) { return 500 << 20, nil }
	file, program, err := w.Fetch(t.Context(), func(share float64) { shares = append(shares, share) })
	if err != nil {
		t.Fatal(err)
	}
	// The installer of the system takes the package, so it has to be there still.
	if file != filepath.Join(s.folder, "iogrid.pkg") || s.has(t, "service/update/iogrid.pkg") == "" {
		t.Error(file)
	}
	if words, code := hear(t.Context(), program, "version"); code != 0 || words != "iogridd 0.1.25 (abc1234)\n" {
		t.Error(words, code)
	}
	if !slices.IsSorted(shares) || len(shares) == 0 || shares[len(shares)-1] != 1 {
		t.Error("how far it was:", shares)
	}
	asked := s.has(t, "kit/asked")
	for _, name := range []string{"org.iogrid.daemon", "org.iogrid.statusbar"} {
		if !strings.Contains(asked, "-R="+onlyOurs(name, shopTeam)) {
			t.Errorf("nobody has asked for %s: %s", name, asked)
		}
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

// The list of the newest version may be behind: the same app is on this Mac already, in a newer version.
func TestTheWholeIoGridIsNeverOlderThanTheVPN(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	w := s.whole("0.1.25", "0.1.25", wholeSays("0.1.25"))
	s.mu.Lock()
	s.files["/latest/"+listName] = []byte(`{"version":"0.1.24"}`)
	s.mu.Unlock()
	if _, program, err := w.Fetch(t.Context(), func(float64) {}); err != nil || !strings.Contains(s.has(t, "kit/asked"), program) {
		t.Error(program, err)
	}
}

func TestNothingComesWithoutOurSignature(t *testing.T) {
	t.Parallel()
	const version = "0.1.25"
	for name, one := range map[string]struct {
		do   func(t *testing.T, s *shop, w *Whole)
		kind error
		no   string
	}{
		"a program without keys": {func(_ *testing.T, s *shop, _ *Whole) { s.keys = nil }, ErrNotSigned, "built without our keys"},
		"without our team":       {func(_ *testing.T, s *shop, _ *Whole) { s.team = "" }, ErrNotSigned, "built without our keys"},
		"a program of somebody":  {func(_ *testing.T, _ *shop, w *Whole) { w.own = "dev" }, ErrNotSigned, "built without our keys"},
		"no list with our signature yet": {func(_ *testing.T, s *shop, _ *Whole) {
			delete(s.files, "/v"+version+"/"+listName+".sig")
		}, ErrNotSigned, "answers 404 for /v0.1.25/iogridd.json.sig"},
		"another signature": {func(t *testing.T, s *shop, _ *Whole) {
			_, other := newKey(t)
			s.files["/v"+version+"/"+listName+".sig"] = []byte(signed(other, string(s.files["/v"+version+"/"+listName])))
		}, ErrNotSigned, "its list is not signed by us"},
		"no package": {func(_ *testing.T, s *shop, _ *Whole) { delete(s.files, "/v"+version+"/iogrid.pkg") }, ErrNotSigned, "answers 404"},
		"Apple has not seen it": {func(t *testing.T, s *shop, _ *Whole) {
			s.put(t, "kit/said", saidUnseen)
		}, ErrNotSigned, "the package is not signed by us"},
		"another program in it": {func(t *testing.T, s *shop, _ *Whole) { s.put(t, "kit/strange", "iogridd") }, ErrNotSigned, "org.iogrid.daemon in it is not signed by us"},
		"another app in it":     {func(t *testing.T, s *shop, _ *Whole) { s.put(t, "kit/strange", "iogridd.app") }, ErrNotSigned, "org.iogrid.statusbar in it is not signed by us"},
		"an older program in it": {func(_ *testing.T, s *shop, _ *Whole) {
			s.files["/v"+version+"/iogrid.pkg"] = packed(wholeSays("0.1.2"))
		}, ErrNotSigned, "there is another version in it: iogridd 0.1.2"},
		"no room": {func(_ *testing.T, s *shop, _ *Whole) {
			s.free = func(string) (uint64, error) { return 500<<20 - 1, nil }
		}, ErrNoRoom, "the disk is full"},
		"no internet":       {func(_ *testing.T, s *shop, _ *Whole) { s.from = "http://127.0.0.1:1" }, ErrOffline, "does not answer"},
		"a page of a hotel": {func(_ *testing.T, s *shop, _ *Whole) { s.files["/latest/"+listName] = []byte("<html>") }, ErrOffline, "has no number"},
		"no newest version": {func(_ *testing.T, s *shop, _ *Whole) { delete(s.files, "/latest/"+listName) }, ErrOffline, "answers 404 for /latest/"},
		"it does not unpack": {func(t *testing.T, s *shop, _ *Whole) {
			s.kitFails(t)
		}, nil, "it was not unpacked"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShop(t)
			s.free = func(string) (uint64, error) { return 500 << 20, nil }
			w := s.whole("0.1.24", version, wholeSays(version))
			s.mu.Lock()
			one.do(t, s, w)
			s.mu.Unlock()
			file, program, err := w.Fetch(t.Context(), func(float64) {})
			if file != "" || program != "" || err == nil || !strings.Contains(err.Error(), one.no) {
				t.Fatalf("%q, %q: %v", file, program, err)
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

// Whoever brings a package without an end does not fill the disk. Ours has 15 MB.
func TestAPackageWithoutAnEnd(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	s.offer("0.1.25", says("0.1.25"))
	small := theWhole
	small.most = 10
	_, err := s.get(t.Context(), func() pack { small.name = packageName; return small }(), number3("0.1.25"), func(float64) {})
	if no := notOurs(""); !errors.As(err, &no) || string(no) != "its package is too long" {
		t.Error(err)
	}
	if is, err := os.Stat(filepath.Join(s.folder, packageName)); err != nil || is.Size() > 11 {
		t.Error("so much has come:", is, err)
	}
	var _ http.Handler = s
}
