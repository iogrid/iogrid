package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
)

// A customer's own program, packed as an image, on somebody's computer
// (docs/contracts/programs-v1.md): iogrid up, run, ls, logs and stop. It has the address and
// the key of "iogrid build".

const programUsage = `iogrid up, run, ls, logs, stop — your own program on somebody's computer

Usage:
  iogrid up IMAGE [--port 8080] [options] [-- ARGUMENTS]   it stays until you stop it: when it ends, it begins again
  iogrid run IMAGE [--for 1h] [options] [-- ARGUMENTS]     it ends by itself
  iogrid ls [--all]                     what you have, --all also what is over
  iogrid logs PROGRAM [-f] [--copy N]   what it has written, -f goes on until it is over
  iogrid stop PROGRAM                   it has 10 seconds to end by itself

IMAGE lies in a registry that everybody can read, for example ghcr.io/example/app:1.
PROGRAM is its name, its id, or the first characters of that.

"up" waits until it is ready and then prints its address, alone on standard output. Requests
to it carry your API key: Authorization: Bearer $IOGRID_API_KEY. Ctrl-C ends only the waiting.
"run" shows what the program writes, and ends with its exit code. Ctrl-C stops the program.

Options of "up" and "run":
  --cpus N              processors (default: 1)
  --memory SIZE         for example 512M or 4G (default: 2G for each processor)
  --card SIZE           a graphics card with at least so much memory, for example 8G
  --processor NAME      amd64 or arm64 (default: whatever the image is for)
  --country CC          only in this country, two letters: DE
  --internet            it needs the internet. Without this it has no network at all
  --checked             only on a computer that ioGrid has looked at. With --set or ARGUMENTS it is always so.
                        Without --port nobody but its computer sees that the program runs, and you
                        pay on its word: take this to be sure
  --set NAME            a setting for the program. Its value comes from your environment, or you
                        are asked for it: never on the command line. Can be repeated
  --name NAME           what you call it

Only "up":
  --port N              where it takes requests (HTTP)
  --ready PATH          a path that answers with 2xx once it is ready, for example /health
  --copies N            1 to 10, each in another home: one goes off, the others go on
  --detach              do not wait until it is ready

Only "run":
  --for DURATION        it ends at the latest after this, 1s to 6h (default: 1h)

Environment:
  IOGRID_API_KEY        an API key for programs. One that you have made for builds orders builds
                        only
  IOGRID_BUILD_URL      another address of the service

Exit code of "run": that of the program. 124: its time was up. 125: ioGrid could not do its
part. 130: you stopped it. 2: wrong use.
`

// programOrder is the body of POST /v1/programs.
type programOrder struct {
	Name          string            `json:"name,omitempty"`
	Image         string            `json:"image"`
	Processor     string            `json:"processor,omitempty"`
	CPUs          int               `json:"cpus,omitempty"`
	MemoryMiB     int               `json:"memory_mib,omitempty"`
	CardMemoryMiB int               `json:"card_memory_mib,omitempty"`
	EndsAfterSecs int               `json:"ends_after_secs,omitempty"`
	Stays         bool              `json:"stays,omitempty"`
	Port          int               `json:"port,omitempty"`
	Ready         string            `json:"ready,omitempty"`
	Internet      bool              `json:"internet,omitempty"`
	Checked       bool              `json:"checked,omitempty"`
	Copies        int               `json:"copies,omitempty"`
	Country       string            `json:"country,omitempty"`
	Arguments     []string          `json:"arguments,omitempty"`
	Settings      map[string]string `json:"settings,omitempty"`
}

type programView struct {
	ID        string        `json:"id"`
	Name      string        `json:"name"`
	Order     programOrder  `json:"order"`
	State     string        `json:"state"`
	Reason    string        `json:"reason"`
	Copies    []programCopy `json:"copies"`
	URL       string        `json:"url"`
	PerMinute string        `json:"grid_per_minute"`
	Charged   string        `json:"grid_charged"`
	CreatedAt time.Time     `json:"created_at"`
	EndedAt   *time.Time    `json:"ended_at"`
}

type programCopy struct {
	Copy     int        `json:"copy"`
	State    string     `json:"state"`
	Reason   string     `json:"reason"`
	ReadyAt  *time.Time `json:"ready_at"`
	ExitCode *int       `json:"exit_code"`
}

// over says whether nothing happens any more. A word that this tool does not know is none of
// them: a later service may have more.
func (p *programView) over() bool {
	return slices.Contains([]string{"ended", "stopped", "failed", "gone"}, p.State)
}

func (p *programView) ready() (n int) {
	for _, c := range p.Copies {
		if c.State == "ready" {
			n++
		}
	}
	return n
}

// exitCode is that of the program itself.
func (p *programView) exitCode() (int, bool) {
	for _, c := range p.Copies {
		if c.ExitCode != nil && *c.ExitCode >= 0 {
			return *c.ExitCode, true
		}
	}
	return 0, false
}

// outOfTime says whether it was stopped because it had run for as long as was ordered. The
// service says that only in a sentence for people.
func (p *programView) outOfTime() bool {
	if p.State != "stopped" || p.EndedAt == nil || p.Order.EndsAfterSecs == 0 || len(p.Copies) == 0 || p.Copies[0].ReadyAt == nil {
		return false
	}
	return p.EndedAt.Sub(*p.Copies[0].ReadyAt) >= time.Duration(p.Order.EndsAfterSecs)*time.Second-2*time.Second
}

var programID = regexp.MustCompile(`^[0-9a-f]{32}$`)

type programOptions struct {
	order  programOrder
	sets   listFlag // names of settings, whose values are not read yet
	detach bool
}

// mebibytes is a size in the flags: 512M, 8G, 8GB.
type mebibytes int

func (m *mebibytes) String() string { return strconv.Itoa(int(*m)) }
func (m *mebibytes) Set(v string) error {
	number := strings.TrimSuffix(strings.TrimSuffix(strings.ToUpper(strings.TrimSpace(v)), "IB"), "B")
	unit := 1
	switch {
	case strings.HasSuffix(number, "G"):
		unit = 1024
	case !strings.HasSuffix(number, "M"):
		return errors.New("write it with its unit, for example 512M or 8G")
	}
	n, err := strconv.ParseFloat(number[:len(number)-1], 64)
	if err != nil || !(n > 0 && n <= 1<<20) {
		return errors.New("write a number and its unit, for example 512M or 8G")
	}
	*m = mebibytes(n * float64(unit))
	return nil
}

// parseProgram reads the arguments of "up" (stays) and "run". What stands behind "--" is the
// program's own.
func parseProgram(stays bool, args []string) (*programOptions, error) {
	o := &programOptions{order: programOrder{Stays: stays}}
	if i := slices.Index(args, "--"); i >= 0 {
		args, o.order.Arguments = args[:i], args[i+1:]
	}
	in := &o.order
	word := map[bool]string{true: "up", false: "run"}[stays]
	fs := flag.NewFlagSet(word, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&in.Name, "name", "", "")
	fs.IntVar(&in.CPUs, "cpus", 0, "")
	fs.Var((*mebibytes)(&in.MemoryMiB), "memory", "")
	fs.Var((*mebibytes)(&in.CardMemoryMiB), "card", "")
	fs.StringVar(&in.Processor, "processor", "", "")
	fs.StringVar(&in.Country, "country", "", "")
	fs.BoolVar(&in.Internet, "internet", false, "")
	fs.BoolVar(&in.Checked, "checked", false, "")
	fs.Var(&o.sets, "set", "")
	var runsFor time.Duration
	if stays {
		fs.IntVar(&in.Port, "port", 0, "")
		fs.StringVar(&in.Ready, "ready", "", "")
		fs.IntVar(&in.Copies, "copies", 0, "")
		fs.BoolVar(&o.detach, "detach", false, "")
	} else {
		fs.DurationVar(&runsFor, "for", time.Hour, "")
	}
	// The image may stand before the options, as people write it, or behind them.
	for {
		if err := fs.Parse(args); err != nil {
			return nil, usageError{err}
		}
		if fs.NArg() == 0 {
			break
		}
		if in.Image != "" {
			return nil, usagef("unexpected %q; what the program itself gets goes behind --", fs.Arg(0))
		}
		in.Image, args = fs.Arg(0), fs.Args()[1:]
	}
	if in.Image == "" {
		return nil, usagef("which image? For example: iogrid %s ghcr.io/example/app:1", word)
	}
	in.Country = strings.ToUpper(in.Country)
	if !stays {
		if runsFor < time.Second || runsFor > 6*time.Hour {
			return nil, usagef("--for is 1s to 6h. What shall run longer stays: iogrid up")
		}
		in.EndsAfterSecs = int(runsFor / time.Second)
	}
	for _, s := range o.sets {
		if name, _, given := strings.Cut(s, "="); given {
			return nil, usagef("--set %s: only the name. A value on the command line can be seen by others; set the environment variable %s", name, name)
		}
		if !varName.MatchString(s) {
			return nil, usagef("--set %q: a name has letters, digits and _", s)
		}
	}
	return o, nil
}

// readSettings takes the value of each setting from the environment, and else asks for it.
func (o *programOptions) readSettings(ask func(name string) (string, error)) error {
	for _, name := range o.sets {
		value, given := os.LookupEnv(name)
		if !given {
			var err error
			if value, err = ask(name); err != nil {
				return err
			}
		}
		if o.order.Settings == nil {
			o.order.Settings = map[string]string{}
		}
		o.order.Settings[name] = value
	}
	return nil
}

func newProgramClient(say func(string, ...any)) (*buildClient, error) {
	key := strings.TrimSpace(os.Getenv("IOGRID_API_KEY"))
	if key == "" {
		return nil, usagef("no API key: set IOGRID_API_KEY. How to get one:\n  %s", keyHelp)
	}
	c := newBuildClient(cmp.Or(os.Getenv("IOGRID_BUILD_URL"), defaultBuildURL), key, say)
	c.giveUp = 2 * time.Minute // nothing is lost here when the tool ends
	return c, nil
}

// cmdProgram is one of "up", "run", "ls", "logs" and "stop". It returns the exit code.
func cmdProgram(word string, args []string) int {
	return runWord(word, programUsage, func(ctx context.Context, say func(string, ...any)) (int, error) {
		return runProgram(ctx, word, args, say, os.Stdout)
	})
}

// runWord runs one command of the tool until it ends or somebody ends it, and returns the exit code.
func runWord(word, help string, run func(ctx context.Context, say func(string, ...any)) (int, error)) int {
	hide()
	say := speaker(os.Stderr, os.Getenv("GITHUB_ACTIONS") == "true")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop) // the second signal ends the tool at once
	code, err := run(ctx, say)
	var usage usageError
	switch {
	case err == nil:
	case errors.Is(err, flag.ErrHelp):
		fmt.Print(help)
		return 0
	case errors.As(err, &usage):
		say("%v\n  \"iogrid %s --help\" shows the options.", err, word)
		return exitUsage
	case ctx.Err() != nil:
		return exitCancelled
	default:
		say("%v", err)
		return exitService
	}
	return code
}

func runProgram(ctx context.Context, word string, args []string, say func(string, ...any), out io.Writer) (int, error) {
	if word == "up" || word == "run" {
		o, err := parseProgram(word == "up", args)
		if err != nil {
			return 0, err
		}
		c, err := newProgramClient(say)
		if err != nil {
			return 0, err
		}
		if err := o.readSettings(func(name string) (string, error) { return askHidden(ctx, name) }); err != nil {
			return 0, err
		}
		if word == "up" {
			return 0, c.up(ctx, o, out)
		}
		return c.run(ctx, o, out)
	}

	fs := flag.NewFlagSet(word, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	all, follow, copyNo := false, false, 1
	switch word {
	case "ls":
		fs.BoolVar(&all, "all", false, "")
	case "logs":
		fs.BoolVar(&follow, "f", false, "")
		fs.BoolVar(&follow, "follow", false, "")
		fs.IntVar(&copyNo, "copy", 1, "")
	}
	which := ""
	for {
		if err := fs.Parse(args); err != nil {
			return 0, usageError{err}
		}
		if fs.NArg() == 0 {
			break
		}
		if which != "" || word == "ls" {
			return 0, usagef("unexpected %q", fs.Arg(0))
		}
		which, args = fs.Arg(0), fs.Args()[1:]
	}
	if which == "" && word != "ls" {
		return 0, usagef("which program? \"iogrid ls\" shows them")
	}
	c, err := newProgramClient(say)
	if err != nil {
		return 0, err
	}
	switch word {
	case "ls":
		return 0, c.listPrograms(ctx, all, out)
	case "logs":
		id, err := c.findProgram(ctx, which, false)
		if err != nil {
			return 0, err
		}
		return 0, c.programLog(ctx, id, copyNo, follow, out)
	default:
		id, err := c.findProgram(ctx, which, true)
		if err != nil {
			return 0, err
		}
		p, err := c.stopProgram(ctx, id)
		if err == nil {
			say("%s is stopped. So far it has cost %s GRID", p.title(), cmp.Or(p.Charged, "0"))
		}
		return 0, err
	}
}

// title is how the tool calls it: with its name if it has one, and so much of its id as finds it.
func (p *programView) title() string {
	id := p.ID[:min(8, len(p.ID))]
	if p.Name != "" {
		return p.Name + " (" + id + ")"
	}
	return id
}

func programPath(id string) string { return "/v1/programs/" + id }

func (c *buildClient) orderProgram(ctx context.Context, in programOrder) (*programView, error) {
	var p programView
	err := c.callOnce(ctx, "ordering the program", http.MethodPost, "/v1/programs", rand.Text(), in, &p)
	if err == nil && !programID.MatchString(p.ID) {
		err = fmt.Errorf("the service at %s calls the program %.80q, and that is no id", c.base, p.ID)
	}
	return &p, err
}

func (c *buildClient) stopProgram(ctx context.Context, id string) (*programView, error) {
	var p programView
	return &p, c.call(ctx, "stopping the program", http.MethodDelete, programPath(id), nil, &p)
}

func (c *buildClient) programs(ctx context.Context) ([]programView, error) {
	var all struct {
		Programs []programView `json:"programs"`
	}
	return all.Programs, c.call(ctx, "asking for the programs", http.MethodGet, "/v1/programs", nil, &all)
}

// findProgram returns the id of the one that which names: its id, the beginning of it, or its
// name. live: only one that is not over.
func (c *buildClient) findProgram(ctx context.Context, which string, live bool) (string, error) {
	if programID.MatchString(which) {
		return which, nil
	}
	all, err := c.programs(ctx)
	if err != nil {
		return "", err
	}
	var found []programView
	for _, p := range all {
		if programID.MatchString(p.ID) && (p.Name == which || len(which) >= 4 && strings.HasPrefix(p.ID, which)) && (!live || !p.over()) {
			found = append(found, p)
		}
	}
	// A name may have been used before: the one that is there now is meant.
	if now := slices.DeleteFunc(slices.Clone(found), func(p programView) bool { return p.over() }); len(now) > 0 {
		found = now
	} else if len(found) > 1 {
		found = found[:1] // all of them are over, and the newest is the first
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("there is no program %.80q. \"iogrid ls\" shows what you have", which)
	case 1:
		return found[0].ID, nil
	}
	return "", fmt.Errorf("%.80q names %d programs. Take the id of one, \"iogrid ls\" shows them", which, len(found))
}

func (c *buildClient) listPrograms(ctx context.Context, all bool, out io.Writer) error {
	programs, err := c.programs(ctx)
	if err != nil {
		return err
	}
	if !all {
		programs = slices.DeleteFunc(programs, func(p programView) bool { return p.over() })
	}
	if len(programs) == 0 {
		c.say("nothing runs. \"iogrid up IMAGE --port 8080\" starts something that stays")
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ID\tNAME\tIMAGE\tSTATE\tREADY\tGRID/MIN\tGRID SO FAR\tADDRESS")
	for _, p := range programs {
		image, _, _ := strings.Cut(p.Order.Image, "@")
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d/%d\t%s\t%s\t%s\n", p.ID[:min(8, len(p.ID))], cmp.Or(p.Name, "-"), image, p.State,
			p.ready(), max(p.Order.Copies, 1), cmp.Or(p.PerMinute, "-"), cmp.Or(p.Charged, "0"), cmp.Or(p.URL, "-"))
	}
	return w.Flush()
}

// up orders a program that stays, waits until it is ready, and prints its address.
func (c *buildClient) up(ctx context.Context, o *programOptions, out io.Writer) error {
	p, err := c.orderProgram(ctx, o.order)
	if err != nil {
		return c.perhapsOrdered(ctx, err)
	}
	id := p.ID
	c.sayPrice(p)
	if !o.detach {
		steps := newStepLine(os.Stderr)
		p, err = c.watchProgram(ctx, id, func(p *programView) bool {
			steps.show(p)
			return p.State == "ready" || p.over()
		})
		steps.end()
		if ctx.Err() != nil {
			c.say("it goes on without the tool, and costs from the moment it is ready.\n"+
				"  \"iogrid ls\" shows it, \"iogrid stop %s\" ends it", id[:8])
			return ctx.Err()
		}
		if err != nil {
			return c.leftAlone(id, err)
		}
		if p.over() {
			return fmt.Errorf("%s does not run: %s. \"iogrid logs %s\" shows what it has written", p.title(), p.why(), id[:8])
		}
		if n := p.ready(); n < p.Order.Copies {
			c.say("%d of %d copies are ready, the others follow", n, p.Order.Copies)
		}
		c.say("%s is ready. \"iogrid stop %s\" ends it", p.title(), id[:8])
	}
	_, err = fmt.Fprintln(out, cmp.Or(p.URL, id))
	return err
}

// perhapsOrdered: whoever ends the tool while it orders does not know whether the order has arrived.
func (c *buildClient) perhapsOrdered(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		c.say("the order may have arrived. \"iogrid ls\" shows it, and \"iogrid stop\" ends it")
	}
	return err
}

// leftAlone: the tool ends because it does not reach the service, and the program knows nothing of it.
func (c *buildClient) leftAlone(id string, err error) error {
	c.say("the program may go on, and cost. \"iogrid ls\" shows it, \"iogrid stop %s\" ends it", id[:8])
	return err
}

func (c *buildClient) sayPrice(p *programView) {
	c.say("%s is ordered: %s GRID a minute, from the moment it is ready", p.title(), cmp.Or(p.PerMinute, "?"))
}

// why is one sentence without its full stop: how it ended.
func (p *programView) why() string {
	if p.Reason != "" {
		return strings.TrimRight(p.Reason, ".")
	}
	if code, ok := p.exitCode(); ok {
		return fmt.Sprintf("it ended by itself with exit code %d", code)
	}
	return "it is " + p.State
}

// run orders a program that ends, shows what it writes, and returns its exit code.
func (c *buildClient) run(ctx context.Context, o *programOptions, out io.Writer) (int, error) {
	p, err := c.orderProgram(ctx, o.order)
	if err != nil {
		return 0, c.perhapsOrdered(ctx, err)
	}
	id := p.ID
	c.sayPrice(p)
	log := &programLog{c: c, id: id, copyNo: 1}
	follow, enough := context.WithCancel(ctx)
	followed := make(chan error, 1)
	go func() { followed <- log.follow(follow, out) }()
	steps := newStepLine(os.Stderr)
	p, err = c.watchProgram(ctx, id, func(p *programView) bool {
		if p.State == "waiting" || p.State == "fetching" {
			steps.show(p)
		} else {
			steps.end() // from here on the program itself has something to say
		}
		return p.over()
	})
	steps.end()
	enough()
	lost := <-followed

	if ctx.Err() != nil {
		// The one that has ended is spent, and somebody pays until this has arrived.
		late, done := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer done()
		if _, err := c.stopProgram(late, id); err != nil {
			c.say("it is NOT stopped, and goes on until its time is up. \"iogrid stop %s\" ends it: %v", id[:8], err)
			return exitService, nil
		}
		c.say("stopped")
		return exitCancelled, nil
	}
	if err != nil {
		return 0, c.leftAlone(id, err)
	}
	if lost != nil && !errors.Is(lost, context.Canceled) {
		c.say("%v", lost)
	}
	if err := log.rest(ctx, out); err != nil {
		c.say("the end of the log is missing: %v", err)
	}
	if code, ok := p.exitCode(); ok {
		return code, nil
	}
	c.say("%s", p.why())
	if p.outOfTime() {
		return exitTimeout, nil
	}
	return exitService, nil
}

// watchProgram asks for it every 2 seconds until enough says so.
func (c *buildClient) watchProgram(ctx context.Context, id string, enough func(*programView) bool) (*programView, error) {
	for {
		var p programView
		if err := c.call(ctx, "asking for the program", http.MethodGet, programPath(id), nil, &p); err != nil {
			return nil, err
		}
		if enough(&p) {
			return &p, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * c.first):
		}
	}
}

// programLog reads what one copy writes, from where it has stopped before.
type programLog struct {
	c      *buildClient
	id     string
	copyNo int
	from   int64
	run    string
}

// next returns what is new, and waits up to so many seconds for it. What it returns is read, also beside an error: ctx may
// have ended just then, and nobody gives that text again.
func (l *programLog) next(ctx context.Context, wait int) (text []byte, err error) {
	err = l.c.retry(ctx, "reading the log", func(func()) error {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		path := fmt.Sprintf("%s/logs?copy=%d&from=%d", programPath(l.id), l.copyNo, l.from)
		if wait > 0 {
			path += fmt.Sprintf("&wait=%d", wait)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.c.base+path, nil)
		if err != nil {
			return err
		}
		resp, err := l.c.do(req)
		var no *apiError
		if errors.As(err, &no) && no.status == http.StatusNotFound {
			text = nil // it had no computer yet, so it has written nothing
			return nil
		}
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		got, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			return err
		}
		text = got
		run, from := resp.Header.Get("Iogrid-Run"), l.from
		if l.run != "" && run != l.run && from > 0 {
			// Its computer went away, and it writes anew on another one.
			l.run, l.from, text = run, 0, nil
			l.c.say("it goes on on another computer, and its log begins anew")
			return nil
		}
		l.run, l.from = run, from+int64(len(text))
		if n, err := strconv.ParseInt(resp.Header.Get("Iogrid-Next"), 10, 64); err == nil && n >= from {
			l.from = n
		}
		return nil
	})
	return text, err
}

// follow writes to out what comes, until ctx ends.
func (l *programLog) follow(ctx context.Context, out io.Writer) error {
	for {
		text, err := l.next(ctx, 20)
		if _, err := out.Write(text); err != nil {
			return err
		}
		if err != nil {
			return err
		}
		if len(text) > 0 {
			continue
		}
		select { // a service that does not wait is not asked without a pause
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(l.c.first):
		}
	}
}

// rest writes to out what is there already.
func (l *programLog) rest(ctx context.Context, out io.Writer) error {
	for {
		run := l.run
		text, err := l.next(ctx, 0)
		if _, err := out.Write(text); err != nil {
			return err
		}
		if err != nil {
			return err
		}
		if len(text) == 0 && (run == "" || run == l.run) {
			return nil
		}
	}
}

func (c *buildClient) programLog(ctx context.Context, id string, copyNo int, follow bool, out io.Writer) error {
	log := &programLog{c: c, id: id, copyNo: copyNo}
	if !follow {
		var p programView // for one that is not there has no empty log
		if err := c.call(ctx, "asking for the program", http.MethodGet, programPath(id), nil, &p); err != nil {
			return err
		}
	} else {
		going, enough := context.WithCancel(ctx)
		followed := make(chan error, 1)
		go func() { followed <- log.follow(going, out) }()
		_, err := c.watchProgram(ctx, id, (*programView).over)
		enough()
		if lost := <-followed; err == nil && !errors.Is(lost, context.Canceled) {
			err = lost
		}
		if err != nil {
			return err
		}
	}
	return log.rest(ctx, out)
}
