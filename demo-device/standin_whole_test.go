package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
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

// isTrial: it is the phone of the trial for a real Mac (try/stay), whose app does more, and whose fingers have to find it.
func isTrial() bool { return isOwners() && os.Getenv("STAND_IN_KEEPER") != "" }

// lockedApp is the one that a locked phone has, and that says what it finds.
func lockedApp() string {
	if isTrial() {
		return "io.iogrid.keeper"
	}
	return oneOfThem
}

// iconsBy is plutil for iOS's list of icons. It lies there as JSON, but for a new one that is not converted yet.
func iconsBy(args []string) error {
	file := args[len(args)-1]
	if err := note("plutil " + strings.Join(args, " ")); err != nil {
		return err
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var list map[string]any
	switch {
	case slices.Equal(args[:2], []string{"-convert", "binary1"}):
		if list, err = readPlist(string(raw)); err != nil {
			return err
		}
	case slices.Equal(args[:4], []string{"-convert", "json", "-o", "-"}):
		if !json.Valid(raw) {
			return errors.New("invalid object in plist for destination format")
		}
		if d, _ := theDevice(); isTrial() {
			return json.NewEncoder(os.Stdout).Encode(d.icons(raw))
		}
		_, err = os.Stdout.Write(raw)
		return err
	case len(args) == 6 && slices.Equal(args[:3], []string{"-insert", "iconLists.0", "-string"}) && args[4] == "-append":
		if err := json.Unmarshal(raw, &list); err != nil {
			return err
		}
		pages := list["iconLists"].([]any)
		pages[0] = append(pages[0].([]any), args[3])
	default:
		return fmt.Errorf("plutil %q", args)
	}
	if raw, err = json.Marshal(list); err != nil {
		return err
	}
	return os.WriteFile(file, raw, 0o600)
}

// icons is the home screen: what has no place in the list comes onto the second page, behind what iOS has there itself. While iOS is on, an app
// that is not in the phone has no icon, and gets the place that it has in the list when it comes.
func (d device) icons(raw []byte) map[string]any {
	var list map[string]any
	_ = json.Unmarshal(raw, &list)
	if there := d.installed(); d.isOn() {
		for i, page := range list["iconLists"].([]any) {
			list["iconLists"].([]any)[i] = slices.DeleteFunc(page.([]any), func(icon any) bool {
				app, is := icon.(string)
				return is && !strings.HasPrefix(app, "com.apple.") && !slices.Contains(there, app)
			})
		}
	}
	second := []any{"com.apple.Fitness", map[string]any{"displayName": "Utilities"}, "com.apple.Preview"}
	for _, id := range d.installed() {
		if !strings.Contains(string(raw), `"`+id+`"`) {
			second = append(second, id)
		}
	}
	list["iconLists"] = append(list["iconLists"].([]any), second)
	return list
}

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
	icons := filepath.Join(d.data, iconList)
	if _, err := os.Stat(icons); err != nil {
		if err := errors.Join(os.MkdirAll(filepath.Dir(icons), 0o755), os.WriteFile(icons, []byte("the order of iOS"), 0o600)); err != nil {
			return err
		}
	}
	if err := d.keepsPlaces(icons, filepath.Join(d.data, iconsToCome)); err != nil {
		return err
	}
	return errors.Join(os.MkdirAll(filepath.Join(d.data, "Library/Preferences"), 0o755), os.MkdirAll(filepath.Join(d.data, "Media/DCIM"), 0o755),
		d.gives("Data/Application", safari))
}

// keepsPlaces is what iOS does at its start with the places of apps that are not there: it notes them. With a note of before it does not, and
// they lose them.
func (d device) keepsPlaces(icons, note string) error {
	raw, err := os.ReadFile(icons)
	if err != nil {
		return err
	}
	var list map[string]any
	if json.Unmarshal(raw, &list) != nil { // not one of ours
		return nil
	}
	if _, err := os.Stat(note); err != nil {
		return os.WriteFile(note, raw, 0o600)
	}
	there := d.installed()
	for i, page := range list["iconLists"].([]any) {
		list["iconLists"].([]any)[i] = slices.DeleteFunc(page.([]any), func(icon any) bool {
			app, is := icon.(string)
			return is && strings.Contains(app, ".") && !strings.HasPrefix(app, "com.apple.") && !slices.Contains(there, app)
		})
	}
	if raw, err = json.Marshal(list); err != nil {
		return err
	}
	return os.WriteFile(icons, raw, 0o600)
}

func (d device) installed() (all []string) {
	folders, _ := filepath.Glob(filepath.Join(d.data, "Containers/Bundle/Application/*/Shop.app"))
	for _, one := range folders {
		all = append(all, idOf(one))
	}
	return all
}

func (d device) removes(id string) error {
	list := filepath.Join(d.data, iconList)
	raw, err := os.ReadFile(list)
	if err == nil { // its icon goes with it
		err = os.WriteFile(list, []byte(strings.NewReplacer(`,"`+id+`"`, "", `"`+id+`",`, "").Replace(string(raw))), 0o600)
	}
	return errors.Join(err, os.RemoveAll(filepath.Dir(d.programOf(id))), os.RemoveAll(d.folderOf("Data/Application", id)))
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
		return false, errors.Join(os.MkdirAll(at, 0o755), os.WriteFile(filepath.Join(at, "id"), []byte(id), 0o600), d.gives("Data/Application", id), d.gives("Shared/AppGroup", "group.shop"),
			d.isAsked())
	case "get_app_container":
		id, kind := args[3], args[4]
		home := d.folderOf("Data/Application", id)
		if home == "" || kind == "groups" && id == safari {
			return false, errors.New("No such file or directory")
		}
		fmt.Println(map[string]string{"data": home, "app": d.programOf(id), "groups": "group.shop\t" + d.folderOf("Shared/AppGroup", "group.shop")}[kind])
		return false, nil
	case "uninstall":
		return false, d.removes(args[3])
	case "ui":
		look := filepath.Join(d.data, "Library/Preferences/look.plist")
		if len(args) > 4 {
			return false, os.WriteFile(look, []byte(args[4]), 0o600)
		}
		is, err := os.ReadFile(look)
		if err != nil {
			is = []byte("light")
		}
		fmt.Println(string(is))
		return false, nil
	case "launch":
		_, notAsked := os.Stat(d.beside("asked for"))
		if os.Getenv("STAND_IN_SCREEN") == "rests" { // the trial with a program, in which apps open by their names
			notAsked = nil
		}
		if id := args[len(args)-1]; isTrial() && id == "io.iogrid.second" {
			return false, d.comes(id)
		} else if id == "com.apple.Preferences" && notAsked == nil { // iOS's own app has no window here
			return false, d.goesHome()
		} else if id != homeScreen && isTrial() && notAsked != nil {
			// Locked to it. One that runs only comes to the front.
			return id != lockedApp() || !slices.ContainsFunc(d.programs(), func(one process) bool { return one.command == itsProgram() }), nil
		} else if id != homeScreen {
			if notAsked != nil {
				return false, fmt.Errorf("nobody but its owner opens %s", id)
			}
			if _, err := os.Stat(d.programOf(id)); err != nil {
				return false, errors.New("An error was encountered processing the command (domain=FBSOpenApplicationServiceErrorDomain, code=4)")
			}
			if err := d.comes(id); err != nil {
				return false, err
			}
			_, pid := d.front()
			fmt.Printf("%s: %d\n", id, pid)
			return false, nil
		}
		if os.Getenv("STAND_IN_HOMESCREEN") == "later" && os.Mkdir(d.beside("tried"), 0o700) == nil {
			return false, errors.New("not yet")
		}
		if os.Getenv("STAND_IN_WINDOWS") != "" {
			return false, os.MkdirAll(d.beside("aside"), 0o700)
		}
		return false, d.goesHome()
	}
	return true, nil
}

// pressed is the button Home. With STAND_IN_WINDOWS the app lies in a window as on an iPad: the first time that moves it aside, where it goes on,
// and the second time it leaves the glass. Whoever opens the home screen only moves it aside.
func (d device) pressed() error {
	if id, _ := d.front(); id != "" && os.Getenv("STAND_IN_WINDOWS") != "" && os.Mkdir(d.beside("aside"), 0o700) == nil {
		return nil
	}
	return d.goesHome()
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
	if was, _ := d.front(); was != "" && was != id {
		if err := d.goesHome(); err != nil {
			return err
		}
	}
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
	return errors.Join(os.RemoveAll(d.beside("aside")), os.WriteFile(d.beside("in front"), fmt.Appendf(nil, "%s %d", id, pid), 0o600),
		saysIOS("Application process state changed for %s: <SBApplicationProcessState: 0x600000c0; pid: %d; taskState: Running; visibility: Foreground>", id, pid))
}

// finds is what an app does when it is opened: it signs in when nobody has, and says what there was.
func (d device) finds(id string) error {
	if isTrial() && id == lockedApp() {
		return d.keeper()
	}
	home, shares := d.folderOf("Data/Application", id), filepath.Join(d.folderOf("Shared/AppGroup", "group.shop"), "shares")
	read := func(file string) string {
		raw, err := os.ReadFile(file)
		if err != nil {
			return "NOTHING"
		}
		return string(raw)
	}
	if isTrial() { // the second app says what the trial wants to know of it
		has, _ := readPlist(read(filepath.Join(home, "Library/Preferences", id+".plist")))
		if err := os.WriteFile(filepath.Join(home, "Library/Caches/said.txt"), fmt.Appendf(nil, "found setting=%v\n", has["touches"]), 0o600); err != nil {
			return err
		}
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
		return kills(pid)
	}
	what, documents := []byte("in-order"), filepath.Join(d.folderOf("Data/Application", args[0]), "Documents")
	var all error
	if isTrial() {
		if what, all = os.ReadFile(filepath.Join(documents, "touches")); all != nil { // nobody has touched it
			return saysIOS("[app<%s((null))>:%d] Suspending task.", args[0], pid)
		}
		all = os.WriteFile(filepath.Join(documents, "asked"), what, 0o600)
	}
	return errors.Join(all, os.WriteFile(filepath.Join(documents, "left"), what, 0o600), saysIOS("[app<%s((null))>:%d] Suspending task.", args[0], pid))
}

// ordered is an order for the screen program.
func (d device) ordered(order string) error {
	if isTrial() {
		return d.touched(order)
	}
	switch {
	case order == "home":
		return d.pressed()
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

// touched is ordered in the trial: where the finger is counts.
func (d device) touched(order string) error {
	var phase string
	var id int
	var x, y, fromX, fromY float64
	page, _ := os.ReadFile(d.beside("page"))
	turns := func(to string) error { return os.WriteFile(d.beside("page"), []byte(to), 0o600) }
	if order == "home" {
		if front, _ := d.front(); front != "" {
			return d.goesHome()
		}
		return turns("0")
	}
	if n, _ := fmt.Sscanf(order, "touch %s %d %f %f", &phase, &id, &x, &y); n != 4 {
		return nil
	}
	if phase == "down" {
		return os.WriteFile(d.beside("finger"), fmt.Appendf(nil, "%f %f", x, y), 0o600)
	}
	if phase != "up" {
		return nil
	}
	from, _ := os.ReadFile(d.beside("finger"))
	_, _ = fmt.Sscan(string(from), &fromX, &fromY)
	locked := slices.ContainsFunc(d.programs(), func(one process) bool { return one.command == itsProgram() })
	front, _ := d.front()
	switch {
	case locked || front == lockedApp() && (fromY < 0.98 || y > 0.8):
		return d.touches()
	case front != "" && fromY >= 0.98:
		return d.goesHome()
	case front != "":
		return nil
	case fromX-x > 0.5:
		return turns("1")
	}
	column, row := (x-0.155)/0.2298, (y-0.14)/0.1143
	at := int(math.Round(row))*4 + int(math.Round(column))
	raw, err := os.ReadFile(filepath.Join(d.data, iconList))
	if err != nil {
		return err
	}
	turned, _ := strconv.Atoi(string(page))
	if all := d.icons(raw)["iconLists"].([]any)[turned].([]any); at >= 0 && at < len(all) {
		if app, ok := all[at].(string); ok && slices.Contains(d.installed(), app) {
			return d.comes(app)
		}
	}
	return nil
}

// kills ends one program, and refuses the numbers that mean many: 0 is the whole group of the tests, 1 the first program.
func kills(pid int) error {
	if pid <= 1 {
		return fmt.Errorf("%d is no program to end", pid)
	}
	return syscall.Kill(pid, syscall.SIGKILL)
}
