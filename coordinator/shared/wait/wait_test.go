package wait

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

var errAway = errors.New("away")

func TestFor(t *testing.T) {
	for _, c := range []struct {
		name          string
		answers, stop time.Duration // since the start; 0 is never
		want          error
		least, most   time.Duration
	}{
		{name: "it answers late", answers: 10 * time.Second, least: 10 * time.Second, most: 12 * time.Second},
		{name: "it never answers", want: errAway, least: 30 * time.Second, most: 32 * time.Second},
		{name: "nobody waits any more", stop: 5 * time.Second, want: errAway, least: 5 * time.Second, most: 7 * time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				if c.stop > 0 {
					time.AfterFunc(c.stop, cancel)
				}
				start := time.Now()
				err := For(ctx, "the store", func() error {
					if c.answers > 0 && time.Since(start) >= c.answers {
						return nil
					}
					return errAway
				})
				if took := time.Since(start); err != c.want || took < c.least || took > c.most {
					t.Errorf("it ended with %v after %s", err, took)
				}
			})
		})
	}
}

func TestForDoesNotRepeatWhatWorks(t *testing.T) {
	calls := 0
	if err := For(context.Background(), "the store", func() error { calls++; return nil }); err != nil || calls != 1 {
		t.Errorf("%d calls, %v", calls, err)
	}
}
