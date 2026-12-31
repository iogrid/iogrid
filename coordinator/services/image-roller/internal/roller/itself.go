package roller

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// How this program replaces itself and cannot lock itself out. Its CronJob has two
// containers with the same program, which run side by side and wait for nothing from each
// other:
//
//	image-roller         Roll, in the version that main names
//	image-roller-before  Watch, in the last version that has replaced itself
//
// Are the two images the same, Watch ends at once. A new version is only written into the
// first container. When it runs, the first thing it does is what it would need to be
// replaced again: it reads main and changes its own CronJob, by writing its image into
// the second container. When it does not do that and Watch, which is the old version,
// could, Watch puts itself back into the first. So a version that cannot be pulled, does
// not start, crashes or has lost a right goes by itself, and the Job of that run has failed.
//
// Each pod knows by the annotation podImage which version it was made with, also when the
// CronJob has another one since.

const (
	// A new version has so long to take over before Watch looks closer.
	takeOver = 12 * time.Minute
	// GitHub or the API server may have been away. From the moment that Watch could do
	// it, the new version has so long to do it too: it tries at least once a minute.
	graceTime = 3 * time.Minute
)

var errReplaced = errors.New("the CronJob has another version of this program than this pod")

// readOwn reads the CronJob. After a `kubectl set image` its pods do not know which image
// they run, and none of them would dare to do anything: the next one knows it again.
func (r *Roller) readOwn(ctx context.Context) (*object, error) {
	o, err := r.Cluster.read(ctx, Own)
	if err != nil {
		return nil, fmt.Errorf("the CronJob %s cannot be read: %w", Own.Name, err)
	}
	for _, name := range Own.Containers {
		if !isImage(o.image(name), Own.Image) {
			return nil, fmt.Errorf("the container %s runs %q, which is not an image of ours", name, o.image(name))
		}
	}
	if live := o.image(itself); o.podImage() != live {
		if err := r.write(ctx, Own, o, patch{images: map[string]string{itself: live}}); err != nil {
			return nil, err
		}
		return nil, errors.New("somebody has set the image of this program by hand, from the next run on its pods know it")
	}
	return o, nil
}

// replaceItself says nil when this version has shown that it can be replaced.
func (r *Roller) replaceItself(ctx context.Context, m *branch) error {
	mine := r.Image
	want, err := m.image(Own)
	if err != nil {
		return err
	}
	var problem error
	err = r.changeOwn(ctx, func(o *object) (patch, error) {
		problem = nil
		if o.image(itself) != mine {
			return patch{}, errReplaced
		}
		p := r.setImage(m, mine)
		if o.image(backup) != mine {
			r.Log.Info("this version works, the one before is given up", slog.String("image", short(mine)))
			p.images[backup] = mine
		}
		switch {
		case want == mine:
		case want == o.note(rollBroken):
			problem = fmt.Errorf("%s did not take over before and is not tried again until main names another one", short(want))
		default:
			if problem = backwards(o, m); problem == nil {
				r.Log.Info("the next run is with a new version", slog.String("from", short(mine)), slog.String("to", short(want)))
				p.images[itself] = want
				p.notes[rollBroken] = nil
			}
		}
		return p, nil
	})
	if err == nil && problem != nil {
		r.fail(Own, problem)
	}
	return err
}

// Watch is the version before. It has nothing to do unless the first container has a new
// one, and then only when that one does not take over.
func (r *Roller) Watch(ctx context.Context) error {
	var start *object
	if err := r.patiently(ctx, func() (err error) {
		start, err = r.readOwn(ctx)
		return err
	}); err != nil {
		return err
	}
	mine, tried := start.image(backup), r.Image
	if tried == mine || tried != start.image(itself) {
		return nil // there is nothing to try, or not in this pod
	}
	r.Log.Info("a new version runs for the first time", slog.String("image", short(tried)), slog.String("before", short(mine)))

	var m *branch
	var able time.Time // since then this version could do what the new one does not
	for begun := time.Now(); able.IsZero() || time.Since(able) < graceTime; {
		if !sleep(ctx, pollTime) {
			return fmt.Errorf("%s has not taken over, and this version could not either", short(tried))
		}
		o, err := r.Cluster.read(ctx, Own)
		if err == nil && (o.image(itself) != tried || o.image(backup) != mine) {
			return nil // it has taken over, or a person has changed something
		}
		if err == nil {
			err = r.held(ctx)
		}
		var held *HeldError
		if errors.As(err, &held) {
			return nil // it changes nothing in this time, and that is right
		}
		if time.Since(begun) < takeOver {
			continue
		}
		if err == nil && able.IsZero() {
			if m, err = r.readMain(ctx); err == nil {
				_, err = m.image(Own)
			}
			if err == nil {
				able = time.Now()
			}
		}
		if err != nil {
			able = time.Time{}
			r.Log.Warn("the new version has not taken over, and this one could not either", slog.String("error", err.Error()))
			sleep(ctx, longestPause)
		}
	}

	err := r.changeOwn(ctx, func(o *object) (patch, error) {
		if o.image(itself) != tried || o.image(backup) != mine {
			return patch{}, errReplaced
		}
		p := r.setImage(m, mine, itself)
		p.notes[rollBroken] = tried
		return p, nil
	})
	if errors.Is(err, errReplaced) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s has not taken over, and %s cannot be put back: %w", short(tried), short(mine), err)
	}
	return fmt.Errorf("%s has not taken over, %s from before is back", short(tried), short(mine))
}

// changeOwn reads the CronJob, decides and writes, once more when somebody else was
// faster. A patch without an image is none.
func (r *Roller) changeOwn(ctx context.Context, decide func(*object) (patch, error)) error {
	for end := time.Now().Add(awayTime); ; {
		o, err := r.Cluster.read(ctx, Own)
		if err == nil {
			p, no := decide(o)
			if no != nil || len(p.images) == 0 {
				return no
			}
			err = r.write(ctx, Own, o, p)
		}
		if err == nil || !passes(err) || time.Now().After(end) || !sleep(ctx, pollTime) {
			return err
		}
	}
}
