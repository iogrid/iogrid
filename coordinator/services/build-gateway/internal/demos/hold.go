package demos

import (
	"context"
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
	// run no longer. The visitor hears of it. Credit that comes in time takes it away again.
	EndsInSeconds *int   `json:"ends_in_seconds,omitempty"`
	EndsWhy       Reason `json:"ends_why,omitempty"`
	// LeaseSeconds is how long the pod may go on without another answer.
	LeaseSeconds int `json:"lease_seconds"`

	// Direct: the two may look for a direct way to each other, with these STUN servers (host:port).
	// It comes with each renewal, so switching it off counts for the demos that run, too.
	Direct bool     `json:"direct,omitempty"`
	Stun   []string `json:"stun,omitempty"`
}

// Hold gives the lease of a demo to one pod, renews it, and takes down what that pod has
// seen. Refusals: ErrNoDemo, also for a wrong key, ErrSpent for a second device, and
// ErrLost for an old Epoch: then the pod has to drop the session at once.
func (s *Service) Hold(ctx context.Context, id string, req HoldRequest) (*HoldAnswer, error) {
	answer := &HoldAnswer{
		IdleSeconds: builds.NoTimeLimit, RunSeconds: builds.NoTimeLimit,
		LeaseSeconds: seconds(s.limits.Lease),
		Direct:       s.direct, Stun: s.stun,
	}
	if req.Relay == "" || req.End != "" && !ofRelay[req.End] {
		return nil, ErrNoDemo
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
		var viewer, device []byte
		var spent, held bool
		var holder string
		var epoch int64
		var idle *int
		err := tx.QueryRow(ctx, `
SELECT status, viewer_key_sha256, device_key_sha256, device_at IS NOT NULL, relay, epoch, lease_until > now(),
       (SELECT idle_seconds FROM build_gateway_demo_links l WHERE l.id = link_id),
       CASE WHEN ends_at IS NOT NULL THEN GREATEST(0, CEIL(EXTRACT(EPOCH FROM ends_at - now())))::int END, ends_why
  FROM build_gateway_demos WHERE id = $1 FOR UPDATE`, id).Scan(&status, &viewer, &device, &spent, &holder, &epoch, &held, &idle, &answer.EndsInSeconds, &answer.EndsWhy)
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
			if want == nil || hex.EncodeToString(want) != req.KeySHA256 {
				return ErrNoDemo
			}
			if req.As == AsDevice && spent {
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
				answer.Epoch, answer.Holder = epoch, holder
				return s.answer(ctx, tx, id, answer)
			}
			if spent {
				// The pod that had the device is gone, and with it the device.
				if err := end(ctx, tx, id, Interrupted); err != nil {
					return err
				}
				return s.answer(ctx, tx, id, answer)
			}
			epoch++
		} else if req.Epoch != epoch || req.Relay != holder {
			return ErrLost
		}
		answer.Mine, answer.Epoch = true, epoch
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
       device_at = CASE WHEN $6 THEN COALESCE(device_at, now()) ELSE device_at END,
       picture_at = CASE WHEN $7 THEN COALESCE(picture_at, now()) ELSE picture_at END,
       status = CASE WHEN $7 OR picture_at IS NOT NULL THEN 'running' WHEN $6 THEN 'starting' ELSE status END
 WHERE id = $1`, id, req.Relay, epoch, lease, req.Viewer || req.As == AsViewer, req.Device, req.Picture); err != nil {
			return err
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
