package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The made-up iPhone of an owner (STAND_IN_OWNER): beside standin_data_test.go it has a home screen, several apps with a folder each, and
// what belongs to the phone itself. An app is opened by a finger only. Which one a zip holds is the word in it.

func isOwners() bool { return os.Getenv("STAND_IN_OWNER") != "" }

const oneOfThem = "com.example.shop"

// idOf is the app in a folder.
func idOf(app string) string {
	if raw, err := os.ReadFile(filepath.Join(app, "id")); err == nil {
		return string(raw)
	}
	return oneOfThem
}

// folderOf is what iOS has given to an app, or to a group of them.
func (d device) folderOf(kind, name string) string {
	all, _ := filepath.Glob(filepath.Join(d.data, "Containers", kind, "*", containerList))
	for _, list := range all {
		if whose, _ := os.ReadFile(list); strings.HasPrefix(string(whose), name+" of ") {
			return filepath.Dir(list)
		}
	}
	return ""
}

func (d device) gives(kind, name string) error {
	if d.folderOf(kind, name) != "" {
		return nil
	}
	at := filepath.Join(d.data, "Containers", kind, strings.ToUpper(something()))
	var all error
	for _, one := range []string{"Documents", "Library/Caches", "Library/Preferences", "tmp"} {
		all = errors.Join(all, os.MkdirAll(filepath.Join(at, one), 0o755))
	}
	return errors.Join(all, os.WriteFile(filepath.Join(at, containerList), []byte(name+" of "+d.data), 0o644))
}

func (d device) programOf(id string) string {
	if id == safari {
		return filepath.Join(runtimeRoot(os.Getenv(standInFolder)), "Applications/MobileSafari.app")
	}
	return filepath.Join(d.data, "Containers/Bundle/Application", strings.ToUpper(id), "Shop.app")
}

// begins is what iOS makes at its first start.
func (d device) begins() error {
	icons := filepath.Join(d.data, "Library/SpringBoard/IconState.plist")
	if _, err := os.Stat(icons); err == nil {
		return d.gives("Data/Application", safari)
	}
	return errors.Join(os.MkdirAll(filepath.Dir(icons), 0o755), os.WriteFile(icons, []byte("the order of iOS"), 0o600),
		os.MkdirAll(filepath.Join(d.data, "Library/Preferences"), 0o755), os.MkdirAll(filepath.Join(d.data, "Media/DCIM"), 0o755),
		d.gives("Data/Application", safari))
}

func (d device) installed() (all []string) {
	folders, _ := filepath.Glob(filepath.Join(d.data, "Containers/Bundle/Application/*/Shop.app"))
	for _, one := range folders {
		all = append(all, idOf(one))
	}
	return all
}

func (d device) removes(id string) error {
	return errors.Join(os.RemoveAll(filepath.Dir(d.programOf(id))), os.RemoveAll(d.folderOf("Data/Application", id)))
}

// ofOwner is what simctl does in place of asked. others: this one is the same for both.
func (d device) ofOwner(args []string) (others bool, err error) {
	switch args[1] {
	case "install":
		id := idOf(args[3])
		if slices.Contains(strings.Fields(os.Getenv("STAND_IN_REFUSES")), id) {
			return false, errors.New("An application bundle was not found at the provided path.")
		}
		at := d.programOf(id)
		return false, errors.Join(os.MkdirAll(at, 0o755), os.WriteFile(filepath.Join(at, "id"), []byte(id), 0o600), d.gives("Data/Application", id), d.gives("Shared/AppGroup", "group.shop"))
	case "get_app_container":
		id, kind := args[3], args[4]
		home := d.folderOf("Data/Application", id)
		if home == "" || kind == "groups" && id == safari {
			return false, errors.New("No such file or directory")
		}
		fmt.Println(map[string]string{"data": home, "app": d.programOf(id), "groups": "group.shop\t" + d.folderOf("Shared/AppGroup", "group.shop")}[kind])
		return false, nil
	case "launch":
		if id := args[len(args)-1]; id != homeScreen {
			return false, fmt.Errorf("nobody but its owner opens %s", id)
		}
		if os.Getenv("STAND_IN_HOMESCREEN") == "later" && os.Mkdir(d.beside("tried"), 0o700) == nil {
			return false, errors.New("not yet")
		}
		return false, d.goesHome()
	}
	return true, nil
}

// board is the program of the home screen, and first the one that all others come from.
func (d device) board() (board, first int) {
	its, _ := d.ofPhone()
	for _, one := range its {
		if strings.HasSuffix(one.command, "/SpringBoard.app/SpringBoard") {
			board = one.pid
		}
	}
	if len(its) > 0 {
		first = its[0].pid
	}
	return board, first
}

func saysIOS(format string, args ...any) error {
	f, err := os.OpenFile(filepath.Join(os.Getenv(standInFolder), "log of iOS at rest"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, `{"eventMessage":%q}`+"\n", fmt.Sprintf(format, args...))
	return errors.Join(err, f.Close())
}

func (d device) front() (id string, pid int) {
	raw, _ := os.ReadFile(d.beside("in front"))
	_, _ = fmt.Sscan(string(raw), &id, &pid)
	return id, pid
}

// comes is a finger on an icon.
func (d device) comes(id string) error {
	pid := 0
	its, _ := d.ofPhone()
	for _, one := range its {
		if one.command == d.programOf(id)+"/Shop" {
			pid = one.pid
		}
	}
	if pid == 0 {
		var err error
		if _, first := d.board(); first != 0 {
			pid, err = d.program(first, d.programOf(id)+"/Shop")
		}
		if err != nil {
			return err
		}
		if err := d.finds(id); err != nil {
			return err
		}
	}
	return errors.Join(os.WriteFile(d.beside("in front"), fmt.Appendf(nil, "%s %d", id, pid), 0o600),
		saysIOS("Application process state changed for %s: <SBApplicationProcessState: 0x600000c0; pid: %d; taskState: Running; visibility: Foreground>", id, pid))
}

// finds is what an app does when it is opened: it signs in when nobody has, and says what there was.
func (d device) finds(id string) error {
	home, shares := d.folderOf("Data/Application", id), filepath.Join(d.folderOf("Shared/AppGroup", "group.shop"), "shares")
	read := func(file string) string {
		raw, err := os.ReadFile(file)
		if err != nil {
			return "NOTHING"
		}
		return string(raw)
	}
	sign, was := filepath.Join(home, "Documents/sign-in"), "SAME"
	if read(sign) == "NOTHING" {
		was = "NEW"
		if err := errors.Join(os.WriteFile(sign, []byte(something()), 0o600), os.WriteFile(filepath.Join(home, "tmp/half"), []byte("half"), 0o600)); err != nil {
			return err
		}
	}
	said := note(fmt.Sprintf("%s: sign-in %s %s, %s, left %s, shared %s", id, was, read(sign), read(d.beside("keychain in use")), read(filepath.Join(home, "Documents/left")), read(shares)))
	return errors.Join(said, os.WriteFile(shares, []byte("of "+id), 0o600))
}

// goesHome: the app in front hears that it leaves, and has some time then.
func (d device) goesHome() error {
	id, pid := d.front()
	if id == "" {
		return nil
	}
	if err := os.Remove(d.beside("in front")); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	rests := exec.Command(self, id, strconv.Itoa(pid))
	rests.Args[0] = "rests"
	return errors.Join(saysIOS("Application process state changed for %s: <SBApplicationProcessState: 0x600000c0; pid: %d; taskState: Running; visibility: Background>", id, pid), rests.Start())
}

func rests(args []string) error {
	d, _ := theDevice()
	long, _ := time.ParseDuration(os.Getenv("STAND_IN_LEAVES"))
	time.Sleep(max(long, 50*time.Millisecond))
	pid, _ := strconv.Atoi(args[1])
	if os.Getenv("STAND_IN_SAFARI") == "app ends" {
		return syscall.Kill(pid, syscall.SIGKILL)
	}
	return errors.Join(os.WriteFile(filepath.Join(d.folderOf("Data/Application", args[0]), "Documents/left"), []byte("in-order"), 0o600), saysIOS("[app<%s((null))>:%d] Suspending task.", args[0], pid))
}

// ordered is an order for the screen program.
func (d device) ordered(order string) error {
	switch {
	case order == "home":
		return d.goesHome()
	case strings.HasPrefix(order, "touch up"):
		if id, _ := d.front(); id != "" {
			return nil
		}
		icon, err := os.ReadFile(d.beside("under the finger"))
		if err != nil {
			return nil
		}
		return errors.Join(os.Remove(d.beside("under the finger")), d.comes(string(icon)))
	}
	return nil
}
