package computer

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// A release is built without these. They are for a trial on a computer that is thrown away.
var (
	versions = "https://releases.iogrid.org"
	pace     = "4h" // between two looks, give or take half of it: not everybody asks at once
	kit      string // a folder: what is in it stands in the place of pkgutil or codesign
)

const (
	listName    = "iogridd.json"
	packageName = "iogrid-vpn.pkg"
	mostList    = 64 << 10  // bytes, as in daemon/crates/update
	mostPackage = 80 << 20  // bytes, and it has 17 MB
	needed      = 200 << 20 // bytes
	day         = 24 * time.Hour
	// So long the whole ioGrid has run with a version before the VPN takes it too. Its own updater goes back to the one
	// before within ten minutes.
	proved = 15 * time.Minute

	pkgutil  = "/usr/sbin/pkgutil"
	codesign = "/usr/bin/codesign"
	plutil   = "/usr/bin/plutil"
	chflags  = "/usr/bin/chflags"

	// What is in the package, and where pkgutil puts it (installer/macos/vpn/Makefile).
	payload = "new/iogrid-vpn-component.pkg/Payload"
	nextOne = payload + "/Library/Application Support/iogrid-vpn/package/io.iogrid.vpn"
	nextApp = payload + "/Applications/iogridd.app"
	lastApp = "last.app"
)

// pack is a package of ours, and what has to be in it. The proof is the same for each of them: unpack.
type pack struct {
	name         string
	most         int64  // bytes, so that one without an end does not fill the disk
	needed       uint64 // bytes on the disk: the package, what is in it, and something for the computer itself
	payload      string
	program, app string // in the payload, and the name that Apple knows the first by is:
	identifier   string
	// isOf says whether its program has answered "version" as the one of this version does.
	isOf func(answer string, want release) bool
	// first is asked before anything else, and papers when everything is taken out of it: for a package that no list of ours
	// names (whole.go).
	first  func(ctx context.Context, u *updates, file string) error
	papers func(folder string, want release) error
}

var theVPN = pack{packageName, mostPackage, needed, payload, nextOne, nextApp, "io.iogrid.vpn",
	func(answer string, want release) bool { return strings.TrimSpace(answer) == want.String() }, readsTicket, nil}

// updates gets the next version of this program ready; handover.go gives the service to it (docs/adr/0035).
type updates struct {
	keys   []string
	team   string
	from   string // the address of the versions
	pace   time.Duration
	web    *http.Client
	folder string                       // for the system alone, and empty when there is nothing to do
	free   func(string) (uint64, error) // bytes on the disk of a folder
	kit    string
	places spots
	// showApp starts the app again that shows the sign at the top of the screen, if it runs.
	showApp func()
}

// spots are where a version stands on this computer, and what it finds there.
type spots struct {
	program   string
	plist     string // of launchd
	describes string // what this version wants in it
	uninstall string
	removes   string // the script of this version that stands there
	app       string
	whole     string // there as long as the whole ioGrid gets its new versions by itself
	daemon    string // the socket of its program
}

// successor is a version that is ready.
type successor struct {
	version release
	program string
	said    chan error
}

func newWeb() *http.Client {
	return &http.Client{
		// The VPN goes on and off: a connection from before would lead nowhere.
		Transport: &http.Transport{DisableKeepAlives: true, TLSHandshakeTimeout: 20 * time.Second},
		CheckRedirect: func(to *http.Request, from []*http.Request) error {
			if len(from) > 5 || from[0].URL.Scheme != to.URL.Scheme {
				return errors.New("it leads somewhere else")
			}
			return nil
		},
	}
}

// look finds out whether there is a next version for this computer, and gets it ready. Nothing but the folder changes.
func (u *updates) look(ctx context.Context, own release) (*successor, error) {
	want, err := u.wanted(ctx)
	if err != nil || !want.isNewer(own) {
		return nil, err
	}
	file, err := u.get(ctx, theVPN, want, func(float64) {})
	if err == nil {
		err = os.Remove(file)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", want, err)
	}
	return &successor{version: want, program: filepath.Join(u.folder, nextOne), said: make(chan error, 1)}, nil
}

// wanted is the version that this computer should have. It is only a number: everything else is asked of the version itself.
func (u *updates) wanted(ctx context.Context) (release, error) {
	if _, err := os.Stat(u.places.whole); err == nil {
		if want, err := u.followed(ctx); err != errInNoAccount {
			return want, err
		}
	}
	return u.newest(ctx)
}

func (u *updates) newest(ctx context.Context) (release, error) {
	list, err := u.read(ctx, u.from+"/latest/"+listName)
	if err != nil {
		return release{}, err
	}
	var newest struct {
		Version string `json:"version"`
	}
	_ = json.Unmarshal(list, &newest)
	want, isOne := releaseOf(newest.Version)
	if !isOne {
		return want, errors.New("the newest version has no number")
	}
	return want, nil
}

// errInNoAccount: our server gives versions to the computers of an account, so the whole ioGrid here gets none.
var errInNoAccount = errors.New("the whole ioGrid is in no account")

// followed: here the updater of the whole ioGrid decides. The VPN goes to the version that it has brought, as soon as that
// one has proved itself. So this computer changes once for each version, and not at all to one that the other has left again.
func (u *updates) followed(ctx context.Context) (release, error) {
	silent := errors.New("the whole ioGrid does not say which version it has")
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c, err := new(net.Dialer).DialContext(ctx, "unix", u.places.daemon)
	if err != nil {
		return release{}, silent
	}
	defer func() { _ = c.Close() }()
	defer context.AfterFunc(ctx, func() { _ = c.Close() })()
	_, _ = io.WriteString(c, `{"cmd":"status"}`+"\n")
	for lines := json.NewDecoder(io.LimitReader(bufio.NewReader(c), 1<<20)); ; {
		var line struct {
			OK      *bool `json:"ok"`
			Code    int   `json:"code"` // of "iogridd status"
			Machine struct {
				Version string `json:"version"`
				Reached bool   `json:"reached"` // our server has answered it
				Up      int64  `json:"up"`      // seconds
			} `json:"machine"`
		}
		if lines.Decode(&line) != nil {
			return release{}, silent
		}
		if line.OK == nil {
			continue
		}
		if line.Code == 4 {
			return release{}, errInNoAccount
		}
		m := line.Machine
		want, isOne := releaseOf(m.Version)
		if !isOne {
			return release{}, silent
		}
		if !m.Reached || m.Up < int64(proved/time.Second) {
			return release{}, errors.New("the whole ioGrid has only begun")
		}
		return want, nil
	}
}

var errFull = errors.New("the disk is full")

// get brings a package, and what is in it into the folder "new" beside it. The list first, so that nothing is loaded that we
// have not released. tell hears how much of the package is here: from 0 to 1.
func (u *updates) get(ctx context.Context, p pack, want release, tell func(share float64)) (file string, err error) {
	if err := u.hasRoom(p); err != nil {
		return "", err
	}
	address := u.from + "/v" + want.String() + "/"
	list, err := u.read(ctx, address+listName)
	if err != nil {
		return "", err
	}
	signature, err := u.read(ctx, address+listName+".sig")
	if err != nil {
		return "", err
	}
	if err := released(list, signature, u.keys, want); err != nil {
		return "", err
	}
	return u.bring(ctx, p, want, tell)
}

func (u *updates) hasRoom(p pack) error {
	if free, err := u.free(filepath.Dir(u.folder)); err != nil || free < p.needed {
		return errors.Join(errFull, err)
	}
	return nil
}

// bring loads the package of a version, and proves it.
func (u *updates) bring(ctx context.Context, p pack, want release, tell func(share float64)) (file string, err error) {
	if err := errors.Join(u.remove(u.folder), os.MkdirAll(u.folder, 0o700)); err != nil {
		return "", err
	}
	file = filepath.Join(u.folder, p.name)
	if err := u.load(ctx, u.from+"/v"+want.String()+"/"+p.name, file, p.most, tell); err != nil {
		return "", err
	}
	return file, u.unpack(ctx, p, file, want)
}

// ask hides what the network says: there are addresses in it. The size is -1 when nobody says it.
func (u *updates) ask(ctx context.Context, address string) (body io.ReadCloser, size int64, err error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, 0, err
	}
	answer, err := u.web.Do(r)
	if err != nil {
		return nil, 0, errNoVersions
	}
	if answer.StatusCode != http.StatusOK {
		_ = answer.Body.Close()
		return nil, 0, answered{answer.StatusCode, r.URL.Path}
	}
	return answer.Body, answer.ContentLength, nil
}

var errNoVersions = errors.New("the place of the versions does not answer")

// answered: the place of the versions does answer, and gives nothing for this path.
type answered struct {
	code int
	path string
}

func (a answered) Error() string {
	return fmt.Sprintf("the place of the versions answers %d for %s", a.code, a.path)
}

func (u *updates) read(ctx context.Context, address string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	body, _, err := u.ask(ctx, address)
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	b, err := io.ReadAll(io.LimitReader(body, mostList+1))
	switch {
	case err != nil:
		return nil, errNoVersions
	case len(b) > mostList:
		return nil, notOurs("its list is too long")
	}
	return b, nil
}

// counts tells how much has come.
type counts struct {
	io.Reader
	n, all int64
	tell   func(share float64)
}

func (c *counts) Read(b []byte) (int, error) {
	n, err := c.Reader.Read(b)
	if c.n += int64(n); c.all > 0 {
		c.tell(min(1, float64(c.n)/float64(c.all)))
	}
	return n, err
}

func (u *updates) load(ctx context.Context, address, to string, most int64, tell func(share float64)) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	body, size, err := u.ask(ctx, address)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	f, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, &counts{Reader: io.LimitReader(body, most+1), all: size, tell: tell})
	if err = errors.Join(err, f.Close()); err != nil {
		if disk := (*fs.PathError)(nil); errors.As(err, &disk) {
			return err
		}
		return errNoVersions
	}
	if n > most {
		return notOurs("its package is too long")
	}
	return nil
}

// unpack checks the package and what is in it. First the whole: no byte has changed since our team has signed it, and Apple
// has accepted it, so what unpacks it gets no file of a stranger. Then the program and the app in it, by an exit code of
// macOS and not by words. Then its version, which nothing else says: our own older package would pass all the rest. Nothing
// but these two is ever taken out of it: codesign has not seen the rest.
func (u *updates) unpack(ctx context.Context, p pack, file string, want release) error {
	if p.first != nil {
		if err := p.first(ctx, u, file); err != nil {
			return err
		}
	}
	words, code := hear(ctx, u.tool(pkgutil), "--check-signature", file)
	if code < 0 {
		return errors.New("macOS did not say whose the package is")
	}
	if code != 0 || !isFrom(u.team, words) {
		return notOurs("the package is not signed by us. macOS says: " + whyNot(words))
	}
	if words, code = hear(ctx, u.tool(pkgutil), "--expand-full", file, filepath.Join(u.folder, "new")); code != 0 {
		return errors.New("it was not unpacked: " + whyNot(words))
	}
	if p.papers != nil {
		if err := p.papers(filepath.Join(u.folder, "new"), want); err != nil {
			return err
		}
	}
	program, app := filepath.Join(u.folder, p.program), filepath.Join(u.folder, p.app)
	for _, one := range [][2]string{{p.identifier, program}, {"org.iogrid.statusbar", app}} {
		if words, code = hear(ctx, u.tool(codesign), "--verify", "--strict", "-R="+onlyOurs(one[0], u.team), one[1]); code < 0 {
			return errors.New("macOS did not say whose " + one[0] + " is")
		}
		if code != 0 {
			return notOurs(one[0] + " in it is not signed by us")
		}
	}
	if words, code = hear(ctx, program, "version"); code != 0 {
		return notOurs("it does not run on this computer: " + whyNot(words))
	}
	if !p.isOf(words, want) {
		return notOurs("there is another version in it: " + whyNot(words))
	}
	// It will be the program of the system: it belongs to it, and is on the disk also when the power goes now.
	if err := belongs(filepath.Join(u.folder, p.payload)); err != nil {
		return err
	}
	return synced(program)
}

func (u *updates) tool(system string) string {
	its := filepath.Join(u.kit, filepath.Base(system))
	if _, err := os.Stat(its); u.kit == "" || err != nil {
		return system
	}
	return its
}

// hear runs a program, and returns what it has said and its exit code: -1 when it has none.
func hear(ctx context.Context, program string, args ...string) (words string, code int) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, program, args...)
	c.Dir, c.Env, c.WaitDelay = "/", []string{"LC_ALL=C", "PATH=/usr/bin:/bin:/usr/sbin:/sbin"}, time.Second
	said, err := c.CombinedOutput()
	if c.ProcessState == nil {
		return err.Error(), -1
	}
	return string(said), c.ProcessState.ExitCode()
}

// belongs gives everything in the folder to the account of this service, and nobody else can write there. codesign does not
// look at who may do what with a file.
func belongs(folder string) error {
	return filepath.WalkDir(folder, func(file string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := os.Lchown(file, os.Getuid(), os.Getgid()); err != nil {
			return err
		}
		is, err := os.Lstat(file)
		if err != nil || is.Mode()&fs.ModeSymlink != 0 {
			return err
		}
		return os.Chmod(file, is.Mode().Perm()&0o755)
	})
}

func synced(file string) error {
	f, err := os.Open(file) // not to write: it has just run, and may count as running for a moment longer
	if err != nil {
		return err
	}
	return errors.Join(f.Chmod(0o755), f.Sync(), f.Close())
}

// settle brings what belongs to this version beside its program. The VPN works without any of it, so nothing of it is a
// reason to go back. It can be called again when it was cut off.
func (u *updates) settle(own release) error {
	var all error
	if is, err := os.ReadFile(u.places.plist); err != nil || string(is) != u.places.describes {
		all = writeAs(u.places.plist, []byte(u.places.describes), 0o644) // launchd reads it when the computer starts again
	}
	all = errors.Join(all, writeAs(u.places.uninstall, []byte(u.places.removes), 0o755))
	return errors.Join(all, u.putApp(own))
}

// putApp: whoever has thrown the app away does not get it back. The whole ioGrid has the same one, and may have brought it
// already. Everybody can put something else there, so what was there is only moved away, into the folder of the system.
func (u *updates) putApp(own release) error {
	app, new, last := u.places.app, filepath.Join(u.folder, nextApp), filepath.Join(u.folder, lastApp)
	_, err := os.Lstat(app)
	if _, cutOff := os.Lstat(last); err != nil && cutOff != nil {
		return nil
	}
	if err == nil {
		words, _ := hear(context.Background(), u.tool(plutil), "-extract", "CFBundleShortVersionString", "raw", filepath.Join(app, "Contents/Info.plist"))
		if is, isOne := releaseOf(strings.TrimSpace(words)); isOne && !own.isNewer(is) {
			return nil
		}
		if err := errors.Join(u.remove(last), os.Rename(app, last)); err != nil {
			return err
		}
	}
	if err := os.Rename(new, app); err != nil {
		return errors.Join(err, os.Rename(last, app))
	}
	u.showApp()
	return nil
}

// remove: the app of before may have a locked file in it, and macOS keeps such a one from the system too. It would stop
// every next version, and the VPN could not be taken away.
func (u *updates) remove(folder string) error {
	if os.RemoveAll(folder) == nil {
		return nil
	}
	_, _ = hear(context.Background(), u.tool(chflags), "-R", "nouchg,noschg,nouappnd,nosappnd", folder)
	return os.RemoveAll(folder)
}

// renew looks for the next version from time to time, and gives it to the loop.
func (e *Engine) renew(ctx context.Context) {
	u := e.updates
	own, isOne := releaseOf(e.status.Version) // it never changes
	switch {
	case !isOne || len(u.keys) == 0 || u.team == "":
		e.log.Print("this program was built without our keys, so it takes no new version")
		return
	case !u.isInPlace(e.mine):
		return // a trial from somewhere else
	}
	often := min(time.Minute, u.pace/4)
	for goesOn(ctx, often) {
		if !e.isTime(u.pace) {
			continue
		}
		n, err := u.look(ctx, own)
		for err == nil && n != nil {
			select {
			case e.comes <- n:
				err = <-n.said // always an error: otherwise this process is another program by now
			case <-ctx.Done():
				return
			}
			if errors.Is(err, errNotNow) && goesOn(ctx, often) {
				err = nil
			}
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			e.log.Print("no new version: ", err)
			if no := notOurs(""); errors.As(err, &no) {
				e.lookIn(day)
			}
		}
		u.clear()
	}
}

// isTime says whether this is the moment for a look, and then notes the next one. The first comes within one pace.
func (e *Engine) isTime(pace time.Duration) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	now, at := wall(), e.memory.Look
	isNone := at.IsZero() || at.Sub(now) > day+pace // or the clock was wrong
	switch {
	case isNone:
		e.memory.Look = now.Add(rand.N(pace))
	case now.Before(at):
		return false
	default:
		e.memory.Look = now.Add(pace/2 + rand.N(pace))
	}
	e.keep()
	return !isNone
}

func (e *Engine) lookIn(pause time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.memory.Look = wall().Add(pause)
	e.keep()
}

func goesOn(ctx context.Context, pause time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(pause):
		return true
	}
}
