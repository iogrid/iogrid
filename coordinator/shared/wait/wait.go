// Package wait is for the first seconds of a pod: what it connects to may refuse
// it until the network policies know its address.
package wait

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"time"
)

const limit = 30 * time.Second

// For calls try until it succeeds, for 30 seconds at most, and returns its last error.
func For(ctx context.Context, what string, try func() error) error {
	end := time.Now().Add(limit)
	for first := true; ; first = false {
		err := try()
		if err == nil || ctx.Err() != nil || time.Now().After(end) {
			return err
		}
		if first {
			slog.Warn(what+" does not answer yet; trying again for 30 seconds", slog.String("error", err.Error()))
		}
		time.Sleep(time.Second/2 + rand.N(time.Second))
	}
}
