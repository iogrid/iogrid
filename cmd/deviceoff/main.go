// deviceoff switches one registered iPhone off at Apple, found by its model. It can do nothing
// else there: see gate. Nothing is deleted, and "Enable" on Apple's website brings it back.
//
// It is a program of its own because cmd/adhoc promises that it never changes a device.
// Everybody can read the log of this repository, so it prints numbers and fixed sentences only.
// What names a profile goes into the file --out, and no device's name or number is ever asked for.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const usage = `deviceoff --model MODEL --out FILE [--off --profiles N]

  Looks which iPhones of that model are registered at Apple and switched on, and which profiles
  name the one. The profiles are written to FILE. It changes nothing without --off.
  --off          switches it off, if it is the only one of that model that is on
  --profiles N   the number of profiles that the look before has shown: with another number it stops

The key is APP_STORE_CONNECT_ISSUER_ID, APP_STORE_CONNECT_KEY_ID and APP_STORE_CONNECT_PRIVATE_KEY.
Exit code: 0, 1 when something is not as it has to be, 2 for a wrong call.
`

const appleHost = "api.appstoreconnect.apple.com"

var (
	profileDevices = regexp.MustCompile(`^/v1/profiles/[A-Za-z0-9-]{1,64}/devices$`)
	entryID        = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

// gate is what every request goes through last. It lets three reads pass, and the one order that
// it was made for: this device, off.
type gate struct {
	off  string // the id of the device; empty when nothing may change
	next http.RoundTripper
}

func order(id string) []byte {
	return fmt.Appendf(nil, `{"data":{"type":"devices","id":%q,"attributes":{"status":"DISABLED"}}}`, id)
}

func (g gate) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	u := r.URL
	reads := r.Method == http.MethodGet && len(body) == 0 &&
		(u.Path == "/v1/devices" || u.Path == "/v1/profiles" || profileDevices.MatchString(u.Path))
	orders := r.Method == http.MethodPatch && g.off != "" && u.Path == "/v1/devices/"+g.off &&
		u.RawQuery == "" && bytes.Equal(body, order(g.off))
	if u.Scheme != "https" || u.Host != appleHost || r.Host != appleHost || u.User != nil || u.RawPath != "" || !reads && !orders {
		return nil, errForbidden
	}
	return g.next.RoundTrip(r)
}

var errForbidden = errors.New("this program does not send such a request")

type program struct {
	apple    http.RoundTripper
	now      func() time.Time
	sleep    func(time.Duration)
	getenv   func(string) string
	out, err io.Writer
}

func (p *program) say(format string, args ...any) { _, _ = fmt.Fprintf(p.out, format+"\n", args...) }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	p := &program{
		apple: &http.Transport{ForceAttemptHTTP2: true}, now: time.Now, sleep: time.Sleep,
		getenv: os.Getenv, out: os.Stdout, err: os.Stderr,
	}
	code := p.run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}

func (p *program) run(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("deviceoff", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	model := fs.String("model", "", "")
	out := fs.String("out", "", "")
	off := fs.Bool("off", false, "")
	seen := fs.Int("profiles", -1, "")
	if fs.Parse(args) != nil || fs.NArg() > 0 || *model == "" || *out == "" || *off != (*seen >= 0) {
		_, _ = fmt.Fprint(p.err, usage)
		return 2
	}
	key, err := readKey(p.getenv)
	if err != nil {
		_, _ = fmt.Fprintf(p.err, "deviceoff: %v\n", err)
		return 2
	}
	if err := p.work(ctx, &client{p: p, key: key}, *model, *out, *off, *seen); err != nil {
		_, _ = fmt.Fprintf(p.err, "deviceoff: %v\n", err)
		return 1
	}
	return 0
}

func (p *program) work(ctx context.Context, c *client, model, out string, off bool, seen int) error {
	before, err := c.iphones(ctx)
	if err != nil {
		return err
	}
	on, isOff, others := split(before, model)
	p.say("iPhones of that model: %d on, %d off", len(on), len(isOff))
	p.say("other iPhones: %d on", len(others))
	var private strings.Builder
	for _, d := range before {
		_, _ = fmt.Fprintf(&private, "iPhone: model %q, %s\n", d.Attributes.Model, d.Attributes.Status)
	}
	if len(on) != 1 {
		if err := os.WriteFile(out, []byte(private.String()), 0o600); err != nil {
			return errors.New("the file --out cannot be written")
		}
		if off || len(isOff) == 0 {
			return errors.New("there has to be exactly one of that model that is on. Nothing is changed")
		}
		p.say("nothing is changed")
		return nil
	}
	target := on[0].ID
	if !entryID.MatchString(target) {
		return errors.New("Apple names a device in a way that is not known. Nothing is changed")
	}
	named, err := c.profilesOf(ctx, target)
	if err != nil {
		return err
	}
	for _, one := range named {
		private.WriteString("profile that names it: " + one + "\n")
	}
	if err := os.WriteFile(out, []byte(private.String()), 0o600); err != nil {
		return errors.New("the file --out cannot be written")
	}
	p.say("profiles that name it: %d", len(named))
	if !off {
		p.say("nothing is changed")
		return nil
	}
	if len(named) != seen {
		return fmt.Errorf("the look before has shown %d profiles. Nothing is changed", seen)
	}

	// The same order twice does the same, so what counts is what Apple shows afterwards.
	c.off = target
	ordered := c.ask(ctx, http.MethodPatch, "/v1/devices/"+target, "", order(target), &struct{}{})
	c.off = ""
	for try := 0; ; try++ {
		after, err := c.iphones(ctx)
		if err != nil {
			return errors.Join(ordered, err, errors.New("the order has gone out, and nobody has read back what it did"))
		}
		if one := find(after, target); one != nil && one.Attributes.Status == "DISABLED" {
			_, _, left := split(after, model)
			p.say("read back at Apple: it is off")
			p.say("other iPhones: %d on", len(left))
			if len(left) != len(others) {
				return errors.New("another iPhone has changed at the same time: look at Apple's website")
			}
			return nil
		}
		if try == 5 {
			return errors.Join(ordered, errors.New("Apple does not show it as off"))
		}
		p.sleep(time.Second << try)
	}
}

type device struct {
	ID         string
	Attributes struct{ Model, DeviceClass, Status string }
}

// split sorts the iPhones: those of the model that are on, those that are not, and the others that are on.
func split(all []device, model string) (on, off, others []device) {
	for _, d := range all {
		switch isOn := d.Attributes.Status == "ENABLED"; {
		case d.Attributes.Model == model && isOn:
			on = append(on, d)
		case d.Attributes.Model == model:
			off = append(off, d)
		case isOn:
			others = append(others, d)
		}
	}
	return on, off, others
}

func find(all []device, id string) *device {
	for i := range all {
		if all[i].ID == id {
			return &all[i]
		}
	}
	return nil
}

type client struct {
	p   *program
	key *apiKey
	off string
}

// iphones does not ask for names and numbers, so this program never has them.
func (c *client) iphones(ctx context.Context) ([]device, error) {
	var found []device
	err := c.list(ctx, "/v1/devices", url.Values{"fields[devices]": {"model,deviceClass,status"}, "limit": {"200"}},
		func(data, _ json.RawMessage) (int, error) {
			var page []device
			err := json.Unmarshal(data, &page)
			for _, d := range page {
				if d.Attributes.DeviceClass == "IPHONE" {
					found = append(found, d)
				}
			}
			return len(page), err
		})
	return found, err
}

// profilesOf returns the valid profiles that name the device. A profile for the App Store names none.
func (c *client) profilesOf(ctx context.Context, id string) ([]string, error) {
	type profile struct {
		ID            string
		Attributes    struct{ Name, ProfileType, ProfileState string }
		Relationships struct {
			BundleID struct{ Data struct{ ID string } }
		}
	}
	var all []profile
	identifier := map[string]string{}
	err := c.list(ctx, "/v1/profiles", url.Values{
		"fields[profiles]": {"name,profileType,profileState,bundleId"}, "include": {"bundleId"},
		"fields[bundleIds]": {"identifier"}, "limit": {"200"},
	}, func(data, included json.RawMessage) (int, error) {
		var page []profile
		var with []struct {
			ID         string
			Attributes struct{ Identifier string }
		}
		err := json.Unmarshal(data, &page)
		if len(included) > 0 {
			err = errors.Join(err, json.Unmarshal(included, &with))
		}
		for _, b := range with {
			identifier[b.ID] = b.Attributes.Identifier
		}
		all = append(all, page...)
		return len(page), err
	})
	if err != nil {
		return nil, err
	}
	var named []string
	for _, one := range all {
		kind := one.Attributes.ProfileType
		if one.Attributes.ProfileState != "ACTIVE" || !strings.HasSuffix(kind, "_ADHOC") && !strings.HasSuffix(kind, "_DEVELOPMENT") {
			continue
		}
		var devices []device
		err := c.list(ctx, "/v1/profiles/"+one.ID+"/devices", nil, func(data, _ json.RawMessage) (int, error) {
			var page []device
			err := json.Unmarshal(data, &page)
			devices = append(devices, page...)
			return len(page), err
		})
		if err != nil {
			return nil, err
		}
		if find(devices, id) != nil {
			named = append(named, fmt.Sprintf("%q, %s, for %q", one.Attributes.Name, kind, identifier[one.Relationships.BundleID.Data.ID]))
		}
	}
	return named, nil
}

// list reads every page. A list that is shorter than Apple itself says is an error.
func (c *client) list(ctx context.Context, path string, query url.Values, take func(data, included json.RawMessage) (int, error)) error {
	count, at := 0, query.Encode()
	for range 50 {
		var page struct {
			Data, Included json.RawMessage
			Links          struct{ Next string }
			Meta           struct{ Paging struct{ Total int } }
		}
		var err error
		for try := range 5 {
			if err = c.ask(ctx, http.MethodGet, path, at, nil, &page); err == nil || !errors.Is(err, errPassing) {
				break
			}
			c.p.sleep(time.Second << try)
		}
		if err != nil {
			return err
		}
		n, err := take(page.Data, page.Included)
		if err != nil {
			return errors.New("Apple's answer is not what it documents")
		}
		count += n
		if page.Links.Next == "" {
			if count < page.Meta.Paging.Total {
				return errors.New("Apple shows fewer entries than it counts, so this program cannot decide")
			}
			return nil
		}
		next, err := url.Parse(page.Links.Next)
		if err != nil || next.Host != appleHost || next.Path != path {
			return errForbidden
		}
		at = next.RawQuery
	}
	return errors.New("a list has too many pages")
}

var errPassing = errors.New("Apple does not answer, or is busy")

func (c *client) ask(ctx context.Context, method, path, query string, body []byte, into any) error {
	u := url.URL{Scheme: "https", Host: appleHost, Path: path, RawQuery: query}
	r, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return errForbidden
	}
	token, err := c.key.token(c.p.now())
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	web := &http.Client{
		Transport: gate{c.off, c.p.apple}, Timeout: time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	answer, err := web.Do(r)
	if errors.Is(err, errForbidden) {
		return errForbidden
	} else if err != nil {
		return errPassing // the error itself names the address, and that can hold the id of a device
	}
	defer func() { _ = answer.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(answer.Body, 64<<20))
	switch {
	case err != nil || answer.StatusCode == http.StatusTooManyRequests || answer.StatusCode >= 500:
		return errPassing
	case answer.StatusCode != http.StatusOK:
		return fmt.Errorf("Apple answers %d to a %s", answer.StatusCode, method)
	case json.Unmarshal(raw, into) != nil:
		return errors.New("Apple's answer is not what it documents")
	}
	return nil
}
