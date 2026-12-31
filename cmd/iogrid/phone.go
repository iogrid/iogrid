package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// "iogrid phone": a program uses one of our phones as a person does (docs/adr/0013-an-agent-uses-a-phone.md). Each call is a program that starts
// and ends. The first one opens the phone and keeps its pass (phone_state.go), and each later one comes back to the phone with it (phone_line.go).

// Exit codes of "iogrid phone" besides 0, 2, 125 and 130 (build.go).
const (
	exitNoPhone  = 3 // there is none of that name, or there are two
	exitNotOpen  = 4
	exitNotThere = 5 // on the screen, or twice, or no field has the cursor: nothing was touched
	exitRefused  = 6 // the service says no
	exitPhone    = 7 // the phone cannot do it, or not all of a text is in the field, or an older build opened because the phone did not take the last one
)

const phoneUsage = `iogrid phone — a phone in the cloud for a program: it sees the screen, taps and types, and the phone keeps its apps and their files

Usage:
  iogrid phone new [--platform android|ios] [--size SIZE] [--name NAME] [--app FILE]...
  iogrid phone list                                   each with its apps, its price and what it has cost today
  iogrid phone open PHONE [--idle 10m] [--max-wait 30m] [--look FILE]
  iogrid phone look PHONE [--out FILE]
  iogrid phone tap PHONE X Y | --text TEXT | --n NUMBER   [--hold 1s] [--look FILE]
  iogrid phone swipe PHONE up|down|left|right | X1 Y1 X2 Y2   [--look FILE]
  iogrid phone type PHONE TEXT      [--clear] [--look FILE]     TEXT - reads standard input
  iogrid phone type PHONE [--clear] [--look FILE] -- "-5"       a text that begins with a dash
  iogrid phone key PHONE KEY        [--look FILE]     back, home, enter, delete, tab, escape,
                                                      arrow-up, arrow-down, arrow-left, arrow-right,
                                                      clear (Android): empties the field with the cursor
  iogrid phone link PHONE URL       [--look FILE]     a page of the web, or a link of an app
  iogrid phone start PHONE APP      [--look FILE]     by its package or bundle name, or the name you see
  iogrid phone bring PHONE FILE                       one more app, or its next build
  iogrid phone pause PHONE                            keeps its apps and their files, closes open apps
  iogrid phone delete PHONE
  iogrid phone mcp                                    the same for an agent that speaks MCP: it starts this
                                                      itself, docs/how-to/test-with-an-agent.md shows how

PHONE is the name of a phone or its id. Only phones that were made with an API key are here,
never one that a person made on the website.

SIZE is small, normal, large or tablet, which for ios is an iPad; without it a new phone is normal.

An app is an .apk for Android, and for an iPhone the .app of a build for the simulator in a .zip.

"look" prints the texts on the screen with a number for each (an iPhone gives only the picture)
and writes the picture into FILE, a .jpg or .png. X and Y are parts of the screen from 0 to 1,
0 0 is the top left corner; larger numbers are points of the last picture. Each command that
touches the phone waits until its screen is quiet, and with --look it looks at once: FILE, or -
for the texts alone. A tap with --hold is a long press.

--text finds the thing with this text, or that asks for it. Capitals do not matter, and an end of
a line is a space. The whole text goes before a part of a longer one, and what can be pressed before
what cannot. When there are still several, capitals decide; if not, nothing is tapped, and their
numbers are shown.

"type" goes into the field that has the cursor: tap it first. When none has it nothing is typed,
because Android would lose letters. --clear empties the field first, and --anyway types without a
field, for an app that takes keys without one, such as a terminal. Then it says what the field
reads, if that is not the same. What begins with a dash is an option, but not behind --.

Pause: the apps of a phone and what they have saved stay. Open apps are closed, and what an app
has not saved itself is gone. The next opening begins at the Home screen. A phone that has got no
command for 10 minutes pauses itself; --idle sets another time, from 1m to 2h.

When a phone could not be saved the last time, "open" says so, and as of when it opens. When it has
waited for that save it does not open the older version by itself, and ends with 4: "open" once more.

A build that you bring while the phone is open is on it from its next opening on. Until then "start"
opens the older one, and "start", "look" and "list" say so. They also say when the phone did not take
an app, and why; "start" ends with 7 then, also when it has opened an older build that is still there.

While it is open each minute is charged, and its saved files cost a little each day: "list" shows it.

Environment:
  IOGRID_API_KEY        an API key for phones, which ioGrid gives you. One that you have made
                        for builds orders builds only
  IOGRID_BUILD_URL      another address of the service

Exit code: 0 done. 2 wrong use. 3 no such phone. 4 the phone is not open. 5 the text is not on
the screen, or twice, or no field has the cursor: nothing was touched. 6 the service says no, for
example without credit. 7 the phone cannot do it, or not all of a text is in the field, or "start"
opened an older build because the phone did not take the last one. 125 ioGrid could not do its part.
130 cancelled.
`

// phoneError is a refusal: what is wrong, and what to do.
type phoneError struct {
	code int
	text string
}

func (e *phoneError) Error() string { return e.text }

func refuse(code int, format string, args ...any) error {
	return &phoneError{code, fmt.Sprintf(format, args...)}
}

// phoneTool is one call of the tool.
type phoneTool struct {
	c     *buildClient
	state string // the folder of the passes
	in    io.Reader
	out   io.Writer // what the caller asked for
	say   func(format string, args ...any)
	pause time.Duration // between two tries, another one in tests

	// For "iogrid phone mcp" (phone_mcp.go): takes gets a picture in place of a file, and comesAgain is for a caller who opens the phone once more
	// when it was not ready in time, so it goes on starting.
	takes      func(picture []byte)
	comesAgain bool
}

func cmdPhone(args []string) int {
	hide()
	base := os.Getenv("IOGRID_BUILD_URL")
	if base == "" {
		base = defaultBuildURL
	}
	say := speaker(os.Stderr, os.Getenv("GITHUB_ACTIONS") == "true")
	state, err := phoneStateDir()
	if err != nil {
		say("%v", err)
		return exitService
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop) // the second signal ends the tool at once
	p := &phoneTool{c: newBuildClient(base, strings.TrimSpace(os.Getenv("IOGRID_API_KEY")), say), state: state, in: os.Stdin, out: os.Stdout, say: say, pause: time.Second}
	if len(args) == 1 && args[0] == "mcp" {
		return p.serves(ctx)
	}
	return p.run(ctx, args)
}

// run does one command and returns the exit code.
func (p *phoneTool) run(ctx context.Context, args []string) int {
	err := p.command(ctx, args)
	var no *phoneError
	var api *apiError
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(p.out, phoneUsage)
		return 0
	case ctx.Err() != nil:
		p.say("cancelled")
		return exitCancelled
	case errors.As(err, &usageError{}):
		p.say("%v\n  \"iogrid phone --help\" shows all commands.", err)
		return exitUsage
	case errors.As(err, &no):
		p.say("%s", oneLine(no.text))
		return no.code
	case errors.As(err, &api) && api.status < 500 && api.status > 0:
		p.say("%s", api.Error())
		if api.status == http.StatusNotFound {
			return exitNoPhone
		}
		return exitRefused
	}
	p.say("%v", err)
	return exitService
}

// touches are the options of all commands that do something on the screen.
type touches struct {
	look string
	hold time.Duration
}

func (p *phoneTool) command(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usagef("which command?")
	}
	name, fs := args[0], flag.NewFlagSet("phone", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var o touches
	switch name {
	case "open", "tap", "swipe", "type", "key", "link", "start":
		fs.StringVar(&o.look, "look", "", "")
	}
	var apps listFlag
	var platform, size, called, text, out string
	var n int
	var clear, anyway bool
	idle, most := 10*time.Minute, 30*time.Minute
	switch name {
	case "new":
		fs.StringVar(&platform, "platform", "", "")
		fs.StringVar(&size, "size", "", "")
		fs.StringVar(&called, "name", "", "")
		fs.Var(&apps, "app", "")
	case "open":
		fs.DurationVar(&idle, "idle", idle, "")
		fs.DurationVar(&most, "max-wait", most, "")
	case "look":
		fs.StringVar(&out, "out", "", "")
	case "tap":
		fs.StringVar(&text, "text", "", "")
		fs.IntVar(&n, "n", 0, "")
		fs.DurationVar(&o.hold, "hold", 60*time.Millisecond, "")
	case "type":
		fs.BoolVar(&clear, "clear", false, "")
		fs.BoolVar(&anyway, "anyway", false, "")
	case "list", "swipe", "key", "link", "start", "bring", "pause", "delete":
	case "help", "-h", "--help", "-help":
		return flag.ErrHelp
	default:
		return usagef("there is no command %.40q", name)
	}
	rest, err := mixed(fs, args[1:])
	if err != nil {
		return err
	}
	for _, file := range []string{o.look, out} {
		if err := pictureName(file); err != nil {
			return err
		}
	}
	wants := func(count int, what string) error {
		if len(rest) != count {
			return usagef("it goes: iogrid phone %s %s", name, what)
		}
		return nil
	}
	switch name {
	case "list":
		if err := wants(0, ""); err != nil {
			return err
		}
		return p.list(ctx)
	case "new":
		if err := wants(0, "[--platform android|ios] [--size small|normal|large|tablet] [--name NAME] [--app FILE]..."); err != nil {
			return err
		}
		return p.make(ctx, platform, size, called, apps)
	case "open":
		if err := wants(1, "PHONE"); err != nil {
			return err
		}
		if idle < time.Minute || idle > 2*time.Hour {
			return usagef("--idle is from 1m to 2h")
		}
		return p.open(ctx, rest[0], idle, most, o.look)
	case "bring":
		if err := wants(2, "PHONE FILE"); err != nil {
			return err
		}
		return p.bring(ctx, rest[0], rest[1])
	case "pause", "delete":
		if err := wants(1, "PHONE"); err != nil {
			return err
		}
		return p.leaves(ctx, rest[0], name)
	case "look":
		if err := wants(1, "PHONE [--out FILE]"); err != nil {
			return err
		}
		return p.on(ctx, rest[0], func(ctx context.Context, l *phoneLine) error { return p.looks(ctx, l, out) })
	}

	// The rest does something on the screen.
	if len(rest) == 0 {
		return usagef("on which phone?")
	}
	who, does := rest[0], func(context.Context, *phoneLine) (string, error) { return "", nil }
	var check func(*screen) (string, error) // see after
	rest = rest[1:]
	switch name {
	case "tap":
		ways := 0
		for _, is := range []bool{text != "", n != 0, len(rest) > 0} {
			if is {
				ways++
			}
		}
		if ways != 1 || len(rest) != 0 && len(rest) != 2 {
			return usagef("it goes: iogrid phone tap PHONE X Y, or --text TEXT, or --n NUMBER")
		}
		if o.hold < 0 || o.hold > 10*time.Second {
			return usagef("--hold is at most 10s")
		}
		at, err := numbers(rest)
		if err != nil {
			return err
		}
		does = func(ctx context.Context, l *phoneLine) (string, error) {
			x, y, what, err := p.place(ctx, l, at, text, n)
			if err != nil {
				return "", err
			}
			done := "tapped " + what
			if o.hold >= longPress {
				done = fmt.Sprintf("held %s for %s", what, o.hold)
			}
			return done, l.finger(ctx, o.hold, [2]float64{x, y})
		}
	case "swipe":
		way, is := swipes[strings.Join(rest, " ")]
		if !is && len(rest) != 4 {
			return usagef("it goes: iogrid phone swipe PHONE up, down, left or right, or X1 Y1 X2 Y2")
		}
		if !is {
			if way, err = numbers(rest); err != nil {
				return err
			}
		}
		does = func(ctx context.Context, l *phoneLine) (string, error) {
			x1, y1, err := l.part(way[0], way[1])
			if err != nil {
				return "", err
			}
			x2, y2, err := l.part(way[2], way[3])
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("swiped from %.3f %.3f to %.3f %.3f", x1, y1, x2, y2), l.finger(ctx, 0, [2]float64{x1, y1}, [2]float64{x2, y2})
		}
	case "type":
		if len(rest) != 1 {
			return usagef("it goes: iogrid phone type PHONE \"TEXT\"; one that begins with a dash goes behind --, and options before that")
		}
		text = rest[0]
		if text == "-" {
			raw, err := io.ReadAll(io.LimitReader(p.in, 1<<20))
			if err != nil {
				return err
			}
			text = strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
		}
		if text == "" || !utf8.ValidString(text) || utf8.RuneCountInString(text) > 10_000 {
			return usagef("the text has 1 to 10000 characters")
		}
		does = func(ctx context.Context, l *phoneLine) (done string, err error) {
			done, check, err = p.writes(ctx, l, text, clear, anyway)
			return done, err
		}
	case "key":
		if len(rest) != 1 {
			return usagef("it goes: iogrid phone key PHONE KEY")
		}
		does = func(ctx context.Context, l *phoneLine) (string, error) {
			if rest[0] == "clear" {
				return p.clears(ctx, l)
			}
			return "pressed " + rest[0], l.key(ctx, rest[0])
		}
		if !isPhoneKey(rest[0]) {
			return usagef("there is no key %.30q; there are: %s", rest[0], strings.Join(phoneKeys, ", "))
		}
	case "link":
		if len(rest) != 1 || !isPhoneLink(rest[0]) {
			return usagef("it goes: iogrid phone link PHONE URL, with a link of at most 2048 characters without a space, such as https://example.org/ or example://page")
		}
		does = func(ctx context.Context, l *phoneLine) (string, error) {
			return "opened the link", l.link(ctx, rest[0])
		}
	case "start":
		if len(rest) != 1 {
			return usagef("it goes: iogrid phone start PHONE APP, with the package name of the app or its bundle identifier, such as org.example.shop, or its name")
		}
		does = func(ctx context.Context, l *phoneLine) (string, error) {
			return p.starts(ctx, l, rest[0])
		}
	}
	return p.on(ctx, who, func(ctx context.Context, l *phoneLine) error {
		done, err := does(ctx, l)
		if err != nil {
			return err
		}
		return p.after(ctx, l, done, o.look, check)
	})
}

// mixed reads options before, between and behind the other words. Behind -- all are words.
func mixed(fs *flag.FlagSet, args []string) (words []string, err error) {
	for len(args) > 0 {
		if args[0] == "--" {
			return append(words, args[1:]...), nil
		}
		if args[0] == "-" || !strings.HasPrefix(args[0], "-") {
			words, args = append(words, args[0]), args[1:]
			continue
		}
		// One option at a time: flag itself would take a -- behind it, and say nothing.
		n := 1
		if name, _, given := strings.Cut(strings.TrimLeft(args[0], "-"), "="); !given && fs.Lookup(name) != nil {
			if is, does := fs.Lookup(name).Value.(interface{ IsBoolFlag() bool }); !does || !is.IsBoolFlag() {
				n = 2 // its value is the next word
			}
		}
		if name, _, _ := strings.Cut(strings.TrimLeft(args[0], "-"), "="); fs.Lookup(name) == nil && name != "h" && name != "help" {
			return nil, usagef("there is no option %s here. What begins with a dash and is none goes behind --, as in: iogrid phone type PHONE -- \"-5\"", quote(printable(args[0])))
		}
		if err := fs.Parse(args[:min(n, len(args))]); err != nil {
			return nil, usageError{err}
		}
		args = args[min(n, len(args)):]
	}
	return words, nil
}

func numbers(words []string) (all []float64, err error) {
	for _, one := range words {
		v, err := strconv.ParseFloat(one, 64)
		if err != nil || math.IsNaN(v) || v < 0 || v > 1e5 {
			return nil, usagef("%.30q is no place: X and Y are from 0 to 1, or points of the last picture", one)
		}
		all = append(all, v)
	}
	return all, nil
}

// longPress is how long Android and iOS wait until a finger that rests means something else than a tap.
const longPress = 500 * time.Millisecond

// swipes are for the finger: up brings what is further down.
var swipes = map[string][]float64{
	"up": {0.5, 0.75, 0.5, 0.25}, "down": {0.5, 0.25, 0.5, 0.75}, "left": {0.85, 0.5, 0.15, 0.5}, "right": {0.15, 0.5, 0.85, 0.5},
}

// call asks the service. What can be asked twice without harm is asked again when no answer comes.
func (p *phoneTool) call(ctx context.Context, again bool, method, path string, in, out any) error {
	if p.c.apiKey == "" {
		return usagef("no API key: set IOGRID_API_KEY to your key for phones. How to get one:\n  %s", keyHelp)
	}
	for try := 1; ; try++ {
		err := p.c.once(ctx, method, path, in, out)
		var no *apiError
		if err == nil || ctx.Err() != nil || errors.As(err, &no) && no.status < 500 {
			return err
		}
		if !again || try == 3 {
			return fmt.Errorf("the service at %s does not answer as it should: %w", p.c.base, err)
		}
		wait(ctx, time.Duration(try)*p.pause)
	}
}

func wait(ctx context.Context, long time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(long):
	}
}

// appSent is an app file that the service has.
type appSent struct {
	BuildID  string `json:"build_id"`
	Artifact string `json:"artifact"`
}

// send gives the service an app from this computer.
func (p *phoneTool) send(ctx context.Context, file string) (a appSent, err error) {
	info, err := os.Stat(file)
	if err != nil {
		return a, usageError{err}
	}
	if !info.Mode().IsRegular() {
		return a, usagef("%s is no file: an app is an .apk, or for an iPhone the .app of a build for the simulator in a .zip", file)
	}
	var permit struct {
		URL    string `json:"url"`
		Permit string `json:"permit"`
	}
	if err := p.call(ctx, true, http.MethodPost, "/v1/phones/apps", map[string]any{"file_name": filepath.Base(file), "bytes": info.Size()}, &permit); err != nil {
		return a, err
	}
	to, err := url.Parse(permit.URL)
	if err != nil || !strings.HasPrefix(to.Path, "/v1/phones/apps/") {
		return a, fmt.Errorf("the service at %s says no place for the file", p.c.base)
	}
	p.say("sending %s, %d MB", printable(filepath.Base(file)), (info.Size()+1<<19)>>20)
	err = p.c.put(ctx, to.Path, permit.Permit, file, info.Size(), &a)
	return a, err
}

func (p *phoneTool) make(ctx context.Context, platform, size, name string, files []string) error {
	for _, file := range files {
		is := map[string]string{".apk": "android", ".zip": "ios"}[strings.ToLower(filepath.Ext(file))]
		if platform == "" {
			platform = is
		}
		if is != "" && is != platform {
			return usagef("%s is for the other kind of phone", file)
		}
	}
	switch platform {
	case "":
		platform = "android"
	case "android", "ios":
	default:
		return usagef("--platform is android or ios")
	}
	if size != "" {
		if err := p.sized(ctx, platform, size); err != nil {
			return err
		}
	}
	var sent []appSent
	for _, file := range files {
		one, err := p.send(ctx, file)
		if err != nil {
			return err
		}
		sent = append(sent, one)
	}
	order := map[string]any{"platform": platform, "name": name}
	if size != "" {
		order["size"] = size
	}
	if len(sent) > 0 {
		order["build_id"], order["artifact"] = sent[0].BuildID, sent[0].Artifact
	}
	var made phoneView
	if err := p.call(ctx, false, http.MethodPost, "/v1/phones", order, &made); err != nil {
		return err
	}
	kind := printable(made.Platform)
	if made.Size != "" {
		kind += " " + printable(made.Size)
	}
	fmt.Fprintf(p.out, "made %s, %s, id %s\n", quote(made.Name), kind, printable(made.ID))
	for i, one := range sent[min(1, len(sent)):] {
		if err := p.call(ctx, true, http.MethodPost, phonePath(made.ID)+"/apps", one, nil); err != nil {
			return fmt.Errorf("the phone is there, but without %s and what comes after it (\"iogrid phone bring\" adds it): %w", files[i+1], err)
		}
	}
	fmt.Fprintf(p.out, "\"iogrid phone open %s\" opens it\n", printable(made.ID))
	return nil
}

func (p *phoneTool) bring(ctx context.Context, who, file string) error {
	phone, err := p.phone(ctx, who)
	if err != nil {
		return err
	}
	sent, err := p.send(ctx, file)
	if err != nil {
		return err
	}
	var now phoneView
	if err := p.call(ctx, true, http.MethodPost, phonePath(phone.ID)+"/apps", sent, &now); err != nil {
		return err
	}
	fmt.Fprintf(p.out, "%s gets the app at its next opening, and \"iogrid phone open %s\" says it when the phone does not take it\n", quote(phone.Name), phone.ID)
	waits := false
	for _, a := range now.Apps {
		if a.Runs != nil {
			waits = true
			fmt.Fprintln(p.out, a.older(phone.ID))
		}
	}
	if !waits && phone.State == "running" {
		fmt.Fprintf(p.out, "it is open now: \"iogrid phone pause %s\", then \"iogrid phone open %s\"\n", phone.ID, phone.ID)
	}
	return nil
}

// leaves pauses a phone or deletes it.
func (p *phoneTool) leaves(ctx context.Context, who, how string) error {
	phone, err := p.phone(ctx, who)
	if err != nil {
		return err
	}
	method, path, said := http.MethodPost, phonePath(phone.ID)+"/pause", "%s is paused, and its minutes cost nothing from now on. Its apps and their files stay. "+
		"Open apps are closed, and what an app had not saved itself is gone: the next opening begins at the Home screen\n"
	if how == "delete" {
		method, path, said = http.MethodDelete, phonePath(phone.ID), "%s is deleted. For 7 days a person can bring it back on the website\n"
	}
	if err := p.call(ctx, true, method, path, nil, nil); err != nil {
		return err
	}
	p.forgets(phone.ID)
	fmt.Fprintf(p.out, said, quote(phone.Name))
	return nil
}

// open starts a phone and waits until it can be used. It goes on with one that is open.
func (p *phoneTool) open(ctx context.Context, who string, idle, most time.Duration, look string) (err error) {
	phone, err := p.phone(ctx, who)
	if err != nil {
		return err
	}
	whole := ctx
	ctx, cancel := context.WithTimeout(ctx, most)
	defer cancel()
	fresh := phone.State != "running"
	var opening struct {
		ID  string `json:"id"`
		Key string `json:"viewer_key"`
	}
	for waited := false; ; waited = true {
		if phone.State == "deleted" {
			return isDeleted(phone)
		}
		if phone.State != "saving" {
			if lost := phone.lost(); lost != "" && phone.State != "running" {
				if waited { // whoever waits for a save counts on it, so the older version does not open by itself
					return refuse(exitNotOpen, "%s. \"iogrid phone open %s\" opens it all the same", lost, phone.ID)
				}
				p.say("%s", lost)
			}
			err := p.call(ctx, true, http.MethodPost, phonePath(phone.ID)+"/open", map[string]any{"idle_seconds": int(idle.Seconds())}, &opening)
			var no *apiError
			if err == nil {
				break
			}
			if !errors.As(err, &no) || no.code != "saving" {
				return p.tooLong(whole, ctx, most, err)
			}
		}
		if !waited {
			p.say("the phone is paused, and its files are still being saved from the last time")
		}
		wait(ctx, 3*p.pause)
		if phone, err = p.phone(ctx, phone.ID); err != nil {
			return p.tooLong(whole, ctx, most, err)
		}
	}
	is := &pass{Phone: phone.ID, Name: phone.Name, Platform: phone.Platform, Service: p.c.base, Demo: opening.ID, Key: opening.Key, Idle: int(idle.Seconds())}
	if err := p.keeps(is); err != nil {
		return err
	}
	l, err := p.opened(ctx, is)
	if err != nil {
		// Nobody waits for it any more, so it shall not run without anybody. One that was open before belongs to somebody else, too.
		var no *phoneError
		if late := whole.Err() == nil && ctx.Err() != nil; fresh && !errors.As(err, &no) && !(late && p.comesAgain) {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(whole), 20*time.Second)
			defer cancel()
			if no := p.call(ctx, true, http.MethodPost, phonePath(phone.ID)+"/pause", nil, nil); no == nil {
				p.say("the phone is paused again")
				p.forgets(phone.ID)
			}
		}
		return p.tooLong(whole, ctx, most, err)
	}
	defer l.close()
	if look == "" && l.can("picture") {
		// A question is a touch, and to come is none: the time that the next line names begins now.
		if _, err := l.still(whole); err != nil {
			return err
		}
	}
	fmt.Fprintf(p.out, "%s is open. It pauses itself after %s without a command, and \"iogrid phone pause %s\" does it at once\n", quote(phone.Name), short(idle), phone.ID)
	if look != "" {
		return p.looks(whole, l, look)
	}
	if fresh { // before that nobody could say which apps the phone takes
		if phone, err = p.asks(whole, phone.ID)(); err != nil {
			fmt.Fprintln(p.out, p.unknown())
			return nil
		}
	}
	for _, line := range phone.notes() {
		fmt.Fprintln(p.out, line)
	}
	return nil
}

// tooLong says it when --max-wait is over.
func (p *phoneTool) tooLong(whole, ctx context.Context, most time.Duration, err error) error {
	if whole.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		if p.comesAgain {
			fmt.Fprintln(p.out, "the phone is not ready yet and goes on starting: open it again now, and this waits for it")
			return nil
		}
		return fmt.Errorf("the phone was not ready after %s, the time of --max-wait", short(most))
	}
	return err
}

func short(d time.Duration) string {
	text := d.String()
	if strings.HasSuffix(text, "m0s") {
		text = strings.TrimSuffix(text, "0s")
	}
	if strings.HasSuffix(text, "h0m") {
		text = strings.TrimSuffix(text, "0m")
	}
	return text
}

// on does something with a phone that is open.
func (p *phoneTool) on(ctx context.Context, who string, does func(context.Context, *phoneLine) error) error {
	is, err := p.passOf(ctx, who)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	l, err := p.comesBack(ctx, is)
	if err != nil {
		return err
	}
	defer l.close()
	return does(ctx, l)
}
