package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/keep"
)

// A phone that stays (docs/adr/0008-phones-that-stay.md): the machine under it is new each time, and its data comes with the order and goes
// back when the visit is over. What such a package holds is internal/keep's, and what is said to the service is the contract
// docs/contracts/phones-v1. Here is when.

// stay is the data of this phone. A phone that is there for one visit has none: then it is nil, and nothing of this does anything.
type stay struct {
	*keep.Service
	log     func(format string, args ...any)
	file    string // where a package lies, the one that came and each that goes
	whole   *whole
	stopped <-chan struct{} // closed when somebody ends this program: from then on nobody says how much time is left

	began  bool   // the service knows us
	opened bool   // the app has run. Before that there is nothing to save
	why    string // of the contract: why there was no phone
	// rest is how long nobody has touched the phone before a save in use. Both kinds have the newest settings in their memory only for some time.
	rest  time.Duration
	touch atomic.Bool
	last  atomic.Int64 // when that was, in thousandths of a second
}

// taker makes a package in a file that is there.
type taker func(ctx context.Context, file string, most int64) (keep.Head, error)

// Times for a save. Others in tests.
var (
	forDone  = 20 * time.Second // of the time at the end: the last word needs it
	toArrive = time.Second      // for what he has touched last: on a busy Mac it was not in the app 0.3 s later
	kbpsAway = 4000             // so much of the line a save takes while somebody looks at the phone
)

// touched: the visitor has done something, so there may be something new.
func (k *stay) touched() {
	if k != nil {
		k.last.Store(time.Now().UnixMilli()) // first, see rests
		k.touch.Store(true)
	}
}

// fetch says to the service who we are, and brings the package into the file. It is nil when this phone was never saved. Nothing that
// is not ours may have run on this machine.
func (k *stay) fetch(ctx context.Context, system string, recipes ...string) (*keep.Head, error) {
	if err := k.Begin(ctx); err != nil {
		return nil, err
	}
	k.began = true
	data := k.Data
	if data == nil {
		k.log("this phone has no data yet: it begins empty")
		return nil, nil
	}
	if err := keep.Fits(data.Recipe, data.System, system, recipes...); err != nil {
		return nil, k.because(err)
	}
	from := time.Now()
	if err := k.Fetch(ctx, k.file); err != nil {
		return nil, k.because(err)
	}
	p, err := keep.Open(k.file)
	if err != nil {
		return nil, k.because(err)
	}
	defer func() { _ = p.Close() }()
	if err := keep.Fits(p.Recipe, p.System, system, recipes...); err != nil {
		return nil, k.because(err)
	}
	k.log("the data of the phone is here: version %d, %.1f MB, %.1f s", data.Version, float64(data.Size)/1e6, time.Since(from).Seconds())
	return &p.Head, nil
}

// because keeps the reason for the service, when an error is about the data itself.
func (k *stay) because(err error) error {
	switch {
	case errors.Is(err, keep.ErrUnreadable):
		k.why = keep.Unreadable
	case errors.Is(err, keep.ErrOther):
		k.why = keep.OtherSystem
	}
	return err
}

// inUse saves again and again while the visitor has the phone, whenever he has touched it since the last time.
func (k *stay) inUse(ctx context.Context, take taker) {
	if k == nil || k.Every == 0 {
		return
	}
	every := time.Duration(k.Every) * time.Second
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if !k.touch.Load() {
			continue
		}
		rested := k.rests(ctx)
		if ctx.Err() != nil {
			return
		}
		if !rested {
			k.touch.Store(true) // what may be missing in this one comes with the next, also when he does not touch the phone again
		}
		_, err := k.save(ctx, take, time.Now().Add(every), kbpsAway)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			k.touch.Store(true)
			k.log("this save does not count, the one before does: %v", err)
			if keep.Stops(err) {
				return
			}
		}
	}
}

// rests waits until the phone was not touched for that long, but not for ever: somebody may play without a pause. A touch after that counts
// for the next save.
func (k *stay) rests(ctx context.Context) bool {
	for end := time.Now().Add(2 * k.rest); ctx.Err() == nil; {
		k.touch.Store(false)
		left := k.rest - time.Since(time.UnixMilli(k.last.Load()))
		if left <= 0 {
			return true
		}
		if time.Now().After(end) {
			return false
		}
		wait(ctx, min(left, time.Until(end)))
	}
	return false
}

// still waits for the same at the end, where nobody touches it any more. Not when somebody ends this program: then there may be only seconds.
func (k *stay) still(ctx context.Context) {
	left := k.rest - time.Since(time.UnixMilli(k.last.Load()))
	if end, is := ctx.Deadline(); is {
		left = min(left, time.Until(end)/4) // the save itself needs the rest of the time
	}
	if left <= 0 {
		return
	}
	k.log("%.0f s more, for what he has chosen last", left.Seconds())
	select {
	case <-k.stopped:
	case <-ctx.Done():
	case <-time.After(left):
	}
}

func (k *stay) save(ctx context.Context, take taker, until time.Time, kbps int) (why string, err error) {
	from := time.Now()
	if err := os.WriteFile(k.file, nil, 0o600); err != nil {
		return keep.NotPacked, err
	}
	head, err := take(ctx, k.file, k.Most)
	if errors.Is(err, keep.ErrTooLarge) {
		return keep.TooLarge, err
	}
	if err != nil {
		return keep.NotPacked, err
	}
	packed := time.Since(from)
	info, err := os.Stat(k.file)
	if err != nil {
		return keep.NotPacked, err
	}
	err = k.Save(ctx, k.Number(k.file, head), until, kbps)
	if errors.Is(err, keep.ErrTooLarge) {
		return keep.TooLarge, err
	}
	if err != nil {
		return keep.NotSent, err
	}
	k.log("saved: %.1f MB, packed in %.1f s and sent in %.1f s", float64(info.Size())/1e6, packed.Seconds(), (time.Since(from) - packed).Seconds())
	return "", nil
}

// toCalm is for what still writes when the phone has gone off by itself, as a program that has lost its launchd. In order launchd gives a
// program 20 s to end. Another one in tests.
var toCalm = time.Minute

// end saves the phone as it is at the end of the visit, and says to the service that nothing more comes. It is the last thing on this
// machine. off ends the phone in order, and take makes the package after it. When somebody ends this program there may be only seconds: so
// atOnce makes one before that, of the phone as it lies. What it had only in its memory comes with the second.
func (k *stay) end(ctx context.Context, atOnce taker, off func(ctx context.Context) error, take taker) error {
	if k == nil || !k.began {
		return nil
	}
	// Whoever has ended the visit does not end this.
	over := time.Now().Add(time.Duration(k.Ends) * time.Second)
	ctx, cancel := context.WithDeadline(context.WithoutCancel(ctx), over)
	defer cancel()
	last := over.Add(-min(forDone, time.Until(over)/2))
	why, err := k.why, error(nil)
	if k.opened {
		inTime, cancel := context.WithDeadline(ctx, last)
		defer cancel()
		select {
		case <-k.stopped:
			if _, err := k.save(inTime, atOnce, time.Now().Add(time.Until(last)/2), 0); err != nil {
				k.log("the save at once does not count: %v", err)
			}
		default:
		}
		wait(inTime, toArrive-time.Since(time.UnixMilli(k.last.Load())))
		if err = off(inTime); err != nil {
			why = keep.NotPacked
		} else {
			why, err = k.save(inTime, take, last, 0)
			for end := time.Now().Add(toCalm); errors.Is(err, keep.ErrChanged) && time.Now().Before(end) && inTime.Err() == nil; {
				k.log("once more, for something of the phone still writes: %v", err)
				wait(inTime, time.Second)
				why, err = k.save(inTime, take, last, 0)
			}
		}
		if err != nil {
			err = fmt.Errorf("the phone is not as it was at the end the next time: %v", err) // not %w: what has ended the visit is no error, this is
		}
	}
	if said := k.Done(ctx, over, why, k.whole.words()); said != nil {
		err = errors.Join(err, fmt.Errorf("the service does not hear that this phone is over: %v", said))
	}
	return err
}

// newStay is for the order's PHONE_DATA_URL and PHONE_KEY.
func newStay(address, key, work string, stopped <-chan struct{}) (*stay, error) {
	if address == "" && key == "" {
		return nil, nil
	}
	if address == "" || key == "" {
		return nil, errors.New("PHONE_DATA_URL and PHONE_KEY belong together, and one of them is not set")
	}
	s, err := keep.New(address, key)
	if err != nil {
		return nil, err
	}
	return &stay{Service: s, file: filepath.Join(work, "phone.data"), stopped: stopped}, nil
}
