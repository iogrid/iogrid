package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const testFlightUsage = `iogrid build testflight — send the app of a finished build to TestFlight, in your own Apple account

Usage:
  iogrid build testflight BUILD_ID [--file NAME] [--no-wait]
  iogrid build ... --testflight      builds, and sends the app when the build has succeeded

ioGrid uploads the app to Apple itself, with the Apple key that you gave it once
("iogrid build apple-key --help"). No Mac that builds for you gets that key. The app has to
be signed for TestFlight: Xcode exports it with the method app-store-connect.

It says how the app stands until Apple has decided, which can take hours. Ctrl-C ends only
the tool and not the upload. The same command shows how it stands, and sends nothing twice:
only an app that did not get into TestFlight is sent again.

Options:
  --file NAME           which app, if the build has more than one .ipa
  --no-wait             end as soon as the app is on its way

Exit code: 0: it is ready in TestFlight, or with --no-wait on its way. 122: it is not, and the
tool has said why. 125: ioGrid could not say it. 130: you ended the tool. 2: wrong use, or ioGrid
has no Apple key of yours.
`

const appleKeyUsage = `iogrid build apple-key — the key with which ioGrid sends your apps to your own Apple account

Usage:
  iogrid build apple-key                                      which key is there
  iogrid build apple-key --file AuthKey_ID.p8 --issuer ID     give a team key
  iogrid build apple-key --file AuthKey_ID.p8 --individual    give an individual key
  iogrid build apple-key --delete                             delete it at ioGrid

You make the key in App Store Connect. For a team key: Users and Access, Integrations, App
Store Connect API. The role Developer is enough, and it is the smallest one that may upload
an app. Such a key reaches all apps of your Apple account. For an individual key: your own
profile there. It reaches the apps that you can see. Apple gives the file only once.

ioGrid asks Apple whether the key is good, keeps it sealed, uses it only to send the apps that
you tell it to send, and never shows it again. There is one for each account: a new one takes
the place of the old one. You can revoke it in App Store Connect at any time.

Options:
  --file PATH           the file from Apple. It has no option for its content: others can see
                        a command line
  --key-id ID           the ID of the key, if the name of the file does not have it
  --issuer ID           the issuer ID, which stands above the team keys
  --individual          it is an individual key, which has no issuer ID
  --delete              delete the key at ioGrid. Uploads that are not finished stop

Exit code: 0. 2: wrong use, or the key is not good. 125: ioGrid or Apple does not answer.
`

// testFlightEvery is how often the tool asks how an upload stands. A test shortens it.
var testFlightEvery = 10 * time.Second

// appUpload is an app on its way to TestFlight. message is for a person, with Apple's own reason in it.
type appUpload struct {
	File    string `json:"file"`
	State   string `json:"state"` // uploading, checking, question, ready or failed
	Message string `json:"message"`
}

// cmdTestFlight is one of "testflight" and "apple-key". It returns the exit code.
func cmdTestFlight(word string, args []string) int {
	usage := testFlightUsage
	if word == "apple-key" {
		usage = appleKeyUsage
	}
	return runWord("build "+word, usage, func(ctx context.Context, say func(string, ...any)) (int, error) {
		if word == "apple-key" {
			return runAppleKey(ctx, args, say, os.Stdout)
		}
		return runTestFlight(ctx, args, say)
	})
}

func runTestFlight(ctx context.Context, args []string, say func(string, ...any)) (int, error) {
	id, file, noWait := "", "", false
	fs := flag.NewFlagSet("testflight", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&file, "file", "", "")
	fs.BoolVar(&noWait, "no-wait", false, "")
	for { // the options may stand before or after the build
		if err := fs.Parse(args); err != nil {
			return 0, usageError{err}
		}
		if fs.NArg() == 0 {
			break
		}
		if id != "" {
			return 0, usagef("unexpected %q", fs.Arg(0))
		}
		id, args = fs.Arg(0), fs.Args()[1:]
	}
	if !buildID.MatchString(id) {
		return 0, usagef("which build? Its id stands in the log of the tool and on its page at iogrid.org")
	}
	c, err := newProgramClient(say)
	if err != nil {
		return 0, err
	}
	c.giveUp = 15 * time.Minute // Apple may take hours, and in that time the service may be away for a while
	return c.toTestFlight(ctx, id, file, noWait), nil
}

// toTestFlight sends the app of a finished build and says how it stands until Apple has decided. The service sends nothing
// twice, so the same call also shows an app that is on its way or there. It returns the exit code.
func (c *buildClient) toTestFlight(ctx context.Context, id, file string, noWait bool) int {
	path, again := buildPath(id)+"/testflight", "iogrid build testflight "+id
	if file != "" {
		again += " --file " + quoted(file)
	}
	var u appUpload
	err := c.call(ctx, "sending the app to TestFlight", http.MethodPost, path, map[string]string{"file": file}, &u)
	for said := ""; err == nil; {
		if u.Message != said {
			c.say("TestFlight: %s", printable(u.Message))
			said = u.Message
		}
		switch u.State {
		case "ready":
			return 0
		case "question", "failed":
			return exitTestFlight
		}
		if noWait {
			c.say("it goes on without the tool; \"%s\" shows how it stands", again)
			return 0
		}
		select {
		case <-ctx.Done():
			err = ctx.Err()
			continue
		case <-time.After(testFlightEvery):
		}
		u, err = c.uploadOf(ctx, path, u.File)
	}
	if ctx.Err() != nil {
		c.say("ioGrid goes on without the tool; \"%s\" shows how it stands", again)
		return exitCancelled
	}
	var no *apiError
	if !errors.As(err, &no) || no.again() {
		c.say("%v\n  ioGrid goes on without the tool if it has the order; \"%s\" shows how it stands", err, again)
		return exitService
	}
	switch {
	case no.code == "no_apple_key":
		c.say("%s", noAppleKey)
		return exitUsage
	case no.code == "several_apps":
		c.say("%v\n  \"iogrid build testflight %s --file NAME\" sends that one", err, id)
		return exitTestFlight
	case no.status == http.StatusConflict, no.status == http.StatusUnprocessableEntity:
		c.say("TestFlight: %v", err)
		return exitTestFlight
	}
	c.say("%v", tooOld(no))
	return exitService
}

func (c *buildClient) uploadOf(ctx context.Context, path, file string) (appUpload, error) {
	var got struct {
		Uploads []appUpload `json:"uploads"`
	}
	if err := c.call(ctx, "asking how the app stands", http.MethodGet, path, nil, &got); err != nil {
		return appUpload{}, err
	}
	for _, u := range got.Uploads {
		if u.File == file {
			return u, nil
		}
	}
	return appUpload{}, errors.New("the service does not know this upload any more")
}

const noAppleKey = "ioGrid has no Apple key of yours, so it cannot send an app to TestFlight.\n  \"iogrid build apple-key --help\" says how to give one"

// tooOld puts into words what a service answers that does not know the way to TestFlight yet.
func tooOld(no *apiError) error {
	if no.status == http.StatusNotFound && no.code == "" {
		return errors.New("this service cannot send apps to TestFlight yet")
	}
	return no
}

// appleKey is what the service says about the key. Nothing gives the key itself.
type appleKey struct {
	ID    string    `json:"key_id"`
	Kind  string    `json:"kind"` // team or individual
	SetAt time.Time `json:"set_at"`
}

// keptKey returns nil if there is none.
func (c *buildClient) keptKey(ctx context.Context) (*appleKey, error) {
	var got struct {
		Key *appleKey `json:"key"`
	}
	err := c.call(ctx, "asking for the Apple key", http.MethodGet, "/v1/apple-key", nil, &got)
	if no := (*apiError)(nil); errors.As(err, &no) {
		err = tooOld(no)
	}
	return got.Key, err
}

// needAppleKey is asked before a build whose app is to be sent: without a key the build would be paid for nothing. It returns
// the exit code, 0 if there is one.
func (c *buildClient) needAppleKey(ctx context.Context) int {
	key, err := c.keptKey(ctx)
	switch {
	case ctx.Err() != nil:
		c.say("cancelled")
		return exitCancelled
	case err != nil:
		c.say("%v", err)
		return exitService
	case key == nil:
		c.say("%s", noAppleKey)
		return exitUsage
	}
	return 0
}

type appleKeyOptions struct {
	file, id, issuer   string
	individual, remove bool
}

// idInName is where Apple puts the ID of a key into the name of its file.
var idInName = regexp.MustCompile(`Key_([A-Z0-9]{8,20})\b[^/\\]*$`)

func parseAppleKey(args []string) (*appleKeyOptions, error) {
	for _, a := range args {
		// Every other no may quote what stands there, and a log keeps it. The second one is the first as base64.
		if strings.Contains(a, "PRIVATE KEY") || strings.Contains(a, "LS0tLS1CRUdJTi") {
			return nil, usagef("the key itself stands in the command, where others can see it; --file takes the name of the file")
		}
	}
	o := &appleKeyOptions{}
	fs := flag.NewFlagSet("apple-key", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.file, "file", "", "")
	fs.StringVar(&o.id, "key-id", "", "")
	fs.StringVar(&o.issuer, "issuer", "", "")
	fs.BoolVar(&o.individual, "individual", false, "")
	fs.BoolVar(&o.remove, "delete", false, "")
	if err := fs.Parse(args); err != nil {
		return nil, usageError{err}
	}
	about := o.id != "" || o.issuer != "" || o.individual
	switch {
	case fs.NArg() > 0:
		// Not what stands there: it may be the key.
		return nil, usagef("there is a word too much; the file of the key goes behind --file")
	case o.remove && (about || o.file != ""):
		return nil, usagef("--delete stands alone")
	case o.file == "" && about:
		return nil, usagef("--file is needed: the file that Apple gave you")
	case o.file == "":
		return o, nil
	case o.individual == (o.issuer != ""):
		// Said and not guessed: a team key without its issuer would be tried as an individual one, and Apple's no does not say why.
		return nil, usagef("which kind of key is it? --issuer ID for a team key, --individual for the key of one person")
	}
	if o.id == "" {
		if found := idInName.FindStringSubmatch(o.file); found != nil {
			o.id = found[1]
		} else {
			return nil, usagef("the name of the file does not have the ID of the key: add --key-id ID. App Store Connect shows it beside the key")
		}
	}
	return o, nil
}

func runAppleKey(ctx context.Context, args []string, say func(string, ...any), out io.Writer) (int, error) {
	o, err := parseAppleKey(args)
	if err != nil {
		return 0, err
	}
	private := ""
	if o.file != "" {
		if private, err = readAppleKey(o.file); err != nil {
			return 0, err
		}
	}
	c, err := newProgramClient(say)
	if err != nil {
		return 0, err
	}
	var no *apiError
	switch {
	case o.remove:
		if err := c.call(ctx, "deleting the Apple key", http.MethodDelete, "/v1/apple-key", nil, nil); err != nil {
			if errors.As(err, &no) {
				err = tooOld(no)
			}
			return 0, err
		}
		say("ioGrid has no Apple key of yours any more. At Apple it is still good until you revoke it in App Store Connect")
		return 0, nil
	case o.file == "":
		key, err := c.keptKey(ctx)
		if err != nil {
			return 0, err
		}
		if key == nil {
			_, _ = fmt.Fprintln(out, "no Apple key")
			return 0, nil
		}
		_, _ = fmt.Fprintf(out, "%s  %s key, given on %s\n", key.ID, key.Kind, key.SetAt.Local().Format(time.DateOnly))
		return 0, nil
	}
	var got struct {
		Key appleKey `json:"key"`
	}
	err = c.call(ctx, "giving the Apple key", http.MethodPut, "/v1/apple-key",
		map[string]string{"key_id": o.id, "issuer_id": o.issuer, "private_key": private}, &got)
	if errors.As(err, &no) {
		if no.code == "validation_failed" || no.code == "apple_refuses_key" {
			return 0, usageError{no}
		}
		err = tooOld(no)
	}
	if err != nil {
		return 0, err
	}
	say("ioGrid has your Apple key %s and Apple takes it. \"iogrid build testflight BUILD_ID\" sends an app with it", got.Key.ID)
	return 0, nil
}

// readAppleKey looks at the file first, so that nothing else of this computer is sent by mistake.
func readAppleKey(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", usageError{err}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 16<<10))
	if err != nil {
		return "", usageError{err}
	}
	if !strings.HasPrefix(strings.TrimSpace(string(raw)), "-----BEGIN PRIVATE KEY-----") {
		return "", usagef("%s is not the file from Apple: its name ends in .p8, and it begins with \"BEGIN PRIVATE KEY\"", path)
	}
	return string(raw), nil
}
