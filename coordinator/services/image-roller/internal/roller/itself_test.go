package roller

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

const jobPath = "/apis/batch/v1/namespaces/iogrid/cronjobs/image-roller"

// job is one pod of the CronJob: both containers, each with the program in its image.
func (w *world) job(pod string) (roll, watch error) {
	ctx, cancel := context.WithTimeout(w.t.Context(), RunTime)
	defer cancel()
	r, old := w.roller(pod), w.roller(pod)
	broken := func(name string) bool { return w.broken[w.image(Own.Name, name)] }
	rolls, watches := !broken(itself), !broken(backup)
	done := make(chan error)
	go func() {
		if !rolls {
			done <- errors.New("does not run")
			return
		}
		done <- r.Roll(ctx)
	}()
	if watches {
		watch = old.Watch(ctx)
	} else {
		watch = errors.New("does not run")
	}
	return <-done, watch
}

// versions holds the CronJob against the versions that its two containers have.
func (w *world) versions(new, before int, broken string) {
	w.t.Helper()
	if a, b := w.image(Own.Name, itself), w.image(Own.Name, backup); a != img("image-roller", new) || b != img("image-roller", before) {
		w.t.Fatalf("the CronJob has %s and %s, not %d and %d", a, b, new, before)
	}
	if got := w.note(Own.Name, rollBroken); got != broken {
		w.t.Fatalf("broken is %q, not %q", got, broken)
	}
	if got := w.roller("x").Image; got != img("image-roller", new) {
		w.t.Fatalf("its pods are told %s", got)
	}
}

func TestItself(t *testing.T) {
	in(t, "a new version takes over", func(t *testing.T, w *world) {
		w.main(Own, img("image-roller", 2))
		w.main(workload("admin"), img("admin", 2))
		roll, watch := w.job("pod-1")
		ends(t, roll)
		ends(t, watch)
		w.versions(2, 1, "")
		w.changed("image-roller image-roller "+img("image-roller", 2), line("admin", 2))

		w.main(workload("admin"), img("admin", 3))
		roll, watch = w.job("pod-2")
		ends(t, roll)
		ends(t, watch)
		w.versions(2, 2, "")
		w.changed("image-roller image-roller-before "+img("image-roller", 2), line("admin", 3))
		ends(t, w.round())
		w.changed()
	})

	in(t, "a new version that does not run goes", func(t *testing.T, w *world) {
		w.main(Own, img("image-roller", 2))
		w.broken[img("image-roller", 2)] = true
		roll, _ := w.job("pod-1")
		ends(t, roll)
		w.versions(2, 1, "")

		w.main(workload("admin"), img("admin", 2))
		w.changes = nil
		roll, watch := w.job("pod-2")
		ends(t, roll, "does not run")
		ends(t, watch, "has not taken over", "from before is back")
		w.versions(1, 1, img("image-roller", 2))
		w.changed("image-roller image-roller " + img("image-roller", 1))

		// The old version works on, says it each time, and takes the next one.
		roll, watch = w.job("pod-3")
		ends(t, roll, "NOT DONE: image-roller")
		ends(t, watch)
		w.changed(line("admin", 2))
		w.main(Own, img("image-roller", 3))
		roll, _ = w.job("pod-4")
		ends(t, roll)
		w.versions(3, 1, "")
		_, _ = w.job("pod-5")
		w.versions(3, 3, "")
	})

	in(t, "two versions in a row that do not run", func(t *testing.T, w *world) {
		for n := 2; n < 4; n++ {
			w.main(Own, img("image-roller", n))
			w.broken[img("image-roller", n)] = true
			_, _ = w.job("pod-1")
			w.versions(n, 1, "")
			_, _ = w.job("pod-2")
			w.versions(1, 1, img("image-roller", n))
		}
	})

	in(t, "a new version that cannot write goes, and touches nothing", func(t *testing.T, w *world) {
		w.main(Own, img("image-roller", 2))
		_, _ = w.job("pod-1")
		w.main(workload("admin"), img("admin", 2))
		w.changes = nil
		// Of the two containers only the new one writes the image of the second.
		forbidden := 0
		w.before = func(method, path string, _ map[string]any) {
			if method == http.MethodPatch && path == jobPath && time.Now().Before(time.Date(2000, 1, 1, 0, 12, 0, 0, time.UTC)) {
				forbidden++
			}
		}
		w.cluster = func(method, path string) *http.Response {
			if method == http.MethodPatch && path == jobPath && forbidden > 0 && time.Now().Before(time.Date(2000, 1, 1, 0, 12, 0, 0, time.UTC)) {
				return refuse(403, "forbidden")
			}
			return nil
		}
		roll, watch := w.job("pod-2")
		ends(t, roll, "forbidden")
		ends(t, watch, "from before is back")
		w.versions(1, 1, img("image-roller", 2))
		w.changed("image-roller image-roller " + img("image-roller", 1))
	})

	// Whichever of the two versions finds it back first.
	for away := 10 * time.Minute; away <= 15*time.Minute; away += 10 * time.Second {
		in(t, "GitHub is away for "+away.String()+" and nobody is to blame", func(t *testing.T, w *world) {
			w.main(Own, img("image-roller", 2))
			_, _ = w.job("pod-1")
			back := time.Now().Add(away)
			w.github = func() (*http.Response, error) {
				if time.Now().Before(back) {
					return nil, errors.New("no route")
				}
				return file(w.archive()), nil
			}
			roll, watch := w.job("pod-2")
			ends(t, roll)
			ends(t, watch)
			w.versions(2, 2, "")
		})
	}

	in(t, "GitHub is away all the time", func(t *testing.T, w *world) {
		w.main(Own, img("image-roller", 2))
		_, _ = w.job("pod-1")
		w.github = func() (*http.Response, error) { return nil, errors.New("no route") }
		roll, watch := w.job("pod-2")
		ends(t, roll, "no route")
		ends(t, watch, "this version could not either")
		w.versions(2, 1, "")
		w.github = nil
		roll, _ = w.job("pod-3")
		ends(t, roll)
		w.versions(2, 2, "")
	})

	in(t, "a run by hand beside it does not speak for a version that it is not", func(t *testing.T, w *world) {
		w.main(Own, img("image-roller", 2))
		w.broken[img("image-roller", 2)] = true
		w.start = 3 * time.Minute
		w.main(workload("admin"), img("admin", 2))
		late := w.roller("pod-by-hand") // made with version 1
		_, _ = w.job("pod-1")
		w.versions(2, 1, "")
		ends(t, late.Roll(t.Context()), "another version")
		ends(t, late.Watch(t.Context()))
		w.versions(2, 1, "")
	})

	in(t, "somebody sets its image with kubectl", func(t *testing.T, w *world) {
		w.byHand(Own.Name, map[string]any{"spec": map[string]any{"jobTemplate": setByHand(itself, img("image-roller", 5))}})
		w.main(Own, img("image-roller", 6))
		w.broken[img("image-roller", 5)] = true
		_, watch := w.job("pod-1")
		ends(t, watch)
		w.versions(5, 1, "")
		_, watch = w.job("pod-2")
		ends(t, watch, "from before is back")
		roll, _ := w.job("pod-3")
		ends(t, roll)
		w.versions(6, 1, "")
		_, _ = w.job("pod-4")
		w.versions(6, 6, "")
	})

	in(t, "a hold in the first run of a new version", func(t *testing.T, w *world) {
		w.main(Own, img("image-roller", 2))
		_, _ = w.job("pod-1")
		w.hold("2000-01-01T01:00:00Z")
		w.changes = nil
		roll, watch := w.job("pod-2")
		ends(t, roll, "held until")
		ends(t, watch)
		w.changed()
		w.versions(2, 1, "")
	})

	in(t, "its file in main is wrong, and the others roll", func(t *testing.T, w *world) {
		w.main(workload("admin"), img("admin", 2))
		w.files[Own.File] = strings.ReplaceAll(w.files[Own.File], "@sha256:", ":")
		roll, watch := w.job("pod-1")
		ends(t, roll, "NOT DONE: image-roller")
		ends(t, watch)
		w.changed(line("admin", 2))
	})
}
