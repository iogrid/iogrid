// Package roller brings the images that the main branch names to the cluster: for each
// workload of its list the image and nothing else, one after the other. An image that
// does not get ready makes way for the one before. docs/operator/image-roller.md is for
// the people who watch it.
package roller

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const (
	// The first look at the cluster and at GitHub is tried again for so long, with pauses
	// that get longer.
	patience     = 20 * time.Minute
	longestPause = time.Minute
	// A Deployment has so long to get ready, as Kubernetes itself gives it by default.
	readyTime = 10 * time.Minute
	// A pod gets its node in seconds. Without one for so long, it waits in vain.
	nodeTime = 2 * time.Minute
	// An image that is to blame has been on its node for so long.
	fairTime = 5 * time.Minute
	// The image from before has so long to be ready again.
	backTime = 5 * time.Minute
	// After this time a run begins with no further workload: what it has begun ends before
	// the Job does (RunTime, and activeDeadlineSeconds of the CronJob). The next run goes on.
	beginTime = 20 * time.Minute
	// RunTime is the end of a run. Whatever is not done by then, the next one finds.
	RunTime = 38 * time.Minute
	// Those that nobody has rolled but that are not ready are looked at again for so long.
	restTime = 2 * time.Minute

	pollTime = 5 * time.Second
	// The API server may be away for a minute in the middle of a run, when it is restarted.
	awayTime = time.Minute

	longestHold = 2 * time.Hour
)

// HeldError ends a run in which nothing is changed any more: a person rolls by hand.
type HeldError struct{ Until string }

func (e *HeldError) Error() string {
	return "held until " + e.Until + ": somebody rolls by hand, nothing is changed here"
}

// Roller is one run.
type Roller struct {
	Cluster Cluster
	GitHub  *http.Client
	Pod     string // the name of this pod
	Image   string // of the container image-roller in this pod
	Log     *slog.Logger

	begun   time.Time
	notDone []string
	noNode  bool // in this run a pod has found none
}

// Roll does one round. It replaces itself first: a version that could not do that would
// stay for ever, so a new one touches nothing else before it has shown that it can.
func (r *Roller) Roll(ctx context.Context) error {
	r.begun = time.Now()
	var own *object
	var m *branch
	err := r.patiently(ctx, func() (err error) {
		if err = r.held(ctx); err != nil {
			return err
		}
		if own, err = r.readOwn(ctx); err != nil {
			return err
		}
		if m, err = r.readMain(ctx); err != nil {
			return err
		}
		err = r.replaceItself(ctx, m)
		var held *HeldError
		if err == nil || errors.Is(err, errReplaced) || errors.As(err, &held) || own.image(itself) != own.image(backup) {
			return err
		}
		r.fail(Own, err) // this version has shown before that it can: the others need not wait
		return nil
	})
	if err != nil {
		return err
	}
	r.Log.Info("main is read", slog.String("commit", m.commit), slog.Time("of", m.time))

	missing, late := 0, []Workload{}
	for _, w := range Workloads {
		if time.Since(r.begun) > beginTime {
			r.fail(w, errors.New("no time left in this run, the next one goes on"))
			continue
		}
		o, err := r.roll(ctx, w, m)
		var held *HeldError
		switch {
		case isMissing(err):
			r.Log.Info("is not installed", slog.String("workload", w.Name))
			missing++
		case errors.As(err, &held):
			return errors.Join(fmt.Errorf("stopped at %s: %w", w.Name, err), r.result())
		case ctx.Err() != nil:
			return errors.Join(fmt.Errorf("this run was ended at %s", w.Name), err, r.result())
		case err != nil:
			r.fail(w, err)
		case !o.ready():
			late = append(late, w)
		}
	}
	if missing == len(Workloads) {
		return errors.New("the cluster has none of our workloads")
	}
	r.waitForRest(ctx, late)
	return r.result()
}

func (r *Roller) fail(w Workload, err error) {
	r.Log.Error("not done", slog.String("workload", w.Name), slog.String("error", err.Error()))
	r.notDone = append(r.notDone, w.Name)
}

func (r *Roller) result() error {
	if len(r.notDone) == 0 {
		return nil
	}
	return errors.New("NOT DONE: " + strings.Join(r.notDone, " "))
}

// patiently tries again what cannot be done yet, each time after twice the pause.
func (r *Roller) patiently(ctx context.Context, try func() error) error {
	end := time.Now().Add(patience)
	for pause := pollTime; ; pause = min(2*pause, longestPause) {
		err := try()
		if err == nil || !passes(err) || time.Now().Add(pause).After(end) {
			return err
		}
		r.Log.Warn("tried again", slog.Duration("after", pause), slog.String("error", err.Error()))
		if !sleep(ctx, pause) {
			return err
		}
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// held says whether somebody rolls by hand. It is asked before each change. An end that
// nobody can read, or one too far away, is none: a slip must not keep new images away. A
// namespace that cannot be read stops the run.
func (r *Roller) held(ctx context.Context) error {
	until, err := r.Cluster.hold(ctx)
	if err != nil {
		return fmt.Errorf("the namespace %s cannot be read: %w", namespace, err)
	}
	const form = "2006-01-02T15:04:05Z"
	end, err := time.Parse(form, until)
	if err != nil || end.Format(form) != until {
		return nil
	}
	if left := time.Until(end); left > 0 && left <= longestHold {
		return &HeldError{Until: until}
	}
	return nil
}

// write changes one object, unless somebody rolls by hand.
func (r *Roller) write(ctx context.Context, w Workload, read *object, p patch) error {
	if err := r.held(ctx); err != nil {
		return err
	}
	return r.Cluster.write(ctx, w, read, p)
}

// roll brings one workload to the image of main and waits until it is ready. What it does
// follows each time from what the cluster says now, so a run that ended in the middle is
// taken up by the next one: rollPrevious says that a roll is under way, and what it came from.
func (r *Roller) roll(ctx context.Context, w Workload, m *branch) (*object, error) {
	want, err := m.image(w)
	if err != nil {
		return nil, err
	}
	name := w.Containers[0]
	var set bool    // this run has set the image of main
	var try trial   // how it fares
	var gone string // why this run has taken it back, and when
	var back time.Time
	away := time.Now().Add(awayTime) // the API server may be, until then
	wait := func() bool {
		away = time.Now().Add(awayTime + pollTime)
		return sleep(ctx, pollTime)
	}
	for {
		o, err := r.Cluster.read(ctx, w)
		if err != nil {
			if !passes(err) || time.Now().After(away) || !sleep(ctx, pollTime) {
				return nil, err
			}
			continue
		}
		live, previous := o.image(name), o.note(rollPrevious)
		if !isImage(live, w.Image) {
			return nil, fmt.Errorf("the container %s runs %q, which is not an image of ours", name, live)
		}
		if set && live != want {
			return nil, errors.New("somebody else has set another image in the meantime")
		}
		if !isImage(previous, w.Image) {
			previous = ""
		}

		var p patch
		switch {
		case gone != "" && o.ready():
			return nil, fmt.Errorf("%s; %s from before is back", gone, short(live))

		case gone != "":
			if time.Since(back) < backTime && wait() {
				continue
			}
			return nil, fmt.Errorf("%s; %s from before is back and not ready either", gone, short(live))

		case live != want && want != o.note(rollBroken): // main names a new one
			if o.Spec.Paused {
				return nil, errors.New("somebody has paused it, it is left alone")
			}
			if r.noNode && o.Spec.Strategy.Type == "Recreate" && !o.empty() {
				return nil, errors.New("its pod ends before the new one begins, and another one has just found no node: the next run goes on")
			}
			if err := backwards(o, m); err != nil {
				return nil, err
			}
			r.Log.Info("rolls", slog.String("workload", w.Name), slog.String("from", short(live)), slog.String("to", short(want)))
			p = r.setImage(m, want, name)
			p.notes[rollBroken] = nil
			if w.Kind == deployment {
				// The one to come back to is the last that was ready, not one on its way.
				if previous == "" || o.ready() {
					previous = live
				}
				p.notes[rollPrevious] = previous
			}

		case previous == "" && live != want:
			return nil, fmt.Errorf("%s did not get ready before and is not tried again until main names another one", short(want))

		case previous == "":
			return o, nil // nothing to do, or done

		case o.ready():
			r.Log.Info("is ready", slog.String("workload", w.Name), slog.String("image", short(live)))
			p = patch{notes: map[string]any{rollPrevious: nil}}

		case o.Spec.Paused:
			return nil, errors.New("somebody has paused it, it is left alone")

		default:
			placed, why, err := r.Cluster.placed(ctx, o, name)
			try.look(placed, why, err)
			over, broken := try.verdict()
			if !over {
				if !wait() {
					return nil, fmt.Errorf("%s is not ready yet, the next run goes on: %w", short(live), ctx.Err())
				}
				continue
			}
			p = r.setImage(m, previous, name)
			p.notes[rollPrevious] = nil
			if broken {
				p.notes[rollBroken] = live
			}
		}

		switch err := r.write(ctx, w, o, p); {
		case err == nil:
			away = time.Now().Add(awayTime)
			switch p.images[name] {
			case "":
			case want:
				set = true
			default:
				set, back = false, time.Now()
				if gone = short(live) + " did not get ready"; p.notes[rollBroken] == nil {
					r.noNode = true
					gone = fmt.Sprintf("%s was not tried, the next run does it again: %s", short(live), try.why)
				}
				r.Log.Error("goes back", slog.String("workload", w.Name), slog.String("to", short(previous)), slog.String("because", gone))
			}
		case !passes(err) || time.Now().After(away) || !sleep(ctx, pollTime):
			return nil, err
		}
	}
}

// trial is how an image fares that is not ready yet. It is only to blame when a pod has
// had a node: a node that is full or closed takes no pod, whatever its image is.
type trial struct {
	begun time.Time
	lost  time.Time // since then a pod has no node; zero = each has one
	home  time.Time // since then each has one
	why   string
}

func (t *trial) look(placed bool, why string, err error) {
	now := time.Now()
	if t.begun.IsZero() {
		t.begun = now
	}
	switch {
	case err != nil: // nobody knows; what was known before stays
		if t.why == "" {
			t.why = "its pods cannot be read: " + err.Error()
		}
	case placed:
		t.lost = time.Time{}
		if t.home.IsZero() {
			t.home = now
		}
	default:
		t.home, t.why = time.Time{}, "its pod has no node: "+why
		if t.lost.IsZero() {
			t.lost = now
		}
	}
}

func (t *trial) verdict() (over, broken bool) {
	if !t.lost.IsZero() && time.Since(t.lost) >= nodeTime {
		return true, false
	}
	return time.Since(t.begun) >= readyTime, !t.home.IsZero() && time.Since(t.home) >= fairTime
}

// setImage is the patch with an image for these containers, and with who sets it.
func (r *Roller) setImage(m *branch, image string, containers ...string) patch {
	p := patch{images: map[string]string{}, notes: map[string]any{
		rolledFrom: fmt.Sprintf("image-roller@%s, %s, main %.12s of %s", r.Pod,
			time.Now().UTC().Format(time.RFC3339), m.commit, m.time.UTC().Format(time.RFC3339)),
	}}
	for _, name := range containers {
		p.images[name] = image
	}
	return p
}

var fromMain = regexp.MustCompile(`, main [0-9a-f]+ of (\S+)$`)

// backwards refuses a commit of main that is older than the one the live image came from:
// main never goes back, so somebody on the way has given out an old copy.
func backwards(o *object, m *branch) error {
	found := fromMain.FindStringSubmatch(o.note(rolledFrom))
	if found == nil {
		return nil
	}
	// A time to come is a slip of some clock. It must not stop this program.
	newest, err := time.Parse(time.RFC3339, found[1])
	if err != nil || newest.After(time.Now()) || !m.time.Before(newest) {
		return nil
	}
	return fmt.Errorf("GitHub gave commit %.12s of %s, and the live image is from a newer one", m.commit, m.time.UTC().Format(time.RFC3339))
}

// waitForRest looks at those that have the image of main and are not ready. There is
// nothing to put back; whoever watches this program has to know it.
func (r *Roller) waitForRest(ctx context.Context, late []Workload) {
	end := time.Now().Add(restTime)
	for len(late) > 0 {
		var still []Workload
		for _, w := range late {
			if o, err := r.Cluster.read(ctx, w); err != nil || !o.ready() {
				still = append(still, w)
			}
		}
		late = still
		if len(late) > 0 && (time.Now().After(end) || !sleep(ctx, pollTime)) {
			break
		}
	}
	for _, w := range late {
		r.fail(w, errors.New("has the image of main and is not ready"))
	}
}
