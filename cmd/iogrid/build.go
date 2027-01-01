package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	_ "embed"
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
	"unicode/utf8"
)

const (
	defaultBuildURL = "https://build.iogrid.org"
	defaultOut      = "iogrid-results"
	keyHelp         = "https://github.com/iogrid/iogrid/blob/main/docs/how-to/submit-ios-build.md#the-api-key"
)

// Exit codes of "iogrid build" besides the one of the build command.
const (
	exitUsage      = 2
	exitTestFlight = 122 // the app is not ready in TestFlight, and it is known why
	exitUnproven   = 123 // the files are not signed as --signed-by wants it
	exitTimeout    = 124
	exitService    = 125 // ioGrid could not do its part, or the tool could not
	exitCancelled  = 130
)

const buildUsage = `iogrid build — build an app for the iPhone or for Android and get the result back

Usage:
  iogrid build --command CMD [options]
  iogrid build --test SCHEME [--device NAME] [options]
  iogrid build --attach BUILD_ID [--out DIR] [--signed-by KEY --nonce VALUE]
  iogrid build verify --signed-by KEY [DIR]    ("iogrid build verify --help")
  iogrid build testflight BUILD_ID             ("iogrid build testflight --help")
  iogrid build apple-key                       ("iogrid build apple-key --help")

It packs the present folder without what .gitignore names, sends it to a trusted Mac
(for Android to a Linux machine on one), shows the log, and downloads the results. If
the connection is lost it goes on by itself. Ctrl-C cancels the build, and so does
ioGrid when the tool is away for more than 5 minutes.

Options:
  --command CMD         what to run, in the project folder, with bash
  --test SCHEME         instead of --command: run the tests of this scheme of Xcode on a
                        simulated iPhone. What comes back, also when a test fails:
                        build/tests.xcresult, the report for Xcode; build/tests.mp4, a film
                        of the iPhone; build/screenshots/*.png, the pictures of the tests.
                        The exit code is the one of xcodebuild
  --device NAME         the simulator for --test, for example "iPhone 17" (default: the
                        newest iPhone there)
  --platform NAME       ios (default) or android
  --dir DIR             the project folder (default: the present one). --project-directory
                        is the same
  --result PATTERN      what to bring back, relative to the project folder; can be
                        repeated. * matches in one folder, ** any number of folders
                        (default: .ipa, .xcarchive and simulator .app under build/; for
                        Android .apk, .aab, mapping.txt and test reports where Gradle puts them)
  --no-results          bring nothing back, also not the test reports of a failed build that
                        would come by themselves (--test, Android)
  --result-on-failure PATTERN
                        what to bring back when the command ends with something else than
                        0 or runs out of time, for example a report of the tests; can be
                        repeated (default: nothing; see --test; for Android the reports and
                        results of tests where Gradle puts them). A file that does not come
                        changes no exit code. When the time was over, one that was still being written
                        is not complete. Nothing comes back of a build that was cancelled
                        or whose Mac is gone
  --out DIR             where the results go (default: iogrid-results). What comes back of
                        a failed build goes beside it, into DIR-on-failure
  --signed-by KEY       take only results that the Mac with this public key has signed as
                        those of this build: a file, or the text itself. Can be repeated.
                        The same holds for the files of a failed build, only that the
                        exit code stays the one of the command when they are refused.
                        The key comes from the owner of the Mac, not from this service.
                        It is not the one in the app, which stays yours to sign.
                        DIR may then hold nothing but results, and DIR-on-failure
                        nothing but the files of a failed build
  --nonce VALUE         --attach with --signed-by needs it: take only what was signed for
                        the order with this random value. The tool names it when it has
                        ordered. It has a checksum of the order in it, so the source, the
                        command and all the rest are compared. If there is none, because
                        the build was ordered without the tool: --nonce none. Then the
                        tool shows the order and says that it did not compare it
  --xcode VERSION       see https://build.iogrid.org/v1/xcode-versions (default: latest);
                        not for Android
  --env NAME[=VALUE]    a setting for the build; without a value the one from your
                        environment. Shown in answers and logs
  --secret NAME         a secret for the build. Its value comes from your environment,
                        never from the command line; *** stands for it in the log. Not for
                        the key that signs an Android app: sign the result at home
  --testflight          when the build has succeeded, send its app to TestFlight in your own
                        Apple account, and wait until Apple has decided. ioGrid needs an
                        Apple key of yours for that: "iogrid build apple-key --help"
  --no-wait             with --testflight: end as soon as the app is on its way
  --timeout DURATION    limit for the build, from its begin to its results, 1m to 2h (default: 1h)
  --max-wait DURATION   cancel if no machine has begun by then (default: 24h). With --attach
                        only the tool ends
  --allow-key-file PATH send this file although it looks like a key or has a token in
                        it; can be repeated
  --detach              end as soon as the source is sent, and print the id of the build.
                        With --signed-by a second line is the whole command that brings
                        the results, for a script. Nothing but its own limits ends the
                        build then
  --attach BUILD_ID     go on with a build that was started before. From then on it
                        does not need the tool any more, and Ctrl-C only ends that

Environment:
  IOGRID_API_KEY        the API key for builds. You make it on https://iogrid.org; the one
                        of "iogrid login" is for the VPN and does not work here
  IOGRID_BUILD_URL      another address of the service
  IOGRID_BUILD_COMMAND, IOGRID_BUILD_RESULTS, IOGRID_BUILD_ENV, IOGRID_BUILD_SECRETS,
  IOGRID_BUILD_ALLOW_KEY_FILES, IOGRID_BUILD_RESULTS_ON_FAILURE
                        the same as the options, one entry in each line; a secret may
                        be NAME=VALUE there

Exit code: that of the command. 122: the build is good, but its app is not ready in
TestFlight (--testflight). 123: the results are not signed as --signed-by wants it. 124:
it ran out of time. 125: ioGrid could not do its part. 130: cancelled.
2: wrong use.
`

// usageError is a mistake in how the tool was called.
type usageError struct{ error }

// Unwrap shows what the flags say: flag.ErrHelp is no mistake.
func (e usageError) Unwrap() error { return e.error }

func usagef(format string, args ...any) error { return usageError{fmt.Errorf(format, args...)} }

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

type buildOptions struct {
	command, dir, out, xcode, attach string
	platform                         string // "android", or "" for the iPhone: only then an older service takes the order
	results, onFailure, allow        listFlag
	env, secrets                     map[string]string
	noResults, detach                bool
	testFlight, noWait               bool
	inGitHub                         bool // the output is read by a runner of GitHub
	timeout, maxWait                 time.Duration
	signedBy                         []macKey
	// What the tool has ordered and sent, for comparing it with what was signed. For the
	// nonce see newNonce.
	orderedID, sentSHA256, nonce string
	last                         []string // see makeRoom
	lastSaid                     []byte   // the statement about them
	lastSaidOnFailure            []byte   // the one in outOnFailure
}

// outOnFailure is the folder for the files of a failed build. It is not the one of the
// results: nobody should take them for good ones, and --signed-by lets nothing else in there.
func (o *buildOptions) outOnFailure() string {
	out := filepath.Clean(o.out)
	switch filepath.Base(out) {
	case ".", "..", string(filepath.Separator):
		return filepath.Join(out, "on-failure")
	}
	return out + "-on-failure"
}

// noNonce is what somebody says with --attach who has no random value. It has to be said:
// without the value nobody compares the order, and the exit code is 0 all the same.
const noNonce = "none"

// attachTo is the command that goes on with the build id, for a person. It names the folder if
// that is not the usual one, or the results would go there.
func (o *buildOptions) attachTo(id string) string {
	line := "iogrid build --attach " + id
	if o.out != "" && o.out != defaultOut {
		line += " --out " + quoted(o.out)
	}
	if len(o.signedBy) > 0 {
		line += " --signed-by KEY --nonce " + cmp.Or(o.nonce, noNonce)
	}
	if o.testFlight {
		line += " --testflight"
	}
	return line
}

// quoted is text as one word of a shell.
func quoted(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

// attachLine is the whole command, for a shell: with the keys themselves and the folder.
func (o *buildOptions) attachLine(id string) string {
	line := "iogrid build --attach " + id + " --out " + quoted(o.out)
	for _, k := range o.signedBy {
		line += " --signed-by " + k.line()
	}
	return line + " --nonce " + o.nonce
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
	var env, secrets, signedBy listFlag
	var scheme, device string
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.command, "command", os.Getenv("IOGRID_BUILD_COMMAND"), "")
	fs.StringVar(&scheme, "test", "", "")
	fs.StringVar(&device, "device", "", "")
	fs.StringVar(&o.dir, "dir", ".", "")
	fs.StringVar(&o.dir, "project-directory", ".", "") // so the GitHub action calls it
	fs.StringVar(&o.out, "out", defaultOut, "")
	fs.StringVar(&o.xcode, "xcode", "", "")
	fs.StringVar(&o.platform, "platform", "ios", "")
	fs.StringVar(&o.attach, "attach", "", "")
	fs.Var(&o.results, "result", "")
	fs.Var(&o.onFailure, "result-on-failure", "")
	fs.Var(&o.allow, "allow-key-file", "")
	fs.Var(&env, "env", "")
	fs.Var(&secrets, "secret", "")
	fs.Var(&signedBy, "signed-by", "")
	fs.StringVar(&o.nonce, "nonce", "", "")
	fs.BoolVar(&o.noResults, "no-results", false, "")
	fs.BoolVar(&o.detach, "detach", false, "")
	fs.BoolVar(&o.testFlight, "testflight", false, "")
	fs.BoolVar(&o.noWait, "no-wait", false, "")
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
	var err error
	if o.signedBy, err = macKeys(signedBy); err != nil {
		return nil, err
	}
	withNonce := false
	fs.Visit(func(f *flag.Flag) { withNonce = withNonce || f.Name == "nonce" })
	switch {
	case withNonce && (o.attach == "" || len(o.signedBy) == 0):
		return nil, usagef("--nonce goes with --attach and --signed-by; for a new build the tool makes the value itself")
	case o.detach && o.attach != "":
		return nil, usagef("--detach and --attach exclude each other")
	case o.detach && o.maxWait != 0:
		return nil, usagef("--max-wait needs the tool, and --detach ends it")
	case o.detach && o.testFlight:
		return nil, usagef("--testflight needs the tool, and --detach ends it. Send the app when the build has ended: iogrid build testflight BUILD_ID")
	case o.noWait && !o.testFlight:
		return nil, usagef("--no-wait goes with --testflight. To end the tool as soon as the source is sent: --detach")
	case o.attach != "" && len(o.signedBy) > 0:
		return o, o.readNonce()
	case o.attach != "":
		return o, nil
	}
	switch {
	case !o.testFlight:
	case o.platform == android:
		return nil, usagef("--testflight is for the iPhone")
	case scheme != "":
		return nil, usagef("--testflight sends an app, and --test makes none")
	case o.noResults:
		return nil, usagef("--testflight and --no-results exclude each other: the app is a result")
	}
	switch given := strings.TrimSpace(o.command) != ""; {
	case scheme != "" && given:
		return nil, usagef("--test makes the command itself: leave out --command and IOGRID_BUILD_COMMAND")
	case scheme != "" && o.platform == android:
		return nil, usagef("--test is for the iPhone. For Android: --command './gradlew test'")
	case scheme != "":
		o.command = testCommand(scheme, device)
	case device != "":
		return nil, usagef("--device goes with --test")
	case !given:
		return nil, usagef("--command or --test is needed")
	}
	if len(o.results) == 0 {
		o.results = lines("IOGRID_BUILD_RESULTS")
	}
	if len(o.onFailure) == 0 {
		o.onFailure = lines("IOGRID_BUILD_RESULTS_ON_FAILURE")
	}
	o.allow = append(o.allow, lines("IOGRID_BUILD_ALLOW_KEY_FILES")...)
	switch {
	case o.noResults && len(o.results) > 0:
		return nil, usagef("--no-results and --result exclude each other")
	case o.noResults && len(o.signedBy) > 0:
		return nil, usagef("--no-results and --signed-by exclude each other: when all goes well, nothing would come back that the Mac has signed.\n" +
			"  Name a result that comes then, for example a log")
	case o.noResults:
		o.results = listFlag{}
	case scheme != "":
		if len(o.results) == 0 {
			o.results = slices.Clone(testResults)
		}
		if len(o.onFailure) == 0 {
			o.onFailure = slices.Clone(testResults)
		}
	case o.platform == android:
		// Whoever orders has to ask for the files of a failed build, for the time that they take is
		// paid. Without them nobody sees the film of a test that failed, so the tool asks.
		if len(o.onFailure) == 0 {
			o.onFailure = slices.Clone(androidOnFailure)
		}
		// Without patterns of results the service has its own. The Mac signs those that it was
		// given, and only what the tool has named can be compared with them.
		if len(o.results) == 0 && len(o.signedBy) > 0 {
			o.results = slices.Clone(androidResults)
		}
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
	if len(o.signedBy) > 0 {
		// In JSON such a text becomes another one, and that is what the Mac would sign.
		texts := slices.Concat(listFlag{o.command, o.xcode}, o.results, o.onFailure, slices.Collect(maps.Keys(o.secrets)))
		for name, value := range o.env {
			texts = append(texts, name, value)
		}
		for _, text := range texts {
			if !utf8.ValidString(text) {
				return nil, usagef("%.60q is no UTF-8 text, so the Mac cannot sign it as it is", text)
			}
		}
	}
	return o, nil
}

// testScheme runs the tests of a scheme, films them and takes their pictures out of the report.
//
//go:embed test-scheme.sh
var testScheme string

// testResults is what comes back then, however the tests end.
var testResults = listFlag{"build/tests.xcresult", "build/tests.mp4", "build/screenshots/*.png"}

func testCommand(scheme, device string) string {
	return "scheme=" + quoted(scheme) + "\ndevice=" + quoted(device) + "\n" + testScheme
}

const android = "android"

// What comes back of a build for Android when the customer names no patterns
// (docs/contracts/builds-v1/vectors.json, "results"). The service has the same for the results of
// an order without any, and nothing for a build that fails.
var (
	androidResults = listFlag{"**/build/outputs/apk/**/*.apk", "**/build/outputs/bundle/**/*.aab",
		"**/build/outputs/mapping/**/mapping.txt", "**/build/reports/**", "**/build/test-results/**/*.xml"}
	androidOnFailure = listFlag{"**/build/reports/**", "**/build/test-results/**/*.xml"}
)

// hostOf is what the texts call the machine that a build of the platform runs on.
func hostOf(platform string) string {
	if platform == android {
		return "machine"
	}
	return "Mac"
}

// noneCan says that nothing connected can do it, and what kind could, if the service knows one.
func noneCan(host, do, could string) string {
	said := "no connected " + host + " can " + do + " right now"
	if could != "" {
		said += ", " + printable(could) + " can"
	}
	return said
}

// readNonce reads what --attach was given as --nonce. A part of a value, or one that is
// forgotten, has no checksum of an order, and the results of any order would do.
func (o *buildOptions) readNonce() error {
	const none = "If there is none, because the build was ordered without the tool or the value is lost: --nonce none.\n" +
		"  Then the tool only shows what was ordered, and you have to compare it"
	o.nonce = strings.TrimSpace(o.nonce)
	switch {
	case o.nonce == noNonce:
		o.nonce = ""
	case o.nonce == "":
		return usagef("--attach with --signed-by needs --nonce VALUE, the value that the tool named when it ordered the build:\n"+
			"  with it the results are compared with your order. %s", none)
	case !nonceWithOrder.MatchString(o.nonce):
		return usagef("--nonce %.90q is not a whole value of the tool: that is 26 characters, a \"-\" and 43 more. Copy it again.\n  %s", o.nonce, none)
	}
	return nil
}

// cmdBuild returns the exit code.
func cmdBuild(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "verify":
			return cmdVerify(args[1:])
		case "testflight", "apple-key":
			return cmdTestFlight(args[0], args[1:])
		}
	}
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
	if o.testFlight {
		if code := c.needAppleKey(ctx); code != 0 {
			return code
		}
	}
	if len(o.signedBy) > 0 && !o.detach {
		var err error
		if o.last, err = makeRoom(o.out); err == nil && len(o.onFailure) > 0 {
			_, err = makeRoom(o.outOnFailure())
		}
		if err != nil {
			c.say("%v", err)
			return exitUsage
		}
		if o.attach != "" {
			// Nobody knows yet whether that build has failed. So what a stranger has there ends
			// nothing here, and is named when files come.
			_, _ = makeRoom(o.outOnFailure())
		}
		o.lastSaid, o.lastSaidOnFailure = statementIn(o.out), statementIn(o.outOnFailure())
	}
	b, err := startAndFollow(ctx, c, o, &id, log)
	if id != "" && !o.detach && (b == nil || len(b.ArtifactsOnFailure) == 0) {
		o.sayOlder(c, nil)
	}
	interrupted := ctx.Err() != nil
	switch {
	case err == nil && !interrupted && o.detach:
		lines := id + "\n"
		if len(o.signedBy) > 0 {
			lines += o.attachLine(id) + "\n"
		}
		// In one write: who takes the first line only closes the pipe behind it, and a second
		// write would end the tool.
		fmt.Fprint(log, lines)
		c.say("\"%s\" shows the build and brings its results", o.attachTo(id))
		return 0
	case err == nil && !interrupted:
	case interrupted && o.attach != "":
		c.say("the build goes on; \"%s\" shows it again", o.attachTo(o.attach))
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
			c.say("the build goes on without the tool; \"%s\" shows it again", o.attachTo(id))
			return code
		}
		if !interrupted && !errors.As(err, &endBuild{}) {
			// It may well go on, only we do not see it.
			c.say("\"%s\" goes on with the build%s", o.attachTo(id), withoutUs(o))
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
		if !errors.As(err, &unproven{}) {
			c.say("%v\n  \"%s\" tries it again", err, o.attachTo(id))
			return exitService
		}
		c.say("the results are not accepted: %v", err)
		o.sayAgain(c, id, err)
		return exitUnproven
	}
	fetchOnFailure(ctx, c, b, o)
	b.Measured.describe(c.say)
	if len(b.Errors) > 0 {
		text := "errors in the log:"
		for _, e := range b.Errors {
			text += "\n  "
			if e.File != "" {
				text += fmt.Sprintf("%s:%d: ", e.File, e.Line)
			}
			text += e.Text
		}
		c.say("%s", text)
	}
	failure, note := "", ""
	if b.Failure != "" {
		failure = ", failure: " + b.Failure
	}
	if b.StatusNote != "" {
		note = ": " + b.StatusNote
	}
	c.say("the build %s (exit code %d%s)%s", strings.ReplaceAll(b.Status, "_", " "), b.ExitCode, failure, note)
	switch b.Status {
	case "succeeded":
		if len(o.signedBy) > 0 {
			sayOpen(c.say, o.expected().open())
		}
		if o.testFlight {
			return c.toTestFlight(ctx, id, "", o.noWait)
		}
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

// sayAgain says how to look at the build id again, if err may not stay.
func (o *buildOptions) sayAgain(c *buildClient, id string, err error) {
	var no unproven
	if errors.As(err, &no) && no.again {
		c.say("\"%s\" looks at it again", o.attachTo(id))
	}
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
	var skip []string
	for _, out := range []string{o.out, o.outOnFailure()} {
		if out, err := filepath.Abs(out); err == nil {
			if rel, err := filepath.Rel(dir, out); err == nil && filepath.IsLocal(rel) && rel != "." {
				skip = append(skip, filepath.ToSlash(rel))
			}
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
			return fmt.Errorf("%w\n  The key that signs your app stays with you: the build returns the app without a\n  signature, and you sign it at home", err)
		}
		return err
	}
	defer os.Remove(src.path)
	o.sentSHA256 = src.sha256
	c.say("packed %d files, %s, SHA-256 %s", src.files, megabytes(src.size), src.sha256)
	order := buildRequest{
		Platform: o.platform, Source: "upload", BuildCommand: o.command, XcodeVersion: o.xcode, EnvVars: o.env, Secrets: o.secrets,
		ArtifactPaths: o.results, ArtifactPathsOnFailure: o.onFailure, TimeoutSecs: int(o.timeout / time.Second),
	}
	if !o.detach {
		order.LeaseSecs = int(lease / time.Second)
	}
	if len(o.signedBy) > 0 {
		o.nonce = newNonce(o.ordered())
		order.Nonce = o.nonce
	}
	b, err := c.submit(ctx, order)
	*id = b.BuildID
	if err != nil {
		return err
	}
	o.orderedID = *id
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

// showWaiting tells what the build waits for, until a host, a Mac or for Android a machine, has
// it, and calls cancel if that takes longer than maxWait (0: no limit of ours). Until the build
// ends it goes on asking, which tells the service that the tool is still there.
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
		case b.Status == "queued" || b.Status == "awaiting_source" || b.Status == "awaiting_credit":
			now = "waiting: " + b.WaitingReason
			if b.NoneCan { // then there is no line, whatever its place is
				now = "waiting: " + noneCan(host, "run it", b.CouldRun) + ". It begins by itself when one is there, and costs nothing until then"
				if b.WaitingReason != "" {
					now += " (" + b.WaitingReason + ")"
				}
			} else if b.QueuePosition > 0 {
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
	var signed *statement
	if len(o.signedBy) > 0 {
		if b.Status != "succeeded" {
			if len(b.Artifacts) > 0 {
				c.say("results came back, but a Mac signs them only when the build has succeeded, so none is fetched")
			} else if b.ResultsNote != "" {
				c.say("no results: %s", b.ResultsNote)
			}
			return nil
		}
		var err error
		if signed, err = checkSigned(b, o); err != nil {
			return err
		}
	}
	if len(b.Artifacts) == 0 {
		if b.ResultsNote != "" {
			c.say("no results: %s", b.ResultsNote)
		}
		return nil
	}
	if err := makeFolder(o.out); err != nil {
		return err
	}
	if signed != nil {
		if err := putStatement(o.out, b.Statement, o.last); err != nil {
			return err
		}
	}
	for _, a := range b.Artifacts {
		err := c.download(ctx, b.ID, listResults, a, o.out)
		if signed != nil && errors.Is(err, errDamaged) {
			return unproven{fmt.Errorf("what the service sends as %s is not the file that the Mac has signed", a.Name), true}
		}
		if err != nil {
			return err
		}
		c.say("%s (%s)", filepath.Join(o.out, a.Name), megabytes(a.Size))
	}
	if signed != nil {
		signed.describe(c.say, o.expected().open())
	}
	return nil
}

// putStatement puts what the Mac has signed into dir, whose files come next, in place of last,
// the files of the build before.
func putStatement(dir string, raw []byte, last []string) error {
	// Also what comes again under the same name: if it does not arrive, the old file would
	// stand beside a statement that does not fit it, and the next try would refuse the folder.
	for _, name := range last {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	// First, so that after a lost connection the next try knows whose files are there.
	return os.WriteFile(filepath.Join(dir, statementFile), append(bytes.TrimSpace(raw), '\n'), 0o644)
}

// makeFolder makes the folder for what comes back, if it is not there.
func makeFolder(dir string) error {
	_, err := os.Stat(dir)
	isNew := errors.Is(err, os.ErrNotExist)
	if err := os.MkdirAll(dir, 0o755); err != nil || !isNew {
		return err
	}
	// Git leaves the folder out then, and so do we: these files are no source of the next
	// build, wherever that puts its own.
	return os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*\n"), 0o644)
}

// fetchOnFailure brings what a failed build has returned for that case. The build has ended
// as it has: what goes wrong here is one line and changes no exit code.
func fetchOnFailure(ctx context.Context, c *buildClient, b *buildView, o *buildOptions) {
	if len(b.ArtifactsOnFailure) == 0 {
		return
	}
	dir := o.outOnFailure()
	var came []string
	defer func() { o.sayOlder(c, came) }()
	var signed *statement
	var last []string
	var err error
	if len(o.signedBy) > 0 {
		if signed, err = signedFor(b, o, o.expectedOnFailure(b), b.ArtifactsOnFailure); err != nil {
			c.say("the files of the failed build are not accepted, so none is fetched: %v", err)
			o.sayAgain(c, b.ID, err)
			return
		}
		if last, err = lookAgain(dir, o.lastSaidOnFailure); err != nil {
			err = unproven{err, true}
		}
	}
	if err == nil {
		err = makeFolder(dir)
	}
	if err == nil && signed != nil {
		err = putStatement(dir, b.Statement, last)
		came = append(came, statementFile)
	}
	if err != nil {
		c.say("the files of the failed build are not fetched: %v", err)
		o.sayAgain(c, b.ID, err)
		return
	}
	for _, a := range b.ArtifactsOnFailure {
		err := c.download(ctx, b.ID, listOnFailure, a, dir)
		if signed != nil && errors.Is(err, errDamaged) {
			err = errors.New("what the service sends is not the file that the Mac has signed")
		}
		switch {
		case ctx.Err() != nil:
			c.say("no more files of the failed build are fetched; \"%s\" brings them", o.attachTo(b.ID))
			return
		case err != nil:
			c.say("%q of the failed build is not here: %v", a.Name, err)
		default:
			came = append(came, a.Name)
			c.say("%s (%s), of the failed build", filepath.Join(dir, a.Name), megabytes(a.Size))
		}
	}
	if signed != nil {
		open := o.expectedOnFailure(b).open()
		signed.describe(c.say, open)
		sayOpen(c.say, open)
	}
}

// sayOlder names what lies in the folder for files of a failed build and did not come just
// now, so that nobody takes the pictures of an earlier build for those of this one.
func (o *buildOptions) sayOlder(c *buildClient, came []string) {
	dir := o.outOnFailure()
	entries, _ := os.ReadDir(dir) // mostly there is none
	var old []string
	for _, e := range entries {
		if e.Name() != ".gitignore" && !slices.Contains(came, e.Name()) {
			old = append(old, fmt.Sprintf("%q", e.Name()))
		}
	}
	if len(old) == 0 {
		return
	}
	more := ""
	if n := len(old) - 5; n > 0 {
		old, more = old[:5], fmt.Sprintf(" and %d more", n)
	}
	c.say("%s has files that did not come just now, perhaps of another build: %s%s", dir, strings.Join(old, ", "), more)
}

// describe says what the build was made with, as the Mac has found it. An older one, or one
// that did not come so far, says nothing.
func (m *madeWith) describe(say func(string, ...any)) {
	if m == nil {
		return
	}
	var parts []string
	add := func(name, version, build string) {
		if version != "" && build != "" {
			version += " (" + build + ")"
		}
		if version != "" {
			parts = append(parts, name+" "+version)
		}
	}
	add("Xcode", m.Xcode, m.XcodeBuild)
	add("iOS SDK", m.IOSSDK, "")
	add("macOS", m.MacOS, m.MacOSBuild)
	add("image", m.Image, "")
	if len(parts) > 0 {
		say("built with %s", strings.Join(parts, ", "))
	}
	byOS := map[string][]string{}
	for _, s := range m.Simulators {
		byOS[s.OS] = append(byOS[s.OS], s.Name)
	}
	for _, system := range slices.Sorted(maps.Keys(byOS)) {
		say("simulators with %s: %s", system, strings.Join(byOS[system], ", "))
	}
}

func megabytes(n int64) string { return fmt.Sprintf("%.1f MB", float64(n)/1e6) }
