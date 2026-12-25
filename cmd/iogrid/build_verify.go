package main

import (
	"bytes"
	"cmp"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The Mac that has run a build signs what it returned, from which source, and in which
// image (ADR 0003, "Signed results"), and for files of a failed build that it has failed.
// Here that is checked with public keys that the customer has from elsewhere, so that the
// service need not be believed. With the signature in an app, which its owner makes, this has
// nothing to do.

// statementFile is where the statement lies beside the results.
const statementFile = "iogrid-build.intoto.jsonl"

const verifyUsage = `iogrid build verify — check files that a build has returned

Usage:
  iogrid build verify --signed-by KEY [options] [DIR | FILE...]
  iogrid build verify --signed-by KEY --failed [options] [DIR | FILE...]

It checks that the Mac with this key has signed the files as the results of a build. It
asks nobody, so it needs no API key. A folder (default: iogrid-results) must hold
exactly the files of the build; single files are checked each for itself. The signature
in the app itself is another one: its owner makes it, and this does not look at it.

Options:
  --signed-by KEY       the public key of a Mac that you trust: a file or the text itself.
                        Can be repeated: one of them must have signed
  --failed              the files are those that a failed build has returned
                        (default: iogrid-results-on-failure). Without this they are
                        refused, because they are no results
  --statement FILE      what the Mac has signed, or an answer of GET /v1/builds/{id}
                        (default: iogrid-build.intoto.jsonl beside the files)
  --build BUILD_ID      it must be this build
  --repo URL            it must be built from this repository
  --commit SHA          it must be built from this commit
  --source-sha256 SUM   it must be built from the uploaded archive with this SHA-256
  --nonce VALUE         it must be made for the order with this random value. The one that
                        "iogrid build" names has a checksum of the order in it: with it the
                        source, the platform, the command and all the rest of the order
                        are compared

What you do not ask for is shown, and not compared. The tool names it.

Exit code: 0: all is as asked. 123: it is not. 2: wrong use.
`

// unproven says why files are not accepted.
type unproven struct {
	error
	// again: another look at the same build may end well.
	again bool
}

func unprovenf(format string, args ...any) error {
	return unproven{error: fmt.Errorf(format, args...)}
}

// macKey is the public key of a Mac.
type macKey struct {
	ed25519.PublicKey
	id string // as SSH writes a fingerprint
}

func newMacKey(k ed25519.PublicKey) macKey {
	var all []byte
	for _, part := range [][]byte{[]byte("ssh-ed25519"), k} {
		all = binary.BigEndian.AppendUint32(all, uint32(len(part)))
		all = append(all, part...)
	}
	sum := sha256.Sum256(all)
	return macKey{k, "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])}
}

// line is the key in one line, as macKeys reads it. A shell leaves it as it is.
func (k macKey) line() string {
	der, _ := x509.MarshalPKIXPublicKey(k.PublicKey) // it knows this kind of key
	return base64.StdEncoding.EncodeToString(der)
}

// macKeys reads the values of --signed-by: PEM as "iogridd signing-key" prints it, one key
// or more, or the name of a file with that. A line that is no key is an error and is not
// shown: it may be a private one.
func macKeys(values []string) ([]macKey, error) {
	var keys []macKey
	for _, v := range values {
		found, err := keysIn(v)
		if err != nil && !strings.ContainsAny(strings.TrimSpace(v), "\n") {
			raw, readErr := os.ReadFile(strings.TrimSpace(v))
			if readErr != nil {
				return nil, usagef("--signed-by is neither a public key nor a file that can be read: %v", readErr)
			}
			found, err = keysIn(string(raw))
		}
		if err != nil {
			return nil, usagef("--signed-by: %v", err)
		}
		keys = append(keys, found...)
	}
	return keys, nil
}

func keysIn(text string) ([]macKey, error) {
	var keys []macKey
	for i, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || l[0] == '#' || l == "-----BEGIN PUBLIC KEY-----" || l == "-----END PUBLIC KEY-----" {
			continue
		}
		der, _ := base64.StdEncoding.DecodeString(l)
		key, _ := x509.ParsePKIXPublicKey(der)
		k, ok := key.(ed25519.PublicKey)
		if !ok {
			return nil, fmt.Errorf("line %d is no public key as \"iogridd signing-key\" prints it", i+1)
		}
		keys = append(keys, newMacKey(k))
	}
	if len(keys) == 0 {
		return nil, errors.New("there is no public key in it")
	}
	return keys, nil
}

// envelope is a DSSE envelope.
type envelope struct {
	PayloadType string `json:"payloadType"`
	Payload     []byte `json:"payload"`
	Signatures  []struct {
		KeyID string `json:"keyid"`
		Sig   []byte `json:"sig"`
	} `json:"signatures"`
}

const (
	payloadType   = "application/vnd.in-toto+json"
	statementType = "https://in-toto.io/Statement/v1"
	predicateType = "https://slsa.dev/provenance/v1"
	buildTypes    = "https://github.com/iogrid/iogrid/blob/main/docs/adr/0003-ios-build-delivery.md#"
)

// buildKinds are the types of a build that a Mac signs. A failed build and one for Android have
// their own, so that a tool that does not know them refuses their files.
var buildKinds = map[string]struct {
	platform string // as in an order: "" is iOS
	failed   bool
}{
	buildTypes + "ios-build-v1":                 {},
	buildTypes + "ios-build-that-failed-v1":     {failed: true},
	buildTypes + "android-build-v1":             {platform: android},
	buildTypes + "android-build-that-failed-v1": {platform: android, failed: true},
}

// statement is what a Mac has signed: an in-toto statement with SLSA provenance.
type statement struct {
	Type          string `json:"_type"`
	PredicateType string `json:"predicateType"`
	Subject       []struct {
		Name   string `json:"name"`
		Digest struct {
			SHA256 string `json:"sha256"`
		} `json:"digest"`
		Annotations struct {
			Size int64 `json:"size"`
		} `json:"annotations"`
	} `json:"subject"`
	Predicate struct {
		BuildDefinition struct {
			BuildType          string `json:"buildType"`
			ExternalParameters struct {
				Source struct {
					Kind       string `json:"kind"`
					Repository string `json:"repository"`
					Ref        string `json:"ref"`
				} `json:"source"`
				Platform    string            `json:"platform"` // only of a build for Android
				Command     string            `json:"command"`
				Env         map[string]string `json:"env"`
				Secrets     []string          `json:"secrets"`
				Results     []string          `json:"results"`
				OnFailure   []string          `json:"results_on_failure"`
				Xcode       string            `json:"xcode"`
				TimeoutSecs int64             `json:"timeout_secs"`
				Nonce       string            `json:"nonce"`
			} `json:"externalParameters"`
			InternalParameters struct {
				Image struct {
					Name     string `json:"name"`
					Xcode    string `json:"xcode"`
					MadeHere bool   `json:"made_on_this_mac"`
				} `json:"image"`
			} `json:"internalParameters"`
			ResolvedDependencies []struct {
				Name   string `json:"name"`
				Digest struct {
					GitCommit string `json:"gitCommit"`
					SHA256    string `json:"sha256"`
				} `json:"digest"`
			} `json:"resolvedDependencies"`
		} `json:"buildDefinition"`
		RunDetails struct {
			Metadata struct {
				InvocationID string `json:"invocationId"`
				StartedOn    string `json:"startedOn"`
				FinishedOn   string `json:"finishedOn"`
				// Only of a failed build.
				ExitCode int    `json:"iogrid_exit_code"`
				Failure  string `json:"iogrid_failure"`
			} `json:"metadata"`
		} `json:"runDetails"`
	} `json:"predicate"`

	files    map[string]artifact // Subject, by name
	signedBy string
}

// openStatement returns what the envelope raw says, if it is signed with one of keys.
func openStatement(raw []byte, keys []macKey) (*statement, error) {
	if raw = bytes.TrimSpace(raw); len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, unprovenf("nobody has signed these files: there is no statement of a Mac about them")
	}
	var e envelope
	if err := json.Unmarshal(raw, &e); err != nil || e.PayloadType != payloadType || len(e.Signatures) != 1 {
		return nil, unprovenf("the statement is none that the program on a Mac makes")
	}
	// The type is a part of what is signed, so a signature that was made for something else
	// does not fit here.
	signed := fmt.Appendf(nil, "DSSEv1 %d %s %d %s", len(e.PayloadType), e.PayloadType, len(e.Payload), e.Payload)
	st := &statement{files: map[string]artifact{}}
	var ours []string
	for _, k := range keys {
		ours = append(ours, k.id)
		if ed25519.Verify(k.PublicKey, signed, e.Signatures[0].Sig) {
			st.signedBy = k.id
		}
	}
	if st.signedBy == "" {
		// Perhaps the Mac has a new key, and its owner has yet to say so.
		return nil, unproven{fmt.Errorf("the statement is not signed with a key of --signed-by (%s), or was changed; it names the key %.60q",
			strings.Join(ours, ", "), e.Signatures[0].KeyID), true}
	}
	err := json.Unmarshal(e.Payload, st)
	kind, known := buildKinds[st.Predicate.BuildDefinition.BuildType]
	if err != nil || st.Type != statementType || st.PredicateType != predicateType || !known ||
		kind.platform != st.platform() || kind.failed && st.exitCode() == 0 {
		return nil, unprovenf("the Mac has signed something that this version of the tool does not know; is there a newer one?")
	}
	for _, f := range st.Subject {
		st.files[f.Name] = artifact{Name: f.Name, Size: f.Annotations.Size, SHA256: f.Digest.SHA256}
	}
	return st, nil
}

// failed reports whether the files are those of a failed build, and no results.
func (st *statement) failed() bool {
	return buildKinds[st.Predicate.BuildDefinition.BuildType].failed
}

// platform is that of the build as an order names it: "" is iOS.
func (st *statement) platform() string {
	return st.Predicate.BuildDefinition.ExternalParameters.Platform
}

func (st *statement) exitCode() int { return st.Predicate.RunDetails.Metadata.ExitCode }

// source returns the commit, or the SHA-256 of the uploaded archive.
func (st *statement) source() (commit, sum string) {
	for _, d := range st.Predicate.BuildDefinition.ResolvedDependencies {
		if d.Name == "source" {
			return d.Digest.GitCommit, d.Digest.SHA256
		}
	}
	return "", ""
}

// ordered is what the tool orders.
type ordered struct {
	sourceSHA256, command string
	env                   map[string]string
	secrets, results      []string // of the secrets the names
	// Empty and 0 if they were not named: then the service chooses.
	xcode       string // as plainXcode has it
	timeoutSecs int64
	platform    string // "" is iOS
}

// sum is a checksum of the order. It never changes, because somebody may come back with an
// old one.
func (o ordered) sum() string {
	h := sha256.New()
	add := func(texts ...string) {
		fmt.Fprintf(h, "%d:", len(texts))
		for _, t := range texts {
			fmt.Fprintf(h, "%d:%s", len(t), t)
		}
	}
	var env []string
	for _, name := range slices.Sorted(maps.Keys(o.env)) {
		env = append(env, name, o.env[name])
	}
	add("an order of iogrid build, 1", o.sourceSHA256, o.command, o.xcode, strconv.FormatInt(o.timeoutSecs, 10))
	add(env...)
	add(slices.Sorted(slices.Values(o.secrets))...)
	add(o.results...)
	if o.platform != "" { // so the sum of an order for the iPhone stays what it was
		add("platform", o.platform)
	}
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

// ordered is what o orders, with the source that was sent.
func (o *buildOptions) ordered() ordered {
	return ordered{o.sentSHA256, o.command, o.env, slices.Collect(maps.Keys(o.secrets)), o.results,
		plainXcode(o.xcode), int64(o.timeout / time.Second), o.platform}
}

// newNonce returns the random value that goes with an order. It is random, so that nobody
// can answer with an older build of the same order. And it has the checksum of the order,
// so that nobody can answer with a build of another one: the Mac signs what it was told to
// do beside this value, and then they do not fit. For that the tool that looks needs the
// value alone.
func newNonce(o ordered) string { return rand.Text() + "-" + o.sum() }

// nonceWithOrder is what newNonce returns. A customer who orders without the tool may have
// another one.
var nonceWithOrder = regexp.MustCompile(`^[A-Z2-7]{26}-([A-Za-z0-9_-]{43})$`)

// anyNonce is what the service takes.
var anyNonce = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)

// madeFor reports whether st is about the order from which nonce was made.
func (st *statement) madeFor(nonce string) bool {
	part := nonceWithOrder.FindStringSubmatch(nonce)
	if part == nil {
		return false
	}
	def := st.Predicate.BuildDefinition
	said := def.ExternalParameters
	_, source := st.source()
	// What was in the image counts, and not what the service has told the Mac.
	for _, xcode := range []string{"", plainXcode(def.InternalParameters.Image.Xcode)} {
		for _, secs := range []int64{0, said.TimeoutSecs} {
			if (ordered{source, said.Command, said.Env, said.Secrets, said.Results, xcode, secs, st.platform()}).sum() == part[1] {
				return true
			}
		}
	}
	return false
}

// expected is what a statement has to say. What is empty is not compared.
type expected struct {
	build, repo, commit, sourceSHA256, nonce string
	// order is what the tool itself has ordered.
	order *buildOptions
	// failed: the files are those of a failed build. This is always compared, so that nobody
	// takes them for results. exitCode is the one of its command.
	failed   bool
	exitCode int
}

// open names what is not compared, for the person. If the order is, nothing is left.
func (want expected) open() string {
	if want.order != nil {
		return ""
	}
	if nonceWithOrder.MatchString(want.nonce) {
		// They are no part of the checksum: an older Mac does not name them.
		if want.failed {
			return "patterns of --result-on-failure"
		}
		return ""
	}
	open := "platform, command, settings, names of the secrets, patterns, Xcode and time limit"
	if want.commit == "" && want.sourceSHA256 == "" {
		open = "source, " + open
	}
	if want.nonce == "" {
		open += "; and it may be an older build"
	}
	return open
}

func plainRepo(url string) string {
	return strings.TrimSuffix(strings.TrimRight(url, "/"), ".git")
}

// plainXcode is v as the service reads it, for which 16.0 is 16, and nothing if it chooses.
func plainXcode(v string) string {
	v = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(v)), ".0")
	if v == "latest" {
		return ""
	}
	return v
}

// check returns an error unless st is about what was expected.
func (st *statement) check(want expected) error {
	switch {
	case st.failed() && !want.failed:
		return unprovenf("these are no results: the Mac has signed them as files of a failed build (exit code %d)", st.exitCode())
	case want.failed && !st.failed():
		return unprovenf("the Mac has signed them as results, and not as files of a failed build")
	case want.exitCode != 0 && st.exitCode() != want.exitCode:
		return unprovenf("the Mac has signed files of a failed build with the exit code %d, not %d", st.exitCode(), want.exitCode)
	}
	def := st.Predicate.BuildDefinition.ExternalParameters
	build, _, _ := strings.Cut(st.Predicate.RunDetails.Metadata.InvocationID, "/")
	commit, sum := st.source()
	for _, c := range []struct{ what, want, got string }{
		{"build", want.build, build},
		{"repository", plainRepo(want.repo), plainRepo(def.Source.Repository)},
		{"commit", want.commit, commit},
		{"source with the SHA-256", want.sourceSHA256, sum},
	} {
		if c.want != "" && c.got != c.want {
			return unprovenf("the Mac has signed the files of another %s: %s, not %s", c.what, shown(c.got), c.want)
		}
	}
	if want.nonce != "" && len(def.Nonce) > len(want.nonce) && strings.HasPrefix(def.Nonce, want.nonce) {
		return unprovenf("%s begins the random value that the Mac has signed, and is not the whole of it. Copy it again, or it is another order", want.nonce)
	}
	if want.nonce != "" && def.Nonce != want.nonce {
		return unprovenf("the Mac has signed the files of another order, perhaps of an older one: its random value is %s, not %s",
			shown(def.Nonce), want.nonce)
	}
	// The right source with another command is another app.
	if o := want.order; o != nil {
		secrets, xcode := slices.Sorted(maps.Keys(o.secrets)), plainXcode(o.xcode)
		var not string
		switch {
		case st.platform() != o.platform:
			not = "the platform is"
		case def.Command != o.command:
			not = "the command is"
		case !maps.Equal(def.Env, o.env):
			not = "the settings are"
		case !slices.Equal(slices.Sorted(slices.Values(def.Secrets)), secrets):
			not = "the names of the secrets are"
		case !slices.Equal(def.Results, o.results):
			not = "the patterns of the results are"
		case st.failed() && !slices.Equal(def.OnFailure, o.onFailure):
			not = "the patterns for a failed build are"
		// What was in the image counts, and not what the service has told the Mac.
		case xcode != "" && plainXcode(st.Predicate.BuildDefinition.InternalParameters.Image.Xcode) != xcode:
			not = "the version of Xcode is"
		case o.timeout != 0 && def.TimeoutSecs != int64(o.timeout/time.Second):
			not = "the time limit is"
		}
		if not != "" {
			return unprovenf("the Mac has signed the files of another order: %s not yours", not)
		}
	}
	if nonceWithOrder.MatchString(want.nonce) && !st.madeFor(want.nonce) {
		return unprovenf("the Mac has signed the files of another order than the one with this random value.\n"+
			"  The source, the command or something else of the order is not the same. This command has run: %s", shown(def.Command))
	}
	return nil
}

// same returns an error unless the service offers exactly the files that st names.
func (st *statement) same(offered []artifact) error {
	left := maps.Clone(st.files)
	for _, a := range offered {
		if err := st.has(a); err != nil {
			return err
		}
		delete(left, a.Name)
	}
	return missing(left)
}

func missing(left map[string]artifact) error {
	if len(left) == 0 {
		return nil
	}
	return unprovenf("a file is missing that the Mac has signed: %q", slices.Min(slices.Collect(maps.Keys(left))))
}

func (st *statement) has(a artifact) error {
	signed, ok := st.files[a.Name]
	switch {
	case !ok:
		return unprovenf("the Mac has not signed a file with the name %q", a.Name)
	case signed != a:
		return unprovenf("%s is not the file that the Mac has signed: it has %d bytes and the SHA-256 %s, not %d and %s",
			a.Name, a.Size, shown(a.SHA256), signed.Size, signed.SHA256)
	}
	return nil
}

// besides are in such a folder as well: from this tool, and from the Finder.
var besides = []string{statementFile, ".gitignore", ".DS_Store"}

// strangers returns an error if dir has something that st does not name. Whoever uses all
// of the folder would take it for a result.
func (st *statement) strangers(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if _, ok := st.files[e.Name()]; !ok && !slices.Contains(besides, e.Name()) {
			return unproven{fmt.Errorf("%s has something that the Mac has not signed: %q; take it away", dir, e.Name()), true}
		}
	}
	return nil
}

// partName is what a download that was broken off leaves behind.
var partName = regexp.MustCompile(`^\.[A-Za-z0-9_+-][A-Za-z0-9._+-]*\.part$`)

// statementIn is the statement beside the files in dir, or nothing.
func statementIn(dir string) []byte {
	raw, _ := os.ReadFile(filepath.Join(dir, statementFile))
	return raw
}

// makeRoom is look before the order. It takes the parts away.
func makeRoom(dir string) (last []string, err error) {
	last, parts, err := look(dir)
	if err != nil {
		return nil, err
	}
	// Only now is it certain that this is a folder of ours.
	for _, name := range parts {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return nil, err
		}
	}
	return last, nil
}

// look returns an error if dir has something that strangers would find after the build, when
// it is paid already. last are the files of the build before, as it returned them. They may
// stay until those of the next one are accepted. parts are what partName says.
func look(dir string) (last, parts []string, err error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var of envelope
	var before statement
	if json.Unmarshal(statementIn(dir), &of) == nil {
		_ = json.Unmarshal(of.Payload, &before)
	}
	for _, e := range entries {
		name := e.Name()
		switch {
		case slices.Contains(besides, name):
		case e.Type().IsRegular() && partName.MatchString(name):
			parts = append(parts, name)
		case e.Type().IsRegular() && before.returned(dir, name):
			last = append(last, name)
		default:
			changed := ""
			for _, f := range before.Subject {
				if f.Name == name {
					changed = ", changed since the last build,"
				}
			}
			return nil, nil, fmt.Errorf("%s has %q%s and with --signed-by there may be nothing but what the build returns.\n"+
				"  Take it away, or name another folder with --out", dir, name, cmp.Or(changed, ","))
		}
	}
	return last, parts, nil
}

// returned reports whether the file name in dir is as st says.
func (st *statement) returned(dir, name string) bool {
	for _, f := range st.Subject {
		if f.Name == name {
			a, err := measured(filepath.Join(dir, name))
			return err == nil && a == artifact{f.Name, f.Annotations.Size, f.Digest.SHA256}
		}
	}
	return false
}

// mostShown is longer than any command that the service takes.
const mostShown = 10000

// shown is a text of somebody else for the person: in quotes and without control
// characters, so that it cannot look like a line of ours, and whole, or it says that it is not.
func shown(text string) string {
	switch {
	case text == "":
		return "none"
	case len(text) > mostShown:
		return fmt.Sprintf("%q and %d bytes more that are not shown", text[:mostShown], len(text)-mostShown)
	}
	return fmt.Sprintf("%q", text)
}

func allShown(texts []string) string {
	if len(texts) == 0 {
		return "none"
	}
	out := make([]string, len(texts))
	for i, t := range texts {
		out[i] = shown(t)
	}
	return strings.Join(out, ", ")
}

// describe tells what the statement says, for the person. open is what was not compared.
// Then the whole order is there: the person has to look at it.
func (st *statement) describe(say func(string, ...any), open string) {
	def, run := st.Predicate.BuildDefinition, st.Predicate.RunDetails.Metadata
	order, image := def.ExternalParameters, def.InternalParameters.Image
	var text strings.Builder
	line := func(what, is string) { fmt.Fprintf(&text, "\n  %-14s%s", what, is) }

	commit, sum := st.source()
	from := "an uploaded archive with the SHA-256 " + shown(sum)
	if commit != "" {
		from = fmt.Sprintf("%s at commit %s, for the ref %s", shown(order.Source.Repository), shown(commit), shown(order.Source.Ref))
	}
	line("source", from)
	platform := "iOS"
	if st.platform() == android {
		platform = "Android"
	}
	line("platform", platform)
	if open == "" {
		line("order", "platform, command, settings, names of the secrets and patterns are yours")
	} else {
		line("command", shown(order.Command))
		for _, name := range slices.Sorted(maps.Keys(order.Env)) {
			line("setting", shown(name)+" = "+shown(order.Env[name]))
		}
		if len(order.Env) == 0 {
			line("settings", "none")
		}
		line("secrets", allShown(order.Secrets))
		line("results", allShown(order.Results))
		if st.failed() {
			line("on failure", allShown(order.OnFailure))
		}
		if st.platform() != android {
			line("ordered Xcode", shown(order.Xcode))
		}
		line("random value", shown(order.Nonce))
	}
	line("time limit", fmt.Sprintf("%d s", order.TimeoutSecs))
	name := shown(image.Name)
	if image.MadeHere {
		name = "one that this Mac has made"
	}
	if st.platform() != android {
		name += ", with Xcode " + shown(image.Xcode)
	}
	line("image", name)
	line("build", fmt.Sprintf("%s, %s to %s", shown(run.InvocationID), shown(run.StartedOn), shown(run.FinishedOn)))
	what := ""
	if st.failed() {
		what = ", as files of a failed build"
		line("end", fmt.Sprintf("exit code %d, failure %s", run.ExitCode, shown(run.Failure)))
	}
	say("signed by the Mac with the key %s%s%s", st.signedBy, what, text.String())
}

// sayOpen comes last: whoever reads one line only reads this one.
func sayOpen(say func(string, ...any), open string) {
	if open != "" {
		say("NOT compared with an order of yours: %s.\n"+
			"  Look at what stands above. The exit code says nothing about it", open)
	}
}

// checkSigned returns the statement about the results of b if it is what o wants.
func checkSigned(b *buildView, o *buildOptions) (*statement, error) {
	if len(b.Artifacts) == 0 {
		return nil, unprovenf("nothing came back: %q", cmp.Or(b.ResultsNote, "the service has no file of this build"))
	}
	st, err := signedFor(b, o, o.expected(), b.Artifacts)
	if err != nil {
		return nil, err
	}
	if o.last, err = lookAgain(o.out, o.lastSaid); err != nil {
		return nil, unproven{err, true}
	}
	return st, nil
}

// expectedOnFailure is what the statement about the files of the failed build b has to say.
func (o *buildOptions) expectedOnFailure(b *buildView) expected {
	want := o.expected()
	want.failed, want.exitCode = true, b.ExitCode
	return want
}

// signedFor returns the statement of b if it says what is wanted, about exactly these files.
func signedFor(b *buildView, o *buildOptions, want expected, files []artifact) (*statement, error) {
	st, err := openStatement(b.Statement, o.signedBy)
	if err != nil {
		if b.StatementNote != "" {
			err = unprovenf("%w (%q)", err, b.StatementNote)
		}
		return nil, err
	}
	if err := st.check(want); err != nil {
		return nil, err
	}
	return st, st.same(files)
}

// lookAgain is look when the build has ended: a build takes its time. Somebody may have changed
// a file of the last one since then, or put one of his own into dir, or another build has
// returned its files there. Nothing of that goes without a word. said is the statement that was
// in dir before.
func lookAgain(dir string, said []byte) (last []string, err error) {
	last, parts, err := look(dir)
	if err != nil {
		return nil, err
	}
	if now := statementIn(dir); len(parts) > 0 || len(now) > 0 && !bytes.Equal(now, said) {
		return nil, fmt.Errorf("another run of the tool has put files into %s since this build was ordered.\n"+
			"  Keep them elsewhere when it has ended (the next build takes them away), or name another folder with --out", dir)
	}
	return last, nil
}

// expected is what the statement about the build has to say.
func (o *buildOptions) expected() expected {
	if o.attach != "" {
		return expected{build: o.attach, nonce: o.nonce}
	}
	return expected{build: o.orderedID, sourceSHA256: o.sentSHA256, nonce: o.nonce, order: o}
}

type verifyOptions struct {
	keys      []macKey
	statement string
	want      expected
	dir       string // or
	files     []string
}

var (
	wholeCommit = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
	wholeSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func parseVerify(args []string) (*verifyOptions, error) {
	o := &verifyOptions{}
	var signedBy listFlag
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Var(&signedBy, "signed-by", "")
	fs.StringVar(&o.statement, "statement", "", "")
	fs.StringVar(&o.want.build, "build", "", "")
	fs.StringVar(&o.want.repo, "repo", "", "")
	fs.StringVar(&o.want.commit, "commit", "", "")
	fs.StringVar(&o.want.sourceSHA256, "source-sha256", "", "")
	fs.StringVar(&o.want.nonce, "nonce", "", "")
	fs.BoolVar(&o.want.failed, "failed", false, "")
	if err := fs.Parse(args); err != nil {
		return nil, usageError{err}
	}
	// An empty value is a variable that was not set, and not "do not compare".
	var empty error
	fs.Visit(func(f *flag.Flag) {
		if strings.TrimSpace(f.Value.String()) == "" {
			empty = usagef("--%s is empty", f.Name)
		}
	})
	if empty != nil {
		return nil, empty
	}
	if len(signedBy) == 0 {
		return nil, usagef("--signed-by is needed")
	}
	o.want.commit, o.want.sourceSHA256 = strings.ToLower(o.want.commit), strings.ToLower(o.want.sourceSHA256)
	if o.want.commit != "" && !wholeCommit.MatchString(o.want.commit) {
		return nil, usagef("--commit needs the whole number of the commit, as \"git rev-parse HEAD\" prints it")
	}
	if o.want.sourceSHA256 != "" && !wholeSHA256.MatchString(o.want.sourceSHA256) {
		return nil, usagef("--source-sha256 needs 64 hexadecimal digits")
	}
	if n := strings.TrimSpace(o.want.nonce); n != "" {
		if !anyNonce.MatchString(n) {
			return nil, usagef("--nonce %.90q is no random value: 16 to 128 letters, digits, \"-\" or \"_\". Copy it again, or leave --nonce out", n)
		}
		o.want.nonce = n
	}
	var err error
	if o.keys, err = macKeys(signedBy); err != nil {
		return nil, err
	}
	o.files = fs.Args()
	if len(o.files) == 0 {
		o.files = []string{defaultOut}
		if o.want.failed {
			o.files = []string{(&buildOptions{out: defaultOut}).outOnFailure()}
		}
	}
	if len(o.files) == 1 {
		if info, err := os.Stat(o.files[0]); err == nil && info.IsDir() {
			o.dir, o.files = o.files[0], nil
		}
	}
	if o.statement == "" {
		o.statement = filepath.Join(cmp.Or(o.dir, filepath.Dir(append(o.files, "")[0])), statementFile)
	}
	return o, nil
}

func cmdVerify(args []string) int {
	say := speaker(os.Stderr, os.Getenv("GITHUB_ACTIONS") == "true")
	o, err := parseVerify(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Print(verifyUsage)
		return 0
	}
	if err != nil {
		say("%v\n  \"iogrid build verify --help\" shows the options.", err)
		return exitUsage
	}
	st, err := verify(o)
	if err != nil {
		say("not verified: %v", err)
		return exitUnproven
	}
	st.describe(say, o.want.open())
	sayOpen(say, o.want.open())
	return 0
}

func verify(o *verifyOptions) (*statement, error) {
	for _, f := range o.files {
		if _, err := os.Stat(f); errors.Is(err, os.ErrNotExist) {
			return nil, unprovenf("there is no file or folder %s", f)
		}
	}
	raw, err := os.ReadFile(o.statement)
	if errors.Is(err, os.ErrNotExist) {
		return nil, unprovenf("there is no statement of a Mac about these files: %w", err)
	}
	if err != nil {
		return nil, err
	}
	var answer struct {
		PayloadType string          `json:"payloadType"`
		Statement   json.RawMessage `json:"statement"`
	}
	if json.Unmarshal(raw, &answer) == nil && answer.PayloadType == "" {
		raw = answer.Statement
	}
	st, err := openStatement(raw, o.keys)
	if err == nil {
		err = st.check(o.want)
	}
	if err != nil {
		return nil, err
	}
	files := o.files
	if o.dir != "" {
		if err := st.strangers(o.dir); err != nil {
			return nil, err
		}
		for name := range st.files {
			files = append(files, filepath.Join(o.dir, name))
		}
		slices.Sort(files)
	}
	for _, file := range files {
		a, err := measured(file)
		if err == nil {
			err = st.has(a)
		}
		if err != nil {
			return nil, err
		}
	}
	return st, nil
}

// measured returns the name, the size and the checksum of a file that is here.
func measured(path string) (artifact, error) {
	f, err := os.Open(path)
	if err != nil {
		return artifact{}, err
	}
	defer f.Close()
	sum := sha256.New()
	n, err := io.Copy(sum, f)
	return artifact{filepath.Base(path), n, hex.EncodeToString(sum.Sum(nil))}, err
}
