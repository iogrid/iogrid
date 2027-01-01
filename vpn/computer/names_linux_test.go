package computer

import (
	"os"
	"path/filepath"
	"testing"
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
			n := names{conf: dir + "/resolv.conf", aside: dir + "/aside"}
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
					if err := (&names{conf: n.conf, aside: n.aside}).back(); err != nil {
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
