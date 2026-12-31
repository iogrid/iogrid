package demos

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
)

// Who comes to demo-gateway with a socket.
const (
	AsViewer = "viewer"
	AsDevice = "device"
)

// HoldRequest is what a pod of demo-gateway says about a demo.
type HoldRequest struct {
	// Relay is where the other pods reach this one. It is what the lease is given to.
	Relay string `json:"relay"`
	// Epoch is 0 when a socket has come: then As and KeySHA256 (hex) say whose, and the pod
	// asks for the lease. Afterwards it is the number that the pod got.
	Epoch     int64  `json:"epoch"`
	As        string `json:"as,omitempty"`
	KeySHA256 string `json:"key_sha256,omitempty"`

	// The rest counts only with a lease.
	Viewer  bool   `json:"viewer,omitempty"`  // his socket is there
	Device  bool   `json:"device,omitempty"`  // it has said hello; the first time spends its key
	Picture bool   `json:"picture,omitempty"` // the visitor was sent one
	End     Reason `json:"end,omitempty"`
	Release bool   `json:"release,omitempty"` // the pod stops, another one may have the demo
	// AgainSHA256 (hex) is of the key with which the device comes back after its line broke. It has
	// made that itself, and sends it with its first hello. It counts from the moment in which its
	// first key is spent, and no other one takes its place. Without it a device cannot come back.
	AgainSHA256 string `json:"again_sha256,omitempty"`
	// Gaps are when the line of the device was broken, as far as the pod has not told it yet.
	Gaps []Gap `json:"gaps,omitempty"`
}

// HoldAnswer says who has the demo.
type HoldAnswer struct {
	// Mine: the pod that asks has it, with this Epoch. Otherwise the one at Holder has.
	Mine   bool   `json:"mine"`
	Epoch  int64  `json:"epoch"`
	Holder string `json:"holder,omitempty"`
	State  State  `json:"state"`

	// IdleSeconds is how long the phone may stand untouched, if the maker of its link has set
	// that; otherwise builds.NoTimeLimit. RunSeconds is always that: no phone ends because of the
	// time that it has run. It is there for the demo-gateway of before, which takes 0 as "now".
	IdleSeconds int `json:"idle_seconds"`
	RunSeconds  int `json:"run_seconds"`
	// EndsInSeconds is there when the phone will end soon, with EndsWhy as the reason: no_credit
	// when the credit of its owner is running out, time_over when the maker of its link lets it
	// run no longer, moving when its Mac is needed. The visitor hears of it. Credit that comes in time
	// takes it away again, and so does an owner of a Mac who changes his mind.
	EndsInSeconds *int   `json:"ends_in_seconds,omitempty"`
	EndsWhy       Reason `json:"ends_why,omitempty"`
	// LeaseSeconds is how long the pod may go on without another answer.
	LeaseSeconds int `json:"lease_seconds"`

	// Returns: a device whose line broke may come back, whenever that is. A pod may send AgainSHA256
	// and Gaps only when it has got this: the build-gateway of before takes no field that it does not know.
	Returns bool `json:"returns"`
	// Again: the key was the one to come back with. Had: the demo has its device already, and the
	// hash of its second key is taken down, so it can come back. Before: the pod that had the demo
	// until now, when that is another one. It may not know that yet.
	Again  bool   `json:"again,omitempty"`
	Had    bool   `json:"had,omitempty"`
	Before string `json:"before,omitempty"`
	// AwaySince goes to the pod that has just got the demo: from when on its device is on the way.
	AwaySince *time.Time `json:"away_since,omitempty"`

	// Direct: the two may look for a direct way to each other, with these STUN servers (host:port).
	// It comes with each renewal, so switching it off counts for the demos that run, too.
	Direct bool     `json:"direct,omitempty"`
	Stun   []string `json:"stun,omitempty"`
}

// Hold gives the lease of a demo to one pod, renews it, and takes down what that pod has
// seen. Refusals: ErrNoDemo, also for a wrong key, ErrSpent for a second device, and
// ErrLost for an old Epoch: then the pod has to drop the session at once. Only an "End" of the
// visitor counts from there, too.
//
// A pod that gets no answer keeps what it has: nobody else can get the demo without an answer
// from here either. So its lease may be long over when it renews that, and it gets it, unless
// another pod has taken the demo in the meantime.
func (s *Service) Hold(ctx context.Context, id string, req HoldRequest) (*HoldAnswer, error) {
	answer := &HoldAnswer{
		IdleSeconds: builds.NoTimeLimit, RunSeconds: builds.NoTimeLimit,
		LeaseSeconds: seconds(s.limits.Lease), Returns: true,
		Direct: s.direct, Stun: s.stun,
	}
	if req.Relay == "" || req.End != "" && !ofRelay[req.End] {
		return nil, ErrNoDemo
	}
	var fresh []byte // the hash of a key to come back with
	if req.AgainSHA256 != "" {
		var err error
		if fresh, err = hex.DecodeString(req.AgainSHA256); err != nil || len(fresh) != sha256.Size {
			return nil, ErrNoDemo
		}
	}
	// A socket whose key may be wrong. A renewal never waits behind those, and none of them behind
	// the calls of strangers at POST /v1/demos: a device that is not let in ends its demo. They need
	// no limit here, demo-gateway asks about a few at a time.
	if req.Epoch == 0 {
		leave, err := place(ctx, s.checks)
		if err != nil {
			return nil, err
		}
		defer leave()
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var status Status
		var viewer, device, again []byte
		var spent, held bool
		var holder string
		var epoch int64
		var idle *int
		err := tx.QueryRow(ctx, `
SELECT status, viewer_key_sha256, device_key_sha256, again_key_sha256, device_at IS NOT NULL, relay, epoch, lease_until > now(),
       (SELECT idle_seconds FROM build_gateway_demo_links l WHERE l.id = link_id),
       CASE WHEN LEAST(ends_at, moves_at) IS NOT NULL THEN GREATEST(0, CEIL(EXTRACT(EPOCH FROM LEAST(ends_at, moves_at) - now())))::int END,
       CASE WHEN moves_at = LEAST(ends_at, moves_at) THEN 'moving' ELSE ends_why END
  FROM build_gateway_demos WHERE id = $1 FOR UPDATE`, id).Scan(&status, &viewer, &device, &again, &spent, &holder, &epoch, &held, &idle, &answer.EndsInSeconds, &answer.EndsWhy)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoDemo
		}
		if err != nil {
			return err
		}
		if idle != nil {
			answer.IdleSeconds = *idle
		}
		if req.Epoch == 0 {
			want := map[string][]byte{AsViewer: viewer, AsDevice: device}[req.As]
			switch {
			case req.As == AsDevice && again != nil && hex.EncodeToString(again) == req.KeySHA256:
				answer.Again = true
			case want == nil || hex.EncodeToString(want) != req.KeySHA256:
				return ErrNoDemo
			case req.As == AsDevice && spent:
				return ErrSpent
			}
			if status == Ended {
				return s.answer(ctx, tx, id, answer)
			}
			if held && req.As == AsViewer {
				// He may be gone before the pod with the session says that he was here, see expire.
				if _, err := tx.Exec(ctx, `UPDATE build_gateway_demos SET viewer_seen_at = now() WHERE id = $1`, id); err != nil {
					return err
				}
			}
			if held {
				answer.Epoch, answer.Holder, answer.Had = epoch, holder, again != nil
				return s.answer(ctx, tx, id, answer)
			}
			if spent && again == nil {
				// The pod that had the device is gone, and with it a device that cannot come back.
				if err := end(ctx, tx, id, Interrupted); err != nil {
					return err
				}
				return s.answer(ctx, tx, id, answer)
			}
			if err := s.away(ctx, tx, id); err != nil {
				return err
			}
			if answer.AwaySince, err = gapSince(ctx, tx, id); err != nil {
				return err
			}
			epoch++
			if holder != req.Relay {
				answer.Before = holder
			}
		} else if req.Epoch != epoch || req.Relay != holder {
			if req.End != EndedByVisitor {
				return ErrLost
			}
			// He has pressed "End", and that pod could not say so before another one got his phone. It is his word, whoever brings it.
			if err := end(ctx, tx, id, req.End); err != nil {
				return err
			}
			return s.answer(ctx, tx, id, answer)
		} else if !held {
			if err := s.stillHere(ctx, tx, id); err != nil {
				return err
			}
		}
		answer.Mine, answer.Epoch = true, epoch
		answer.Had = again != nil || fresh != nil && req.Device && !spent
		if status == Ended {
			return s.answer(ctx, tx, id, answer)
		}
		lease := s.limits.Lease
		if req.Release {
			lease = 0
		}
		if _, err := tx.Exec(ctx, `
UPDATE build_gateway_demos
   SET relay = $2, epoch = $3, lease_until = now() + $4::interval,
       viewer_seen_at = CASE WHEN $5 THEN now() ELSE viewer_seen_at END,
       again_key_sha256 = CASE WHEN $6 AND device_at IS NULL THEN $8 ELSE again_key_sha256 END,
       device_at = CASE WHEN $6 THEN COALESCE(device_at, now()) ELSE device_at END,
       picture_at = CASE WHEN $7 THEN COALESCE(picture_at, now()) ELSE picture_at END,
       status = CASE WHEN $7 OR picture_at IS NOT NULL THEN 'running' WHEN $6 THEN 'starting' ELSE status END
 WHERE id = $1`, id, req.Relay, epoch, lease, req.Viewer || req.As == AsViewer, req.Device, req.Picture, fresh); err != nil {
			return err
		}
		if answer.Had {
			if err := writeGaps(ctx, tx, id, req.Gaps); err != nil {
				return err
			}
		}
		if req.Release {
			if err := released(ctx, tx, id); err != nil {
				return err
			}
		}
		if req.End != "" {
			if err := end(ctx, tx, id, req.End); err != nil {
				return err
			}
		}
		return s.answer(ctx, tx, id, answer)
	})
	if err != nil {
		return nil, err
	}
	if req.End != "" {
		s.log.Info("demo ended", slog.String("demo_id", id), slog.String("reason", string(answer.State.Reason)))
	}
	return answer, nil
}

func (s *Service) answer(ctx context.Context, tx pgx.Tx, id string, a *HoldAnswer) error {
	st, err := s.stateIn(ctx, tx, id)
	if err == nil {
		a.State = *st
	}
	return err
}

func seconds(d time.Duration) int { return int(d / time.Second) }
