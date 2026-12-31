// Package guess notices when somebody tries sign-in codes over many mailboxes.
//
// One mailbox is safe by its own limits: 25 wrong tries a day, then one for each code. Over all of them only the hundred
// codes an hour hold, which are up to 12,000 tries a day against codes of six digits. So a person has to hear of it
// (issue #1126).
package guess

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"
)

// steps are the wrong tries of a day at which the operators hear of it, each step once a day. A usual day has a
// handful. At the first one the chance that somebody has hit a code is 1 in 10,000.
var steps = []int{100, 1000, 5000}

const every = 5 * time.Minute

// Watch looks at the wrong tries of the last 24 hours.
type Watch struct {
	Count func(ctx context.Context) (wrong, mailboxes int, err error)
	Raise func(ctx context.Context, kind, reference, text string) error
	Log   *slog.Logger
}

// Run looks now and every five minutes, until ctx ends.
func (w Watch) Run(ctx context.Context) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if err := w.look(ctx, time.Now()); err != nil && ctx.Err() == nil {
			w.Log.ErrorContext(ctx, "nobody hears whether sign-in codes are guessed", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// look raises the alarm of the highest step that is reached. The alarm box takes the same kind and reference once, so
// neither the next look nor another replica makes a second one.
func (w Watch) look(ctx context.Context, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	wrong, mailboxes, err := w.Count(ctx)
	if err != nil {
		return err
	}
	reached := 0
	for _, step := range steps {
		if wrong >= step {
			reached = step
		}
	}
	if reached == 0 {
		return nil
	}
	return w.Raise(ctx, "sign_in_codes_guessed", fmt.Sprintf("%s %d", now.UTC().Format(time.DateOnly), reached), fmt.Sprintf(
		"In the last 24 hours %d wrong sign-in codes were typed, for %d mailboxes. A usual day has a handful, so somebody may be guessing. "+
			"The chance that one of the tries hit a code is about 1 in %d. The limits go on holding: 25 tries a day for a mailbox, 100 codes an hour in all.",
		wrong, mailboxes, 1_000_000/wrong))
}

// Billing gives the alarms to billing-svc, which shows them to the operators and mails them.
func Billing(url, serviceToken string) func(ctx context.Context, kind, reference, text string) error {
	client := &http.Client{Timeout: 10 * time.Second}
	return func(ctx context.Context, kind, reference, text string) error {
		body, err := json.Marshal(map[string]string{"kind": kind, "reference": reference, "text": text})
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url+"/v1/alarms", bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+serviceToken)
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		if resp.StatusCode/100 != 2 {
			return fmt.Errorf("billing-svc answers %d to an alarm", resp.StatusCode)
		}
		return nil
	}
}
