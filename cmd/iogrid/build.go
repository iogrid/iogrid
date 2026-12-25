package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	defaultBuildURL = "https://build.iogrid.org"
	keyHelp         = "https://github.com/iogrid/iogrid/blob/main/docs/how-to/submit-ios-build.md#the-api-key"
)

// Exit codes of "iogrid build" besides the one of the build command.
const (
	exitUsage     = 2
	exitTimeout   = 124
	exitService   = 125 // ioGrid could not do its part, or the tool could not
	exitCancelled = 130
)

const buildUsage = `iogrid build — build an app for the iPhone or for Android and get the result back

Usage:
  iogrid build --command CMD [options]
  iogrid build --attach BUILD_ID [--out DIR]

It packs the present folder without what .gitignore names, sends it to a trusted Mac
(for Android to a Linux machine on one), shows the log, and downloads the results. If
the connection is lost it goes on by itself. Ctrl-C cancels the build, and so does ioGrid when the tool is away for more
than 5 minutes.

Options:
  --command CMD         what to run, in the project folder, with bash
  --platform NAME       ios (default) or android
  --dir DIR             the project folder (default: the present one)
  --result PATTERN      what to bring back, relative to the project folder; can be
                        repeated. * matches in one folder, ** any number of folders
                        (default: .ipa, .xcarchive and simulator .app under build/; for
                        Android .apk, .aab, mapping.txt and test reports where Gradle puts them)
  --no-results          bring nothing back
  --out DIR             where the results go (default: iogrid-results)
  --xcode VERSION       see https://build.iogrid.org/v1/xcode-versions (default: latest);
                        not for Android
  --env NAME[=VALUE]    a setting for the build; without a value the one from your
                        environment. Shown in answers and logs
  --secret NAME         a secret for the build. Its value comes from your environment,
                        never from the command line; *** stands for it in the log. Not for
                        the key that signs an Android app: sign the result at home
  --timeout DURATION    limit for the build, from its begin to its results, 1m to 2h (default: 1h)
  --max-wait DURATION   cancel if no machine has begun by then (default: 24h). With --attach
                        only the tool ends
  --allow-key-file PATH send this file although it looks like a key or has a token in
                        it; can be repeated
  --detach              end as soon as the source is sent, and print the id of the build.
                        Nothing but its own limits ends the build then
  --attach BUILD_ID     go on with a build that was started before. From then on it
                        does not need the tool any more, and Ctrl-C only ends that

Environment:
  IOGRID_API_KEY        the API key for builds. ioGrid gives it to you; the one of
                        "iogrid login" is for the VPN and does not work here
  IOGRID_BUILD_URL      another address of the service
  IOGRID_BUILD_COMMAND, IOGRID_BUILD_RESULTS, IOGRID_BUILD_ENV, IOGRID_BUILD_SECRETS,
  IOGRID_BUILD_ALLOW_KEY_FILES
                        the same as the options, one entry in each line; a secret may
                        be NAME=VALUE there

Exit code: that of the command. 124: it ran out of time. 125: ioGrid could not do
its part. 130: cancelled. 2: wrong use.
`

// usageError is a mistake in how the tool was called.
type usageError struct{ error }

func usagef(format string, args ...any) error { return usageError{fmt.Errorf(format, args...)} }

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

type buildOptions struct {
	command, dir, out, xcode, attach string
	platform                         string // "android", or "" for the iPhone: only then an older service takes the order
	results, allow                   listFlag
	env, secrets                     map[string]string
	noResults, detach                bool
	inGitHub                         bool // the output is read by a runner of GitHub
	timeout, maxWait                 time.Duration
}

// lines returns the non-empty lines of an environment variable.
func lines(name string) []string {
	var out []string
	for _, l := range strings.Split(os.Getenv(name), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// varName is what the service takes as the name of a setting or a secret.
var varName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// addLines puts the entries of an environment variable of ours, NAME or NAME=VALUE in
// each line, into to. If the value of a secret has several lines, all but the first look
// like entries of their own. So an error tells where a line is and never what is in it.
func addLines(to map[string]string, variable string, secret bool) error {
	after := ""
	for i, l := range strings.Split(os.Getenv(variable), "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		name, value, given := strings.Cut(l, "=")
		bad := !varName.MatchString(name)
		if !given {
			value, given = os.LookupEnv(name)
			bad = bad || !given
		} else if secret {
			bad = bad || strings.Trim(value, "=") == "" // empty, or the end of a base64 text
		}
		if bad {
			return usagef("line %d of %s%s is neither NAME=VALUE nor the name of a variable that is set.\n"+
				"  A value has to be on one line. For a file: base64 < FILE | tr -d '\\n'", i+1, variable, after)
		}
		to[name] = value
		after = ", the one after " + name + ","
	}
	return nil
}

func parseBuild(args []string) (*buildOptions, error) {
	o := &buildOptions{env: map[string]string{}, secrets: map[string]string{}}
	var env, secrets listFlag
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.command, "command", os.Getenv("IOGRID_BUILD_COMMAND"), "")
	fs.StringVar(&o.dir, "dir", ".", "")
	fs.StringVar(&o.out, "out", "iogrid-results", "")
	fs.StringVar(&o.xcode, "xcode", "", "")
	fs.StringVar(&o.platform, "platform", "ios", "")
	fs.StringVar(&o.attach, "attach", "", "")
	fs.Var(&o.results, "result", "")
	fs.Var(&o.allow, "allow-key-file", "")
	fs.Var(&env, "env", "")
	fs.Var(&secrets, "secret", "")
	fs.BoolVar(&o.noResults, "no-results", false, "")
	fs.BoolVar(&o.detach, "detach", false, "")
	fs.DurationVar(&o.timeout, "timeout", 0, "")
	fs.DurationVar(&o.maxWait, "max-wait", 0, "")
	if err := fs.Parse(args); err != nil {
		return nil, usageError{err}
	}
	if fs.NArg() > 0 {
		return nil, usagef("unexpected %q; the command goes behind --command, in quotes", fs.Arg(0))
	}
	switch o.platform {
	case "ios":
		o.platform = ""
	case android:
		if o.xcode != "" {
			return nil, usagef("--xcode is not for Android: the project's Gradle files name its versions")
		}
	default:
		return nil, usagef("--platform is ios or android")
	}
	switch {
	case o.detach && o.attach != "":
		return nil, usagef("--detach and --attach exclude each other")
	case o.detach && o.maxWait != 0:
		return nil, usagef("--max-wait needs the tool, and --detach ends it")
	case o.attach != "":
		return o, nil
	}
	if strings.TrimSpace(o.command) == "" {
		return nil, usagef("--command is needed")
	}
	if len(o.results) == 0 {
		o.results = lines("IOGRID_BUILD_RESULTS")
	}
	o.allow = append(o.allow, lines("IOGRID_BUILD_ALLOW_KEY_FILES")...)
	switch {
	case o.noResults && len(o.results) > 0:
		return nil, usagef("--no-results and --result exclude each other")
	case o.noResults:
		o.results = listFlag{}
	case o.platform == android: // without patterns the service has its own
	case len(o.results) == 0:
		o.results = listFlag{"build/**/*.ipa", "build/**/*.xcarchive", "build/**/*-iphonesimulator/*.app"}
	}
	for _, s := range secrets {
		if strings.Contains(s, "=") {
			name, _, _ := strings.Cut(s, "=")
			return nil, usagef("--secret %s: only the name. A value on the command line can be seen by others; set the environment variable %s", name, name)
		}
	}
	add := func(to map[string]string, entry string) error {
		name, value, given := strings.Cut(entry, "=")
		if !given {
			value, given = os.LookupEnv(name)
		}
		if !given {
			return usagef("%s is not set in the environment", name)
		}
		to[name] = value
		return nil
	}
	if err := errors.Join(addLines(o.env, "IOGRID_BUILD_ENV", false), addLines(o.secrets, "IOGRID_BUILD_SECRETS", true)); err != nil {
		return nil, usageError{err}
	}
	for _, e := range env {
		if err := add(o.env, e); err != nil {
			return nil, err
		}
	}
	for _, s := range secrets {
		if err := add(o.secrets, s); err != nil {
			return nil, err
		}
	}
	for name, value := range o.secrets {
		if value == "" {
			return nil, usagef("the secret %s is empty; is it set?", name)
		}
		if o.platform == android && signsApps(name, value) {
			return nil, usagef("the secret %s looks like the key that signs your app, or its password. That key stays with you:\n"+
				"  the build returns the app without a signature, and you sign it at home", name)
		}
	}
	return o, nil
}

const android = "android"

// hostOf is what the texts call the machine that a build of the platform runs on.
func hostOf(platform string) string {
	if platform == android {
		return "machine"
	}
	return "Mac"
}

// cmdBuild returns the exit code.
func cmdBuild(args []string) int {
	hide()
	inGitHub := os.Getenv("GITHUB_ACTIONS") == "true"
	say := speaker(os.Stderr, inGitHub)
	o, err := parseBuild(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Print(buildUsage)
		return 0
	}
	if err != nil {
		say("%v\n  \"iogrid build --help\" shows the options.", err)
		return exitUsage
	}
	key := strings.TrimSpace(os.Getenv("IOGRID_API_KEY"))
	if key == "" {
		say("no API key: set IOGRID_API_KEY to your key for builds. How to get one:\n  %s", keyHelp)
		return exitUsage
	}
	// Git and what it starts have no use for them.
	for _, name := range append(slices.Collect(maps.Keys(o.secrets)), "IOGRID_API_KEY", "IOGRID_BUILD_SECRETS") {
		os.Unsetenv(name)
	}
	o.inGitHub = inGitHub
	base := os.Getenv("IOGRID_BUILD_URL")
	if base == "" {
		base = defaultBuildURL
	}
	// The second signal ends the tool at once.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop)
	return runBuild(ctx, newBuildClient(base, key, say), o, os.Stdout)
}

// noCommand breaks what a runner of GitHub takes for a command: "::" at the begin of a
// line, and "##[" anywhere. For it a line also begins after "\r".
var noCommand = strings.NewReplacer("::", ": :", "##[", "## [", "\r", " ")

// speaker returns what the tool itself says things with. A part of them may come from
// the service.
func speaker(to io.Writer, inGitHub bool) func(format string, args ...any) {
	return func(format string, args ...any) {
		text := fmt.Sprintf("iogrid: "+format+"\n", args...)
		if inGitHub {
			text = noCommand.Replace(text)
		}
		fmt.Fprint(to, text)
	}
}

// stopCommands makes a runner of GitHub take no commands from log until resume is called,
// so a package in the build cannot set anything in the job. Only the word ends it, and
// that is made here and told to nobody else. Without resume it ends with the step.
func stopCommands(log io.Writer) (resume func()) {
	word := rand.Text()
	fmt.Fprintf(log, "::stop-commands::%s\n", word)
	return func() { fmt.Fprintf(log, "::%s::\n", word) }
}

func runBuild(ctx context.Context, c *buildClient, o *buildOptions, log io.Writer) int {
	var id string
	b, err := startAndFollow(ctx, c, o, &id, log)
	interrupted := ctx.Err() != nil
	switch {
	case err == nil && !interrupted && o.detach:
		fmt.Fprintln(log, id)
		c.say("\"iogrid build --attach %s\" shows the build and brings its results", id)
		return 0
	case err == nil && !interrupted:
	case interrupted && o.attach != "":
		c.say("the build goes on; \"iogrid build --attach %s\" shows it again", o.attach)
		return exitCancelled
	default:
		var keys *keyFilesError
		var no *apiError
		code := exitService
		if interrupted {
			c.say("cancelled")
			code = exitCancelled
		} else {
			c.say("%v", err)
			if errors.As(err, &keys) || errors.As(err, &no) && (no.code == "validation_failed" || no.status == http.StatusRequestEntityTooLarge) {
				code = exitUsage
			}
		}
		if id == "" {
			return code
		}
		if o.attach != "" {
			c.say("the build goes on without the tool; \"iogrid build --attach %s\" shows it again", id)
			return code
		}
		if !interrupted && !errors.As(err, &endBuild{}) {
			// It may well go on, only we do not see it.
			c.say("\"iogrid build --attach %s\" goes on with the build%s", id, withoutUs(o))
			return code
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := c.cancel(ctx, id); err != nil {
			c.say("build %s was not cancelled: %v%s", id, err, withoutUs(o))
		}
		return code
	}

	if err := fetchResults(ctx, c, b, o); err != nil {
		c.say("%v\n  \"iogrid build --attach %s\" tries it again", err, id)
		return exitService
	}
	note := ""
	if b.StatusNote != "" {
		note = ": " + b.StatusNote
	}
	c.say("the build %s (exit code %d)%s", strings.ReplaceAll(b.Status, "_", " "), b.ExitCode, note)
	switch b.Status {
	case "succeeded":
		return 0
	case "timed_out":
		return exitTimeout
	case "cancelled":
		return exitCancelled
	case "failed":
		if b.ExitCode > 0 && b.ExitCode < 256 {
			return b.ExitCode
		}
	}
	return exitService
}

// lease is how long the tool may be away before ioGrid cancels the build. It asks for the
// build far more often, also while the log comes.
const lease = 5 * time.Minute

func withoutUs(o *buildOptions) string {
	if o.detach {
		return ""
	}
	return fmt.Sprintf(".\n  ioGrid cancels it when nobody has asked for it for %.0f minutes", lease.Minutes())
}

// startAndFollow returns the build once it has ended, or with --detach nothing once it
// has its source. It sets id as soon as the build is ordered or, with --attach, does not
// need the tool any more.
func startAndFollow(ctx context.Context, c *buildClient, o *buildOptions, id *string, log io.Writer) (*buildView, error) {
	if o.attach == "" {
		if err := start(ctx, c, o, id); err != nil || o.detach {
			return nil, err
		}
	} else if err := c.endLease(ctx, o.attach); err != nil {
		return nil, err
	} else {
		*id = o.attach
	}
	ctx, cancel := context.WithCancelCause(ctx)
	shown := make(chan struct{})
	var begun atomic.Bool
	go func() {
		defer close(shown)
		showWaiting(ctx, c, *id, hostOf(o.platform), o.maxWait, &begun, cancel)
	}()
	defer func() { cancel(nil); <-shown }() // it says nothing after the end
	if o.inGitHub {
		defer stopCommands(log)()
	}
	if err := c.follow(ctx, *id, noticed{log, &begun}); err != nil {
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		}
		return nil, err
	}
	return c.get(ctx, *id)
}

func start(ctx context.Context, c *buildClient, o *buildOptions, id *string) error {
	dir, err := filepath.Abs(o.dir)
	if err != nil {
		return err
	}
	// Results of an earlier build are no source.
	skip := ""
	if out, err := filepath.Abs(o.out); err == nil {
		if rel, err := filepath.Rel(dir, out); err == nil && filepath.IsLocal(rel) && rel != "." {
			skip = filepath.ToSlash(rel)
		}
	}
	allowed := make([]string, len(o.allow))
	for i, a := range o.allow {
		allowed[i] = filepath.ToSlash(filepath.Clean(a))
	}
	src, err := pack(ctx, dir, skip, allowed)
	if err != nil {
		var keys *keyFilesError
		if errors.As(err, &keys) && o.platform == android {
			return fmt.Errorf("%w\n  The key that signs your app stays with you: the build returns the app without a\n  signature, and you sign it at home.", err)
		}
		return err
	}
	defer os.Remove(src.path)
	c.say("packed %d files, %s", src.files, megabytes(src.size))
	order := buildRequest{
		Platform: o.platform, Source: "upload", BuildCommand: o.command, XcodeVersion: o.xcode, EnvVars: o.env, Secrets: o.secrets,
		ArtifactPaths: o.results, TimeoutSecs: int(o.timeout / time.Second),
	}
	if !o.detach {
		order.LeaseSecs = int(lease / time.Second)
	}
	b, err := c.submit(ctx, order)
	*id = b.BuildID
	if err != nil {
		return err
	}
	c.say("build %s", *id)
	if b.Warning != "" {
		c.say("warning: %s", b.Warning)
	} else if b.RoomLeft != nil {
		c.say("%d MB are left for the files of your builds", *b.RoomLeft>>20)
	}
	if err := c.upload(ctx, *id, src); err != nil {
		return endBuild{err}
	}
	c.say("the source is sent")
	return nil
}

// endBuild is an error after which the build is of no use any more.
type endBuild struct{ error }

func (e endBuild) Unwrap() error { return e.error }

// noticed is a log that says when something came: only a build that has begun has one.
type noticed struct {
	io.Writer
	begun *atomic.Bool
}

func (n noticed) Write(p []byte) (int, error) {
	n.begun.Store(true)
	return n.Writer.Write(p)
}

// showWaiting tells what the build waits for, until a host, a Mac or for Android a machine, has it,
// and calls cancel if that takes longer than maxWait (0: no limit of ours). Until the build ends it goes on
// asking, which tells the service that the tool is still there.
func showWaiting(ctx context.Context, c *buildClient, id, host string, maxWait time.Duration, begun *atomic.Bool, cancel context.CancelCauseFunc) {
	since, shown, say := time.Now(), "", c.say
	quiet := *c // follow tells when the service is away
	quiet.say = func(string, ...any) {}
	c = &quiet
	for {
		asking, stop := ctx, context.CancelFunc(func() {})
		if maxWait > 0 {
			asking, stop = context.WithTimeout(ctx, max(maxWait-time.Since(since), lastTry))
		}
		b, err := c.get(asking, id)
		stop()
		if ctx.Err() != nil || err == nil && b.ended() {
			return // the log says the same
		}
		if err == nil {
			host = hostOf(b.Platform) // with --attach only the service knows it
		}
		now, pause := "a "+host+" has the build", statusEvery
		switch {
		case err != nil && maxWait > 0 && time.Since(since) >= maxWait:
			if begun.Load() {
				maxWait = 0
				continue
			}
			// No endBuild: one may have begun, and somebody may still attach to it.
			cancel(fmt.Errorf("after %s the service does not say whether a %s has begun", maxWait, host))
			return
		case err != nil:
			// Only follow decides what is final. Until then the service has to hear of us, or
			// it takes us for gone.
			now = fmt.Sprintf("asking for the build: %v; trying again", err)
		case b.Status == "queued" || b.Status == "awaiting_source":
			now = "waiting: " + b.WaitingReason
			if b.QueuePosition > 0 {
				now += fmt.Sprintf(" (place %d in the queue)", b.QueuePosition)
			}
			if maxWait > 0 && time.Since(since) >= maxWait {
				cancel(endBuild{fmt.Errorf("no %s has begun within %s (%s)", host, maxWait, b.WaitingReason)})
				return
			}
		case b.Status == "running":
			pause = signEvery
			maxWait = 0 // it may wait once more, but one has begun
		}
		if now != shown {
			say("%s", now)
			shown = now
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

// statusEvery is how often the tool asks what a build waits for, signEvery how often
// while it runs. lastTry is how long an answer may take that comes after --max-wait. A test
// shortens them.
var statusEvery, signEvery, lastTry = 5 * time.Second, time.Minute, time.Minute

func fetchResults(ctx context.Context, c *buildClient, b *buildView, o *buildOptions) error {
	if len(b.Artifacts) == 0 {
		if b.ResultsNote != "" {
			c.say("no results: %s", b.ResultsNote)
		}
		return nil
	}
	_, err := os.Stat(o.out)
	isNew := errors.Is(err, os.ErrNotExist)
	if err := os.MkdirAll(o.out, 0o755); err != nil {
		return err
	}
	if isNew {
		// Git leaves the folder out then, and so do we: these results are no source of the
		// next build, wherever that puts its own.
		if err := os.WriteFile(filepath.Join(o.out, ".gitignore"), []byte("*\n"), 0o644); err != nil {
			return err
		}
	}
	for _, a := range b.Artifacts {
		if err := c.download(ctx, b.ID, a, o.out); err != nil {
			return err
		}
		c.say("%s (%s)", filepath.Join(o.out, a.Name), megabytes(a.Size))
	}
	return nil
}

func megabytes(n int64) string { return fmt.Sprintf("%.1f MB", float64(n)/1e6) }
