package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// buildClient speaks the API for builds. The contract is in docs/adr/0003-ios-build-delivery.md,
// and what Android adds in docs/contracts/builds-v1.
type buildClient struct {
	base, apiKey string
	http         *http.Client
	// giveUp is how long the service may be away, first and longest are the pauses
	// between two attempts, and stall is how long a connection may stand still.
	giveUp, first, longest, stall time.Duration
	say                           func(format string, args ...any)
}

func newBuildClient(base, apiKey string, say func(string, ...any)) *buildClient {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ExpectContinueTimeout = 10 * time.Second
	return &buildClient{
		base: strings.TrimRight(base, "/"), apiKey: apiKey, http: &http.Client{Transport: t}, say: say,
		giveUp: 15 * time.Minute, first: time.Second, longest: 30 * time.Second, stall: 2 * time.Minute,
	}
}

type buildView struct {
	ID            string `json:"id"`
	Platform      string `json:"platform"`
	Status        string `json:"status"`
	StatusNote    string `json:"status_note"`
	ExitCode      int    `json:"exit_code"`
	QueuePosition int    `json:"queue_position"`
	WaitingReason string `json:"waiting_reason"`
	// NoneCan: it waits, and no connected machine can run it. CouldRun says what kind could.
	NoneCan     bool       `json:"none_can"`
	CouldRun    string     `json:"could_run"`
	ResultsNote string     `json:"results_note"`
	Artifacts   []artifact `json:"artifacts"`
	// An older service, or an older Mac behind it, has none of these three. Failure is one
	// word for who failed.
	ArtifactsOnFailure []artifact `json:"artifacts_on_failure"`
	Failure            string     `json:"failure"`
	Measured           *madeWith  `json:"measured"`
	// Errors are the lines of its log that name one, if it has failed. An older service has none.
	Errors []struct {
		Text string `json:"text"`
		File string `json:"file"`
		Line int    `json:"line"`
	} `json:"errors"`
	// Statement is what the Mac has signed about them, see build_verify.go. An older
	// service has neither this nor the note that says why it is missing.
	Statement     json.RawMessage `json:"statement,omitempty"`
	StatementNote string          `json:"statement_note"`
}

// madeWith is what the Mac has found where the command ran.
type madeWith struct {
	Xcode      string `json:"xcode"`
	XcodeBuild string `json:"xcode_build"`
	IOSSDK     string `json:"ios_sdk"`
	MacOS      string `json:"macos"`
	MacOSBuild string `json:"macos_build"`
	Image      string `json:"image"`
	Simulators []struct {
		Name string `json:"name"`
		OS   string `json:"os"`
	} `json:"simulators"`
}

type artifact struct {
	Name   string `json:"name"`
	Size   int64  `json:"size_bytes"`
	SHA256 string `json:"sha256"`
}

func (b *buildView) ended() bool {
	switch b.Status {
	case "succeeded", "failed", "timed_out", "cancelled", "rejected":
		return true
	}
	return false
}

// apiError is an answer that says no.
type apiError struct {
	status     int
	code, text string
	retryAfter time.Duration
}

func (e *apiError) Error() string {
	if e.text == "" {
		return fmt.Sprintf("the service answered %d %s", e.status, http.StatusText(e.status))
	}
	return e.text
}

// again reports whether the same request may succeed later.
func (e *apiError) again() bool {
	switch e.code {
	case "transfer_broke_off", "checksum_mismatch":
		return true
	case "no_object_store", "no_secrets_key", "store_full", "no_testflight", "platform_off", "programs_off", "too_many", "daily_limit_reached": // 5xx or 429, but nothing that passes soon
		return false
	}
	return e.status == http.StatusTooManyRequests || e.status == http.StatusRequestTimeout || e.status >= 500
}

// do sends a request; the caller closes the body. An answer that is no success
// is an *apiError.
func (c *buildClient) do(req *http.Request) (*http.Response, error) {
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("User-Agent", "iogrid-cli/"+version)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close()
	e := &apiError{status: resp.StatusCode}
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil {
		e.retryAfter = time.Duration(s) * time.Second
	}
	var body struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body) == nil {
		e.code, e.text = body.Error, body.Message
	}
	if resp.StatusCode == http.StatusUnauthorized {
		e.text = "the service does not know this API key. The one for the VPN does not work for builds. How to get one:\n  " + keyHelp
	}
	return nil, e
}

// retry calls f until it succeeds, says something final, or the service has been
// away for too long. f reports with progress that it got something done.
func (c *buildClient) retry(ctx context.Context, what string, f func(progress func()) error) error {
	pause, since := c.first, time.Now()
	for {
		err := f(func() { pause, since = c.first, time.Now() })
		if err == nil || ctx.Err() != nil {
			return errors.Join(err, ctx.Err())
		}
		var e *apiError
		if errors.As(err, &e) && !e.again() {
			return err
		}
		if time.Since(since) > c.giveUp {
			return fmt.Errorf("%s: gave up after %s: %w", what, c.giveUp, err)
		}
		wait := pause
		if e != nil {
			wait = min(max(wait, e.retryAfter), 2*time.Minute)
		}
		c.say("%s: %v; trying again in %s", what, err, wait)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		pause = min(2*pause, c.longest)
	}
}

// watch returns a context that ends when alive is not called for c.stall.
func (c *buildClient) watch(ctx context.Context) (_ context.Context, alive, stop func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	t := time.AfterFunc(c.stall, func() { cancel(fmt.Errorf("nothing came for %s", c.stall)) })
	return ctx, func() { t.Reset(c.stall) }, func() { t.Stop(); cancel(nil) }
}

// aliveReader calls alive for everything it reads.
type aliveReader struct {
	io.Reader
	alive func()
}

func (r aliveReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.alive()
	}
	return n, err
}

// call sends in as JSON (nil: no body) and reads the answer into out (nil: there is none).
func (c *buildClient) call(ctx context.Context, what, method, path string, in, out any) error {
	return c.callOnce(ctx, what, method, path, "", in, out)
}

// callOnce is call for something that may happen only once, however often the request has
// to be sent: key is its Idempotency-Key.
func (c *buildClient) callOnce(ctx context.Context, what, method, path, key string, in, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return c.retry(ctx, what, func(func()) error {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		var body io.Reader
		if in != nil {
			body = bytes.NewReader(raw)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
		if err != nil {
			return err
		}
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		resp, err := c.do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if out == nil {
			return nil
		}
		return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out)
	})
}

type buildRequest struct {
	Platform      string            `json:"platform,omitempty"` // an older service does not know it
	Source        string            `json:"source"`
	BuildCommand  string            `json:"build_command"`
	XcodeVersion  string            `json:"xcode_version,omitempty"`
	EnvVars       map[string]string `json:"env_vars,omitempty"`
	Secrets       map[string]string `json:"secrets,omitempty"`
	ArtifactPaths []string          `json:"artifact_paths"`
	TimeoutSecs   int               `json:"timeout_secs,omitempty"`
	LeaseSecs     int               `json:"lease_secs,omitempty"`
	Nonce         string            `json:"nonce,omitempty"`

	ArtifactPathsOnFailure []string `json:"artifact_paths_on_failure,omitempty"`
}

type submitted struct {
	BuildID string `json:"build_id"`
	Status  string `json:"status"`
	// RoomLeft is how much may still be kept for this customer; an older service does not say
	// it. Warning says that it may be too little for the results of the build.
	RoomLeft *int64 `json:"room_left_bytes"`
	Warning  string `json:"warning"`
}

// buildID is what an id may look like: it stands in commands that people and scripts start.
var buildID = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z-]{0,63}$`)

// submit makes a new build, which then waits for its source. If the answer gets lost, the
// order is sent again with the same key and gives the same build. An older service makes a
// second one then; the first one never gets a source, which costs nothing, and ends by itself.
func (c *buildClient) submit(ctx context.Context, in buildRequest) (out submitted, err error) {
	err = c.callOnce(ctx, "submitting the build", http.MethodPost, "/v1/builds", rand.Text(), in, &out)
	var no *apiError
	if len(in.ArtifactPathsOnFailure) > 0 && errors.As(err, &no) && no.code == "invalid_body" && strings.Contains(no.text, "artifact_paths_on_failure") {
		c.say("this service does not return files of a failed build yet, so the build goes without --result-on-failure")
		in.ArtifactPathsOnFailure = nil
		return c.submit(ctx, in)
	}
	if id := out.BuildID; err == nil && id != "" && !buildID.MatchString(id) {
		out.BuildID = ""
		return out, fmt.Errorf("the service at %s calls the build %.80q, and that is no id", c.base, id)
	}
	if err == nil && (out.BuildID == "" || out.Status != "awaiting_source") {
		err = fmt.Errorf("the service at %s does not take uploaded source yet (the build is %q)", c.base, out.Status)
	}
	return out, err
}

func buildPath(id string) string { return "/v1/builds/" + url.PathEscape(id) }

func (c *buildClient) get(ctx context.Context, id string) (*buildView, error) {
	var b buildView
	return &b, c.call(ctx, "asking for the build", http.MethodGet, buildPath(id), nil, &b)
}

func (c *buildClient) cancel(ctx context.Context, id string) error {
	var b buildView
	return c.call(ctx, "cancelling the build", http.MethodDelete, buildPath(id)+"?reason=cancelled+with+the+tool", nil, &b)
}

// endLease lets the build go on without the tool. One that has ended stays as it is.
func (c *buildClient) endLease(ctx context.Context, id string) error {
	var b buildView
	return c.call(ctx, "asking for the build", http.MethodDelete, buildPath(id)+"/lease", nil, &b)
}

func (c *buildClient) upload(ctx context.Context, id string, src *source) error {
	return c.retry(ctx, "sending the source", func(func()) error {
		f, err := os.Open(src.path)
		if err != nil {
			return err
		}
		defer f.Close()
		ctx, alive, stop := c.watch(ctx)
		defer stop()
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.base+buildPath(id)+"/source", aliveReader{f, alive})
		if err != nil {
			return err
		}
		req.ContentLength = src.size
		req.Header.Set("Content-Type", "application/gzip")
		req.Header.Set("X-Iogrid-Sha256", src.sha256)
		// So a refusal comes before a gigabyte has been sent.
		req.Header.Set("Expect", "100-continue")
		resp, err := c.do(req)
		if err != nil {
			return errors.Join(err, context.Cause(ctx))
		}
		return resp.Body.Close()
	})
}

// follow writes the log to out until the build has ended. After a lost connection it
// goes on with the next line.
func (c *buildClient) follow(ctx context.Context, id string, out io.Writer) error {
	last := ""
	return c.retry(ctx, "reading the log", func(progress func()) error {
		ctx, alive, stop := c.watch(ctx)
		defer stop()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+buildPath(id)+"/logs", nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "text/event-stream")
		if last != "" {
			req.Header.Set("Last-Event-ID", last)
		}
		resp, err := c.do(req)
		if err != nil {
			return errors.Join(err, context.Cause(ctx))
		}
		defer resp.Body.Close()
		// The service sends something at least every 15 seconds.
		in := bufio.NewReader(aliveReader{resp.Body, func() { alive(); progress() }})
		var event, eventID, data string
		for {
			text, err := in.ReadString('\n')
			if err != nil {
				if cause := context.Cause(ctx); cause != nil {
					err = cause
				}
				return fmt.Errorf("the connection was lost: %w", err)
			}
			field, value, _ := strings.Cut(strings.TrimRight(text, "\r\n"), ":")
			value = strings.TrimPrefix(value, " ")
			switch field {
			case "id":
				eventID = value
			case "event":
				event = value
			case "data":
				data = value
			}
			if strings.TrimRight(text, "\r\n") != "" {
				continue
			}
			if event == "end" {
				return nil
			}
			var line struct {
				Text string    `json:"text"`
				At   time.Time `json:"at"`
			}
			if data != "" && json.Unmarshal([]byte(data), &line) == nil {
				if strings.HasPrefix(line.Text, "[iogrid] ") && !line.At.IsZero() { // the provider's program says what it does
					line.Text = line.At.Local().Format(time.TimeOnly) + " " + line.Text
				}
				if _, err := fmt.Fprintln(out, line.Text); err != nil {
					return err
				}
			}
			if eventID != "" {
				last = eventID
			}
			event, eventID, data = "", "", ""
		}
	})
}

// The names that the service allows for a result (ADR 0003). A name becomes a file
// here, so this is not left to the other side.
var artifactName = regexp.MustCompile(`^[A-Za-z0-9_+-][A-Za-z0-9._+-]{0,127}$`)

var errDamaged = &apiError{text: "it arrives damaged each time"}

// The two lists of files that a build can return, as the service names them in a path.
const (
	listResults   = "artifacts"
	listOnFailure = "artifacts-on-failure"
)

// download stores a file of list in dir. The file appears under its name only when it is
// complete.
func (c *buildClient) download(ctx context.Context, id, list string, a artifact, dir string) error {
	if !artifactName.MatchString(a.Name) {
		return fmt.Errorf("the service sent a file name that is not allowed: %q", a.Name)
	}
	part := filepath.Join(dir, "."+a.Name+".part")
	f, err := os.Create(part)
	if err != nil {
		return err
	}
	defer os.Remove(part)
	defer f.Close()
	damaged := 0
	err = c.retry(ctx, "downloading "+a.Name, func(progress func()) error {
		have, err := f.Seek(0, io.SeekEnd)
		if err != nil {
			return err
		}
		if have < a.Size {
			if err := c.downloadRest(ctx, id, list, a, f, have, progress); err != nil {
				return err
			}
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		sum := sha256.New()
		if _, err := io.Copy(sum, f); err != nil {
			return err
		}
		if hex.EncodeToString(sum.Sum(nil)) == a.SHA256 {
			return nil
		}
		if damaged++; damaged == 3 {
			return errDamaged
		}
		return errors.Join(errors.New("it arrived damaged"), f.Truncate(0))
	})
	if err != nil {
		return err
	}
	return errors.Join(f.Close(), os.Rename(part, filepath.Join(dir, a.Name)))
}

func (c *buildClient) downloadRest(ctx context.Context, id, list string, a artifact, f *os.File, have int64, progress func()) error {
	ctx, alive, stop := c.watch(ctx)
	defer stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+buildPath(id)+"/"+list+"/"+url.PathEscape(a.Name), nil)
	if err != nil {
		return err
	}
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	resp, err := c.do(req)
	if err != nil {
		return errors.Join(err, context.Cause(ctx))
	}
	defer resp.Body.Close()
	if have > 0 && resp.StatusCode != http.StatusPartialContent {
		if err := f.Truncate(0); err != nil {
			return err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
	if _, err := io.Copy(f, aliveReader{resp.Body, func() { alive(); progress() }}); err != nil {
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		}
		return fmt.Errorf("the connection was lost: %w", err)
	}
	return nil
}
