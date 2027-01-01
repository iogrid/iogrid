package computer

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The file with the name servers is ours while the VPN is on, and then it is again what it was: a file, a link, or none.
func TestTheFileWithTheNameServers(t *testing.T) {
	const theirs = "# of the network\nnameserver 192.168.1.1\n"
	for what, make := range map[string]func(string) error{
		"a file":         func(path string) error { return os.WriteFile(path, []byte(theirs), 0o640) },
		"a link":         func(path string) error { return os.Symlink("somewhere", path) },
		"a link to none": func(path string) error { return os.Symlink("nowhere", path) },
		"none":           func(string) error { return nil },
	} {
		t.Run(what, func(t *testing.T) {
			dir := t.TempDir()
			n := namesAt(dir+"/resolv.conf", func() bool { return false })
			if err := os.WriteFile(dir+"/somewhere", []byte(theirs), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := make(n.conf); err != nil {
				t.Fatal(err)
			}
			before := look(t, dir)
			check := func(when string) {
				t.Helper()
				if got := look(t, dir); got != before {
					t.Errorf("%s: %s, was %s", when, got, before)
				}
			}
			for range 2 { // the second time it is the next start that finds it
				for range 2 {
					if err := n.write(); err != nil {
						t.Fatal(err)
					}
				}
				if text, _ := os.ReadFile(n.conf); string(text) != nameHeader+"\nnameserver 1.1.1.1\nnameserver 1.0.0.1\n" {
					t.Errorf("%s", text)
				}
				for range 2 {
					if err := n.back(); err != nil {
						t.Fatal(err)
					}
					check("back")
				}
			}
			// It ended between the two steps.
			if err := os.WriteFile(n.aside, []byte(nameHeader), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := n.back(); err != nil {
				t.Fatal(err)
			}
			check("half done")
			// Somebody writes a newer one while the VPN is on. That one stays.
			if err := n.write(); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(n.conf); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(n.conf, []byte("nameserver 192.168.2.1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			newer := look(t, dir)
			if err := n.back(); err != nil {
				t.Fatal(err)
			}
			if text, _ := os.ReadFile(n.conf); string(text) != "nameserver 192.168.2.1\n" || isThere(n.aside) {
				t.Errorf("the newer one: %s, was %s", look(t, dir), newer)
			}
		})
	}
}

// After a power cut our file can be there without what was in it, or be missing.
func TestTheNamesAfterAPowerCut(t *testing.T) {
	const theirs = "# by hand\nnameserver 192.168.1.1\n"
	for what, cut := range map[string]func(string) error{
		"empty":   func(path string) error { return os.Truncate(path, 0) },
		"zeros":   func(path string) error { return os.WriteFile(path, make([]byte, 200), 0o644) },
		"missing": os.Remove,
	} {
		for _, isOnFirst := range []bool{false, true} {
			n := namesAt(t.TempDir()+"/resolv.conf", func() bool { return false })
			ok(t, os.WriteFile(n.conf, []byte(theirs), 0o644))
			ok(t, n.write())
			ok(t, cut(n.conf))
			if isOnFirst {
				ok(t, n.write())
			}
			ok(t, n.back())
			if text, _ := os.ReadFile(n.conf); string(text) != theirs {
				t.Errorf("%s: what the person had is gone, and there is %q", what, text)
			}
		}
	}
}

// Nobody knows what was there. Our name servers are better than none, and the service says it once.
func TestTheNamesAreLost(t *testing.T) {
	n := namesAt(t.TempDir()+"/resolv.conf", func() bool { return false })
	ok(t, writeOurs(n.conf, nameHeader))
	if n.back() == nil {
		t.Error("it says nothing")
	}
	ok(t, n.back())
	if isOurFile(n.conf) || len(asked(n.conf)) != 2 {
		t.Error(look(t, filepath.Dir(n.conf)))
	}
}

// openconnect (vpnc-script) and Tailscale keep the file that they find and write their own. When they end, they put back
// what they have kept if theirs is still there, and throw it away if it is not. In whatever order the two go on and off:
// whoever is on has the names, and in the end the person has what they had.
func TestTheNamesBesideAnotherVPN(t *testing.T) {
	const theirs, others = "# by hand\nnameserver 192.168.1.1\n", "#@VPNC_GENERATED@\nnameserver 10.1.1.1\n"
	for _, order := range []string{"on other-on off other-off", "on other-on other-off off", "on other-on off on other-off off",
		"on other-on off on off other-off", "on other-on off other-off on off", "other-on on off other-off"} {
		for _, isLink := range []bool{false, true} {
			t.Run(fmt.Sprint(order, isLink), func(t *testing.T) {
				dir, isOn, isOther, kept := t.TempDir(), false, false, []byte(nil)
				n := namesAt(dir+"/resolv.conf", func() bool { return isOther })
				if isLink {
					ok(t, errors.Join(os.WriteFile(dir+"/somewhere", []byte(theirs), 0o644), os.Symlink("somewhere", n.conf)))
				} else {
					ok(t, os.WriteFile(n.conf, []byte(theirs), 0o644))
				}
				before := look(t, dir)
				for _, step := range strings.Fields(order) {
					switch step {
					case "on":
						isOn = true
					case "off":
						isOn = false
					case "other-on":
						var err error
						kept, err = os.ReadFile(n.conf)
						ok(t, errors.Join(err, os.WriteFile(n.conf, []byte(others), 0o644)))
						isOther = true
					case "other-off":
						if text, _ := os.ReadFile(n.conf); string(text) == others {
							ok(t, os.WriteFile(n.conf, kept, 0o644))
						}
						isOther = false
					}
					for range 2 { // as the service looks every few seconds
						if isOn {
							ok(t, n.write())
						} else {
							ok(t, n.back())
						}
					}
					text, _ := os.ReadFile(n.conf)
					switch {
					case isOn != isOurFile(n.conf):
						t.Fatalf("%s: %s", step, text)
					case !isOn && isOther && string(text) != others:
						t.Fatalf("%s: the other one has lost its names: %s", step, text)
					case !isOn && !isOther && look(t, dir) != before:
						t.Fatalf("%s: %s, was %s", step, look(t, dir), before)
					}
				}
			})
		}
	}
}

// Every order of up to six steps: our VPN, or its end without a word; another VPN that keeps the file and puts it back; one
// that leaves it alone; and the program of the network, which writes a new file in another network. When all are off the
// person needs the name servers of the network of now.
func TestTheNamesInAnyOrder(t *testing.T) {
	const others = "#@VPNC_GENERATED@\nnameserver 10.1.1.1\n"
	count, wrong := 0, 0
	root, err := os.MkdirTemp("/dev/shm", "names") // a disk takes more than a minute
	if err != nil {
		root = t.TempDir()
	}
	defer func() { _ = os.RemoveAll(root) }()
	try := func(order []string) {
		count++
		dir, network, kept := filepath.Join(root, fmt.Sprint(count)), 0, []byte(nil)
		ok(t, os.Mkdir(dir, 0o755))
		defer func() { ok(t, os.RemoveAll(dir)) }()
		now := func() []byte {
			return fmt.Appendf(nil, "# Generated by NetworkManager\n# network %d\nnameserver 192.168.%d.1\n", network, network)
		}
		is := map[string]bool{}
		n := namesAt(dir+"/resolv.conf", func() bool { return is["other"] || is["quiet"] })
		text := func() string { b, _ := os.ReadFile(n.conf); return string(b) }
		ok(t, os.WriteFile(n.conf, now(), 0o644))
		for _, step := range order {
			who, what, _ := strings.Cut(step, " ")
			if what != "" {
				is[who] = what == "on"
			}
			switch step {
			case "killed": // the next start takes back what has stayed
				ok(t, n.back())
			case "other on":
				kept = []byte(text())
				ok(t, os.WriteFile(n.conf, []byte(others), 0o644))
			case "other off":
				if text() == others {
					ok(t, os.WriteFile(n.conf, kept, 0o644))
				}
			case "network":
				network++
				ok(t, os.WriteFile(n.conf, now(), 0o644))
			}
			for range 2 { // as the service looks every few seconds
				if is["ours"] {
					ok(t, n.write())
				} else {
					ok(t, n.back())
				}
			}
		}
		// What the other VPN itself puts back or leaves behind when it goes off first is not in our hands.
		if got := text(); !is["ours"] && !is["other"] && !is["quiet"] && got != string(now()) && got != others {
			if wrong++; wrong <= 5 {
				t.Errorf("%s: %q", strings.Join(order, ", "), got)
			}
		}
	}
	var further func(order []string, is map[string]bool)
	further = func(order []string, is map[string]bool) {
		if len(order) > 0 {
			try(order)
		}
		if len(order) == 6 {
			return
		}
		for _, who := range []string{"ours", "other", "quiet"} {
			now := maps.Clone(is)
			now[who] = !is[who]
			further(append(slices.Clone(order), who+map[bool]string{true: " on", false: " off"}[now[who]]), now)
		}
		if is["ours"] {
			further(append(slices.Clone(order), "killed"), is)
		}
		if len(order) > 0 {
			further(append(slices.Clone(order), "network"), is)
		}
	}
	further(nil, map[string]bool{})
	t.Logf("%d orders, %d wrong", count, wrong)
}

// What the disk holds some seconds after "on" is what a power cut leaves. The system writes the names of the files first,
// and what is in them later.
func TestAPowerCutOnLinux(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only as root, on a disk of its own")
	}
	if _, err := exec.LookPath("mkfs.ext4"); err != nil {
		t.Skip(err)
	}
	const theirs = "# by hand\nnameserver 192.168.1.1\n"
	dir := t.TempDir()
	do := func(c ...string) {
		t.Helper()
		if said, err := exec.Command(c[0], c[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v: %s", c, err, said)
		}
	}
	ok(t, errors.Join(os.Mkdir(dir+"/now", 0o755), os.Mkdir(dir+"/then", 0o755)))
	do("truncate", "-s", "64M", dir+"/disk")
	do("mkfs.ext4", "-q", "-F", dir+"/disk")
	do("mount", "-o", "loop", dir+"/disk", dir+"/now")
	defer do("umount", dir+"/now")
	n := namesAt(dir+"/now/resolv.conf", func() bool { return false })
	ok(t, os.WriteFile(n.conf, []byte(theirs), 0o644))
	do("sync")
	ok(t, n.write())
	const copies = 12
	for i := range copies {
		do("cp", "--sparse=always", dir+"/disk", fmt.Sprint(dir, "/copy", i))
		time.Sleep(1500 * time.Millisecond)
	}
	for i := range copies {
		do("mount", "-o", "loop", fmt.Sprint(dir, "/copy", i), dir+"/then")
		n := namesAt(dir+"/then/resolv.conf", n.beside)
		found, _ := os.ReadFile(n.conf)
		isBroken := len(asked(n.conf)) == 0 // the computer starts with it, before we do
		err := n.back()
		if text, _ := os.ReadFile(n.conf); err != nil || isBroken || string(text) != theirs {
			t.Errorf("a power cut %.1f s after on leaves %q, and the next start makes %q of it: %v", float64(i)*1.5, found, text, err)
		}
		do("umount", dir+"/then")
	}
}

// look says what there is in a folder, without what we lay aside.
func look(t *testing.T, dir string) string {
	t.Helper()
	all, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	said := ""
	for _, one := range all {
		i, err := one.Info()
		if err != nil {
			t.Fatal(err)
		}
		leads, _ := os.Readlink(filepath.Join(dir, one.Name()))
		text, _ := os.ReadFile(filepath.Join(dir, one.Name()))
		said += one.Name() + " " + i.Mode().String() + " " + leads + " " + string(text) + "; "
	}
	return said
}

func TestWhoTheFileAsks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "resolv.conf")
	for text, want := range map[string]bool{
		"nameserver 127.0.0.53\noptions edns0 trust-ad\nsearch .\n": true,
		"# nameserver 192.168.1.1\nnameserver 127.0.0.53\n":         true,
		"nameserver 192.168.1.1\n":                                  false, // the list that programs may ask past it
		"nameserver 127.0.0.53\nnameserver 192.168.1.1\n":           false,
		"nameserver 127.0.0.1\n":                                    false, // another one of this computer
		"":                                                          false,
	} {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := asksResolved(path); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
	if asksResolved(path + "-none") {
		t.Error("there is no file")
	}
}
