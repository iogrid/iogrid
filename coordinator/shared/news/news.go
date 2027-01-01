// Package news tells identity-svc of what people get a mail about (docs/adr/0017-mails-that-people-need.md).
//
// The service where something happens knows it from its own tables, and says it with a name that
// is the same each time. identity-svc knows the address, has the words, and writes one mail for one
// name, however often and by however many pods it is told. So a Teller keeps nothing: after a
// restart it says the news of the last hours again, and nothing comes of it.
package news

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// The kinds of news that a service can tell.
const (
	Ready  = "ready"  // a computer was looked at and may work
	First  = "first"  // somebody got GRID for a computer for the first time
	Silent = "silent" // no sign of a computer for an hour
	Low    = "low"    // the GRID last for a few minutes more. Minutes
	Kept   = "kept"   // the GRID are used up, and what a phone has is kept. Day
	Paid   = "paid"   // GRID that somebody bought are here. Minutes, Late, Test
	Opens  = "opens"  // a phone begins for which no computer was connected, and its person has asked to hear it

	Wallet    = "wallet"     // somebody has a new wallet for what the computer earns. Day
	WalletOff = "wallet-off" // a wallet was taken off an account
	Alarm     = "alarm"      // new alarms stand in the admin console. Alarms
)

// Path is where identity-svc takes them.
const Path = "/internal/v1/mails"

// Facts are what stands in the mail besides its own words. A mail lies open at each server on its way and in
// the mailbox, so nothing is here that somebody has typed, as the name of a phone, and no amount: the page
// behind the button has them, for whoever is signed in. The one name in a mail is that of the workspace of a
// payment, and identity-svc reads it from its own table.
type Facts struct {
	Minutes int    `json:"minutes,omitempty"` // left, or that it took
	Day     string `json:"day,omitempty"`     // 2006-01-02
	Late    bool   `json:"late,omitempty"`    // the payment came after its time
	Test    bool   `json:"test,omitempty"`    // it was a test payment: nobody was charged
	Alarms  int    `json:"alarms,omitempty"`  // how many
}

// Event is one thing that happened to one person.
type Event struct {
	Kind string `json:"kind"`
	// Name is the same whenever this event is told, and no other one of its kind has it.
	Name string `json:"event"`
	// About is the computer or the workspace. Of some kinds there is one mail about it in some days.
	About string `json:"about"`
	// Whose it is: a person, or the workspace that this person owns. Of a payment by a person whose
	// account is deleted, the owner of the workspace in About gets the mail. An alarm is nobody's: it
	// goes to the operators.
	User      uuid.UUID `json:"user,omitzero"`
	Workspace uuid.UUID `json:"workspace,omitzero"`
	At        time.Time `json:"at"`
	Facts     Facts     `json:"facts"`
}

// What identity-svc answers.
const (
	Taken  = "taken"  // there will be a mail
	Waits  = "waits"  // it is kept, and no mail can leave yet
	Known  = "known"  // it was told before
	Enough = "enough" // there was a mail about this lately
	Old    = "old"    // no news any more
	Nobody = "nobody" // nobody is there to be told
	Off    = "off"    // this installation writes no such mails
)

// Always are the kinds that no switch of an installation stops: where somebody's money goes, and what an operator has
// to look at. identity-svc never answers Off to them.
var Always = map[string]bool{Wallet: true, WalletOff: true, Alarm: true}

// Look reads from a service's own tables what has happened in the last hours.
type Look func(context.Context) ([]Event, error)

// Teller looks and tells.
type Teller struct {
	to    string
	http  *http.Client
	log   *slog.Logger
	looks []Look
	told  map[string]time.Time // what identity-svc has answered already, to ask it less
}

// every is how often a Teller looks. A mail about four minutes that are left has to leave now.
const every = time.Minute

// New returns a Teller for identity-svc at its address.
func New(identityURL, serviceToken string, log *slog.Logger, looks ...Look) *Teller {
	return &Teller{
		to: strings.TrimRight(identityURL, "/"),
		http: &http.Client{Timeout: 5 * time.Second, Transport: svcauth.Transport(serviceToken,
			workload.Transport(nil, map[string]string{workload.IdentitySvc: identityURL}))},
		log: log, looks: looks, told: map[string]time.Time{},
	}
}

// Run looks once a minute until ctx ends.
func (t *Teller) Run(ctx context.Context) {
	if t.to == "" {
		t.log.Info("nobody gets a mail about what happens here: the address of identity-svc is not set")
		return
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if err := t.Round(ctx); err != nil && ctx.Err() == nil {
			t.log.WarnContext(ctx, "news were not told, they are told again in a minute", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Round looks once and tells what is new. One look that fails does not keep the others back.
func (t *Teller) Round(ctx context.Context) error {
	for name, at := range t.told {
		if time.Since(at) > 48*time.Hour { // longer than any look looks back
			delete(t.told, name)
		}
	}
	var failed error
	for _, look := range t.looks {
		ctx, cancel := context.WithTimeout(ctx, every)
		events, err := look(ctx)
		if err == nil {
			err = t.tell(ctx, events)
		}
		cancel()
		failed = errors.Join(failed, err)
	}
	return failed
}

// errOld: the identity-svc that runs does not know this kind. It is told again until a newer one takes it.
var errOld = errors.New("news: identity-svc does not take this, it may be older than this service")

func (t *Teller) tell(ctx context.Context, events []Event) error {
	var bad error
	for _, e := range events {
		name := e.Kind + " " + e.Name
		if _, done := t.told[name]; done {
			continue
		}
		answer, err := t.Say(ctx, e)
		switch {
		case errors.Is(err, errOld): // no reason to keep the next one back, and none to forget this one
			bad = errors.Join(bad, fmt.Errorf("%s: %w", e.Kind, err))
			continue
		case err != nil:
			return errors.Join(bad, err)
		case answer == Off: // it may be switched on
			return bad
		}
		t.told[name] = time.Now()
	}
	return bad
}

// Say tells one event, whatever was told before, and returns what identity-svc answers.
func (t *Teller) Say(ctx context.Context, e Event) (string, error) {
	body, err := json.Marshal(e)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.to+Path, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := t.http.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	var said struct {
		State string `json:"state"`
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 4<<10)).Decode(&said)
	switch {
	case res.StatusCode == http.StatusBadRequest, said.State == Off && Always[e.Kind]:
		return "", errOld
	case res.StatusCode != http.StatusOK:
		return "", fmt.Errorf("news: identity-svc answers %d", res.StatusCode)
	case err != nil || said.State == "":
		return "", errors.New("news: identity-svc did not say what became of it")
	}
	return said.State, nil
}
