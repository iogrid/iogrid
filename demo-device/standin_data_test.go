package main

import (
	"cmp"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The data of the made-up iPhone, for a phone that stays. As on a Mac it lies in the folder of the device, iOS holds the keychain open from
// its start on, writes the settings of an app down later, and gives an app new folders in each phone. STAND_IN_DATA is that folder;
// without it nothing of this is there. What the app finds when it is opened stands in the calls.

type device struct{ data string }

func theDevice() (d device, is bool) {
	data := os.Getenv("STAND_IN_DATA")
	return device{data}, data != ""
}

// beside is a file about the phone that is not one of its own.
func (d device) beside(name string) string { return filepath.Join(filepath.Dir(d.data), name) }

const keychainFile = "Library/Keychains/keychain-2-debug.db"

func something() string { return strings.ToLower(rand.Text()[:12]) }

func (d device) isOn() bool {
	_, err := os.Stat(d.beside("on"))
	return err == nil
}

// asked is what simctl does with the phone beside what xcrun does already.
func (d device) asked(args []string) error {
	on := d.isOn()
	if on && isOwners() {
		if others, err := d.ofOwner(args); !others {
			return err
		}
	}
	switch args[1] {
	case "boot":
		if on {
			return errors.New("Unable to boot device in current state: Booted")
		}
		return d.boot()
	case "shutdown":
		if os.Getenv("STAND_IN_SHUTDOWN") == "no" {
			return nil
		}
		if !on {
			return errors.New("Unable to shutdown device in current state: Shutdown")
		}
		return d.shutdown()
	case "erase":
		if on {
			return errors.New("Unable to erase contents and settings in current state: Booted")
		}
		return os.RemoveAll(d.data)
	case "install":
		if !on {
			return errors.New("Unable to lookup in current state: Shutdown")
		}
		return d.install()
	case "get_app_container":
		if !on {
			return errors.New("An error was encountered processing the command (domain=com.apple.CoreSimulator.SimError, code=405)")
		}
		return d.says(args[4])
	case "launch":
		if !on {
			return errors.New("Unable to lookup in current state: Shutdown")
		}
		if args[len(args)-1] != safari {
			return d.opens()
		}
		if os.Getenv("STAND_IN_SAFARI") == "no" && d.hasApp() {
			return errors.New("it does not open")
		}
		if os.Getenv("STAND_IN_SAFARI") == "later" && d.hasApp() && os.Mkdir(d.beside("tried"), 0o700) == nil {
			return errors.New("not yet")
		}
		return d.beginsToLeave()
	case "terminate":
		for _, one := range d.programs() {
			if strings.HasPrefix(one.command, itsProgram()) {
				_ = syscall.Kill(one.pid, syscall.SIGKILL)
			}
		}
	}
	return nil
}

func (d device) boot() error {
	if long, _ := time.ParseDuration(os.Getenv("STAND_IN_BOOTS")); long > 0 && os.Mkdir(filepath.Join(os.Getenv(standInFolder), "has started"), 0o700) == nil {
		time.Sleep(long)
	}
	chain := filepath.Join(d.data, keychainFile)
	if _, err := os.Stat(chain); err != nil {
		if err := errors.Join(os.MkdirAll(filepath.Dir(chain), 0o700), os.WriteFile(chain, []byte("keys-"+something()), 0o600)); err != nil {
			return err
		}
	}
	keys, err := os.ReadFile(chain)
	if err != nil {
		return err
	}
	iOS := runtimeRoot(os.Getenv(standInFolder))
	other, c := d.program(1, "/iOS/launchd_sim /Devices/SIXTEEN/data/var/run/launchd_bootstrap.plist")
	first, err := d.program(1, "/iOS/launchd_sim "+d.data+"/var/run/launchd_bootstrap.plist")
	if err != nil {
		return err
	}
	board, err := d.program(first, iOS+"/System/Library/CoreServices/SpringBoard.app/SpringBoard")
	if err != nil {
		return err
	}
	_, a := d.program(board, "/of/that/one")
	b := errors.Join(os.RemoveAll(d.beside("settings in memory")), d.keepsSettings(first))
	_, e := d.program(other, iOS+"/System/Library/CoreServices/SpringBoard.app/SpringBoard of another phone")
	at := os.WriteFile(d.beside("ran at"), []byte(time.Now().Format(time.RFC3339Nano)), 0o600)
	if isOwners() {
		e = errors.Join(e, d.begins())
	}
	return errors.Join(a, b, c, e, at, os.WriteFile(d.beside("keychain in use"), keys, 0o600), os.WriteFile(d.beside("on"), nil, 0o600))
}

// program starts one that only waits, and lists it for ps.
func (d device) program(parent int, command string) (pid int, err error) {
	waits := exec.Command("sleep", "600")
	if err := waits.Start(); err != nil {
		return 0, err
	}
	return waits.Process.Pid, d.lists(waits.Process.Pid, parent, command)
}

// keepsSettings starts the program that has them in its memory. What it writes down stands in settingsKeeper.
func (d device) keepsSettings(parent int) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	keeps := exec.Command(self)
	keeps.Args[0] = "settings"
	if out, err := keeps.StdoutPipe(); err != nil {
		return err
	} else if err := keeps.Start(); err != nil {
		return err
	} else if _, err := out.Read(make([]byte, 1)); err != nil {
		return err
	}
	go func() { _ = keeps.Wait() }() // else it is still there after its end, when a test has started it
	return d.lists(keeps.Process.Pid, parent, runtimeRoot(os.Getenv(standInFolder))+"/usr/sbin/cfprefsd agent")
}

// settingsKeeper writes the settings down when it is told to end, as the one of iOS. One that has just started takes its time for that.
func settingsKeeper([]string) error {
	from := time.Now()
	told := make(chan os.Signal, 1)
	signal.Notify(told, syscall.SIGTERM)
	fmt.Print("+") // from here on it can be told
	d, _ := theDevice()
	for told != nil {
		select {
		case <-told:
			told = nil
		case <-time.After(50 * time.Millisecond): // and by itself some time after an app has made one
			if time.Since(from) > time.Minute {
				return nil
			}
			info, err := os.Stat(d.beside("settings in memory"))
			if err == nil && time.Since(info.ModTime()) > 900*time.Millisecond && os.Getenv("STAND_IN_SETTINGS") == "" {
				_ = d.writesSettings()
			}
		}
	}
	time.Sleep(max(300*time.Millisecond, 400*time.Millisecond-time.Since(from))) // nobody may take the data before it has written
	if os.Getenv("STAND_IN_SETTINGS") == "slow" {
		time.Sleep(time.Minute)
	}
	if os.Getenv("STAND_IN_SETTINGS") == "forgets" {
		return nil
	}
	return d.writesSettings()
}

// leftover is the keeper of settings of a phone whose launchd was killed: it writes the old ones, and makes their folder when it is not there.
func leftover(args []string) error {
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(200 * time.Microsecond) {
		_ = errors.Join(os.MkdirAll(args[0], 0o700), os.WriteFile(filepath.Join(args[0], "look.plist"), []byte("of the phone before"), 0o600))
	}
	return nil
}

// hasLeft starts it, and lists it for ps.
func (d device) hasLeft() (pid int, err error) {
	self, err := os.Executable()
	if err != nil {
		return 0, err
	}
	left := exec.Command(self, filepath.Join(d.data, "Library/Preferences"))
	left.Args[0] = "leftover"
	if err := left.Start(); err != nil {
		return 0, err
	}
	go func() { _ = left.Wait() }()
	return left.Process.Pid, d.lists(left.Process.Pid, 1, runtimeRoot(os.Getenv(standInFolder))+"/usr/sbin/cfprefsd agent")
}

// saysSettings is what iOS answers for a file without its ending: what it has in its memory, for the app or a shared folder.
func (d device) saysSettings(file string) error {
	if has, err := os.ReadFile(d.hasRead(filepath.Base(file))); err == nil {
		fmt.Print(string(has))
		return nil
	}
	home, groups := d.containers()
	folder, memory, answer := home, "settings in memory", os.Getenv("STAND_IN_ANSWER")
	if name := filepath.Base(file); name != "com.example.shop" {
		i := slices.IndexFunc(groups, func(one [2]string) bool { return one[0] == name })
		if i < 0 {
			return errors.New("Domain " + file + " does not exist")
		}
		folder, memory = groups[i][1], "settings of "+name
		if answer != "late" {
			answer = ""
		}
	}
	if filepath.Dir(file) != filepath.Join(folder, "Library/Preferences") {
		return errors.New("Domain " + file + " does not exist")
	}
	if d.settingsProgram() == 0 {
		return errors.New("nobody has them in his memory any more")
	}
	switch answer {
	case "":
		has, err := os.ReadFile(d.beside(memory))
		fmt.Print(string(has))
		return err
	case "late":
		time.Sleep(time.Minute)
		return nil
	default:
		fmt.Print(answer)
		return nil
	}
}

// settingsProgram is the one that has them in its memory.
func (d device) settingsProgram() int {
	its, _ := d.ofPhone()
	for _, one := range its {
		if keepsSettings(one.command) && alive(one.pid) {
			return one.pid
		}
	}
	return 0
}

// hasRead is what this program has in its memory of an app or a shared folder because somebody has asked it. The next one knows nothing of it.
func (d device) hasRead(name string) string {
	return d.beside(fmt.Sprintf("settings of %s in the memory of %d", name, d.settingsProgram()))
}

// isAsked: STAND_IN_ASKED are apps and shared folders whose settings somebody wants as soon as an app is in, before the data comes. They are
// the ones of a new phone.
func (d device) isAsked() (all error) {
	for _, name := range strings.Fields(os.Getenv("STAND_IN_ASKED")) {
		all = errors.Join(all, os.WriteFile(d.hasRead(name), []byte(`<plist version="1.0"><dict><key>new</key><true/></dict></plist>`), 0o600))
	}
	return all
}

// takesSetting is somebody who gives one to iOS, as the only one of this app or shared folder. The program that has it in its memory writes it, too.
func (d device) takesSetting(file, key, value string) error {
	all := fmt.Appendf(nil, `<plist version="1.0"><dict><key>%s</key><integer>%s</integer></dict></plist>`, key, value)
	return errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(d.hasRead(filepath.Base(file)), all, 0o600), os.WriteFile(file+".plist", all, 0o600))
}

func (d device) writesSettings() error {
	settings, err := os.ReadFile(d.beside("settings in memory"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return errors.Join(err, os.WriteFile(filepath.Join(d.home(), "Library/Preferences/com.example.shop.plist"), settings, 0o600))
}

// sets is an app that gives a setting to iOS. That starts the program for it again when there is none.
func (d device) sets(value string) error {
	its, _ := d.ofPhone()
	if !slices.ContainsFunc(its, func(one process) bool { return keepsSettings(one.command) }) {
		if err := d.keepsSettings(its[0].pid); err != nil {
			return err
		}
	}
	return os.WriteFile(d.beside("settings in memory"), []byte(value), 0o600)
}

func (d device) lists(pid, parent int, command string) error {
	f, err := os.OpenFile(d.beside("programs"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "%5d %5d %s\n", pid, parent, command)
	return errors.Join(err, f.Close())
}

// programs are those that still live.
func (d device) programs() (all []process) {
	raw, _ := os.ReadFile(d.beside("programs"))
	for line := range strings.Lines(string(raw)) {
		words := strings.SplitN(strings.Join(strings.Fields(line), " "), " ", 3)
		one := process{command: words[2]}
		one.pid, _ = strconv.Atoi(words[0])
		one.parent, _ = strconv.Atoi(words[1])
		if s := stateOf(one.pid); s != "" && s != "Z" {
			all = append(all, one)
		}
	}
	return all
}

// stateOf is T for a program that stands still, and empty for none.
func stateOf(pid int) string {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ""
	}
	return strings.Fields(string(stat[strings.LastIndex(string(stat), ")")+1:]))[0]
}

func (d device) kills() {
	for _, one := range d.programs() {
		_ = syscall.Kill(one.pid, syscall.SIGKILL)
	}
}

// ps is ps -axww -o pid= -o ppid= -o command=.
func ps(args []string) error {
	if err := nothing(args); err != nil {
		return err
	}
	if said := os.Getenv("STAND_IN_PS"); said != "" {
		fmt.Println(said)
		return nil
	}
	d, _ := theDevice()
	fmt.Println("    1     0 /sbin/launchd")
	for _, one := range d.programs() {
		fmt.Printf("%5d %5d %s\n", one.pid, one.parent, one.command)
	}
	return nil
}

// shutdown leaves no time to write the settings down, as on a busy Mac.
func (d device) shutdown() error {
	d.kills()
	return os.Remove(d.beside("on"))
}

// containers are the folders that iOS has given: the name in its list says to whom.
func (d device) containers() (home string, groups [][2]string) {
	if isOwners() {
		if folder := d.folderOf("Shared/AppGroup", "group.shop"); folder != "" {
			groups = [][2]string{{"group.shop", folder}}
		}
		return d.folderOf("Data/Application", lockedApp()), groups
	}
	all, _ := filepath.Glob(filepath.Join(d.data, "Containers/*/*/*", containerList))
	for _, list := range all {
		folder := filepath.Dir(list)
		if name, _ := os.ReadFile(list); filepath.Base(filepath.Dir(folder)) == "AppGroup" {
			groups = append(groups, [2]string{strings.Fields(string(name))[0], folder})
		} else {
			home = folder
		}
	}
	return home, groups
}

const containerList = ".com.apple.mobile_container_manager.metadata.plist"

func (d device) home() string { home, _ := d.containers(); return home }

func (d device) bundle() string {
	return filepath.Join(d.data, "Containers/Bundle/Application/ONE/Shop.app")
}

func (d device) install() error {
	if d.home() != "" {
		return nil // over the one that is there
	}
	folder := func(kind, name string) error {
		at := filepath.Join(d.data, "Containers", kind, strings.ToUpper(something()))
		var all error
		for _, one := range []string{"Documents", "Library/Caches", "Library/Preferences", "tmp"} {
			all = errors.Join(all, os.MkdirAll(filepath.Join(at, one), 0o755))
		}
		return errors.Join(all, os.WriteFile(filepath.Join(at, containerList), []byte(name+" of "+d.data), 0o644))
	}
	err := errors.Join(os.MkdirAll(d.bundle(), 0o755), folder("Data/Application", "com.example.shop"))
	for _, name := range strings.Fields(os.Getenv("STAND_IN_GROUPS")) {
		err = errors.Join(err, folder("Shared/AppGroup", name))
	}
	if os.Getenv("STAND_IN_WIDGET") != "" {
		var first int
		for _, one := range d.programs() {
			if strings.Contains(one.command, "launchd_sim") && strings.Contains(one.command, d.data) {
				first = one.pid
			}
		}
		_, starts := d.program(first, d.bundle()+"/PlugIns/Widget.appex/Widget")
		err = errors.Join(err, starts)
	}
	return err
}

func (d device) says(kind string) error {
	home, groups := d.containers()
	switch kind {
	case "app":
		fmt.Println(d.bundle())
	case "data":
		if other := os.Getenv("STAND_IN_HOME"); other != "" {
			home = other
		}
		fmt.Println(home)
	case "groups":
		if os.Getenv("STAND_IN_GROUPS") == "" {
			return errors.New("No such file or directory")
		}
		for _, one := range groups {
			name := one[0]
			if os.Getenv("STAND_IN_KEEPER") != "" {
				name = "group.io.iogrid.keeper"
			}
			fmt.Printf("%s\t%s\n", name, one[1])
		}
	}
	return nil
}

// keeper is the app of the trial (try/stay/keeper-ios): what it does with the disk, without a glass.
func (d device) keeper() error {
	home, groups := d.containers()
	documents := filepath.Join(home, "Documents")
	number := func(file string) string {
		raw, err := os.ReadFile(file)
		if err != nil {
			return "0"
		}
		return string(raw)
	}
	keeps := func(file, value string) string {
		if raw, err := os.ReadFile(file); err == nil && string(raw) == value {
			return "SAME"
		}
		if err := os.WriteFile(file, []byte(value), 0o600); err != nil {
			return "LOST"
		}
		return "NEW"
	}
	version, shared := "1", "NONE"
	if strings.Contains(os.Getenv("DEMO_APP"), "-2") {
		version = "2"
	}
	if groups != nil {
		shared = keeps(filepath.Join(groups[0][1], "kept.txt"), "kept")
	}
	keys := number(d.beside("keychain in use"))
	// Its sign-in lies in the keychain and beside it in a file. What an app has in the keychain stays there when the app goes.
	sign, item := keeps(filepath.Join(documents, "keys"), keys), filepath.Join(d.data, keychains, "item of the trial")
	if _, err := os.Stat(item); err == nil && sign == "NEW" {
		sign = "LOST-another-file"
	} else if err := os.WriteFile(item, []byte("yes"), 0o600); err != nil {
		return err
	}
	said := fmt.Sprintf("found sign-in=%s shared=%s file=%s database=ok moment=ok phone=%s version=%s", sign,
		shared, keeps(filepath.Join(documents, "kept.txt"), "kept"), keys, version)
	if number(filepath.Join(documents, "left")) != number(filepath.Join(documents, "asked")) {
		return errors.New("it has not left as the app of the trial does")
	}
	for _, name := range []string{"touches", "note", "mapped", "left"} {
		said += " " + name + "=" + number(filepath.Join(documents, name))
	}
	said += " setting=" + number(filepath.Join(home, "Library/Preferences/com.example.shop.plist"))
	return errors.Join(os.WriteFile(filepath.Join(home, "Library/Caches/said.txt"), []byte(said+"\nzone "+itsZone()+"\n"), 0o600),
		d.sets(number(filepath.Join(home, "Library/Preferences/com.example.shop.plist"))))
}

// itsZone is that of the machine, which its simulated iPhones follow, and newZone gives it another one: the app of the trial hears it at once (measured).
func itsZone() string {
	zone, err := os.ReadFile(filepath.Join(os.Getenv(standInFolder), "zone"))
	if err != nil {
		return "GMT"
	}
	return string(zone)
}

func newZone(name string) error {
	err := os.WriteFile(filepath.Join(os.Getenv(standInFolder), "zone"), []byte(name), 0o600)
	d, stays := theDevice()
	if err != nil || !stays || d.home() == "" {
		return err
	}
	file := filepath.Join(d.home(), "Library/Caches/said.txt")
	said, err := os.ReadFile(file)
	if err != nil {
		return nil // it has not run yet
	}
	return os.WriteFile(file, fmt.Appendf(said, "zone %s\n", name), 0o600)
}

func (d device) touches() error {
	documents := filepath.Join(d.home(), "Documents")
	raw, _ := os.ReadFile(filepath.Join(documents, "touches"))
	n, _ := strconv.Atoi(string(raw))
	all := d.sets(strconv.Itoa(n + 1))
	for _, name := range []string{"touches", "note", "mapped"} {
		all = errors.Join(all, os.WriteFile(filepath.Join(documents, name), []byte(strconv.Itoa(n+1)), 0o600))
	}
	file := filepath.Join(d.home(), "Library/Caches/said.txt")
	said, err := os.ReadFile(file)
	return errors.Join(all, err, os.WriteFile(file, fmt.Appendf(said, "touch %d\n", n+1), 0o600))
}

// opens is the app: it signs in when nobody has, and says what it has found.
func (d device) opens() error {
	if os.Getenv("STAND_IN_KEEPER") != "" {
		return d.keeper()
	}
	home, groups := d.containers()
	read := func(file string) string {
		raw, err := os.ReadFile(file)
		if err != nil {
			return "NOTHING"
		}
		return string(raw)
	}
	sign, old := filepath.Join(home, "Documents/sign-in"), "SAME"
	if read(sign) == "NOTHING" {
		old = "NEW"
		if err := errors.Join(os.WriteFile(sign, []byte(something()), 0o600), os.WriteFile(filepath.Join(home, "tmp/half"), []byte("half"), 0o600),
			os.WriteFile(filepath.Join(home, "Library/Caches/picture"), []byte("a picture"), 0o600)); err != nil {
			return err
		}
	}
	said := fmt.Sprintf("the app: sign-in %s %s, %s, setting %s, typed %q, %s", old, read(sign), read(d.beside("keychain in use")),
		read(filepath.Join(home, "Library/Preferences/com.example.shop.plist")), read(filepath.Join(home, "Documents/typed")), read(filepath.Join(home, "Documents/asked")))
	for _, one := range groups {
		shares := filepath.Join(one[1], "shares")
		said += fmt.Sprintf(", %s has %s", one[0], read(shares))
		if err := os.WriteFile(shares, []byte(one[0]+"-of-"+read(sign)), 0o600); err != nil {
			return err
		}
	}
	if long := os.Getenv("STAND_IN_BUSY"); long != "" {
		if err := d.busy(home, groups); err != nil {
			return err
		}
	}
	return errors.Join(d.sets("of-"+read(sign)), note(said))
}

// itsProgram is what belongs to the app, for ps.
func itsProgram() string { return "/the/program/of " + lockedApp() }

// hasApp: it is open.
func (d device) hasApp() bool {
	_, err := os.Stat(d.beside("settings in memory"))
	return err == nil
}

// beginsToLeave: another program is over the app. iOS tells it so later, and until then it can be ended.
func (d device) beginsToLeave() error {
	if !d.hasApp() {
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	tells := exec.Command(self)
	tells.Args[0] = "leaves"
	if err := tells.Start(); err != nil {
		return err
	}
	its, _ := d.ofPhone()
	return d.lists(tells.Process.Pid, its[0].pid, itsProgram()+" is told")
}

// leaves is the app, which is not on the glass any more and writes down what it has. It asks iOS for more time and writes once more, and then
// iOS puts it to rest. In between iOS does that with another one.
func leaves([]string) error {
	d, _ := theDevice()
	long, _ := time.ParseDuration(cmp.Or(os.Getenv("STAND_IN_LEAVES"), "50ms"))
	rests := func(pid int) error {
		f, err := os.OpenFile(filepath.Join(os.Getenv(standInFolder), "log of iOS at rest"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(f, `{"eventMessage":"[app<com.example.shop((null))>:%d] Suspending task."}`+"\n", pid)
		return errors.Join(err, f.Close())
	}
	app, what := 0, []byte("it has left")
	for _, one := range d.programs() {
		if one.command == itsProgram() {
			app = one.pid
		}
	}
	if os.Getenv("STAND_IN_KEEPER") != "" {
		what, _ = os.ReadFile(filepath.Join(d.home(), "Documents/touches"))
	}
	all := rests(app * 10)
	for _, name := range []string{"left", "asked"} {
		time.Sleep(long)
		if len(what) > 0 {
			all = errors.Join(all, os.WriteFile(filepath.Join(d.home(), "Documents", name), what, 0o600))
		}
	}
	if os.Getenv("STAND_IN_SAFARI") == "app ends" {
		return errors.Join(all, kills(app))
	}
	return errors.Join(all, rests(app))
}

// busy is a program of the phone that counts without a pause: first in the folder of the app, then in the shared one.
func (d device) busy(home string, groups [][2]string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	for i := range 200 { // so that a copy takes its time between the two
		if err := os.WriteFile(filepath.Join(home, fmt.Sprintf("Documents/z-%d", i)), make([]byte, 20_000), 0o600); err != nil {
			return err
		}
	}
	counts := exec.Command(self, filepath.Join(home, "Documents/count"), filepath.Join(groups[0][1], "count"))
	counts.Args[0] = "counts"
	if err := counts.Start(); err != nil {
		return err
	}
	var first int
	for _, one := range d.programs() {
		if strings.Contains(one.command, "launchd_sim") && strings.Contains(one.command, d.data) {
			first = one.pid
		}
	}
	return d.lists(counts.Process.Pid, first, d.bundle()+"/Shop")
}

// goesOn is what it notes each time that it stood still and may go on.
const goesOn = "the app goes on"

func counts(files []string) error {
	goes := make(chan os.Signal, 10)
	signal.Notify(goes, syscall.SIGCONT)
	go func() {
		for range goes {
			_ = note(goesOn)
		}
	}()
	for n, over := 1, time.Now().Add(40*time.Second); time.Now().Before(over); n++ {
		for _, file := range files {
			if err := os.WriteFile(file+".new", []byte(strconv.Itoa(n)), 0o600); err != nil {
				return err
			}
			if err := os.Rename(file+".new", file); err != nil {
				return err
			}
		}
		time.Sleep(200 * time.Microsecond)
	}
	return nil
}

// types is what the program for letters has written into the app.
func (d device) types(text string) error {
	return os.WriteFile(filepath.Join(d.home(), "Documents/typed"), []byte(text), 0o600)
}

// ofPhone are the programs of the phone, and others those that are not its own.
func (d device) ofPhone() (its, others []process) {
	all := d.programs()
	its = (&phone{udid: filepath.Base(filepath.Dir(d.data))}).of(all)
	return its, slices.DeleteFunc(all, func(one process) bool { return slices.Contains(its, one) })
}
