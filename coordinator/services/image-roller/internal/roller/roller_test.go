package roller

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// in runs a test with a new world, in a time of its own.
func in(t *testing.T, name string, test func(t *testing.T, w *world)) {
	t.Helper()
	t.Run(name, func(t *testing.T) { synctest.Test(t, func(t *testing.T) { test(t, newWorld(t)) }) })
}

// ends holds the end of a run against the words that it must have; none = it must be nil.
func ends(t *testing.T, err error, words ...string) {
	t.Helper()
	if (err == nil) != (len(words) == 0) {
		t.Fatalf("the run ends with %v, not with %q", err, words)
	}
	for _, word := range words {
		if !strings.Contains(err.Error(), word) {
			t.Fatalf("the run ends with %v, without %q", err, word)
		}
	}
}

// changed holds the images that were written against these, "<name> <container> <image>".
func (w *world) changed(want ...string) {
	w.t.Helper()
	if !slices.Equal(w.changes, want) {
		w.t.Fatalf("written:\n%s\nnot:\n%s", strings.Join(w.changes, "\n"), strings.Join(want, "\n"))
	}
	w.changes, w.at = nil, nil
}

func (w *world) has(name, image string, notes map[string]string) {
	w.t.Helper()
	if got := w.image(name); got != image {
		w.t.Fatalf("%s has %s, not %s", name, got, image)
	}
	for _, key := range []string{rollPrevious, rollBroken} {
		if got := w.note(name, key); got != notes[key] {
			w.t.Fatalf("%s has %s=%q, not %q", name, key, got, notes[key])
		}
	}
}

func line(name string, n int) string { return name + " " + name + " " + img(name, n) }

func TestRound(t *testing.T) {
	in(t, "nothing to do", func(t *testing.T, w *world) {
		w.before = func(method, _ string, _ map[string]any) {
			if method != http.MethodGet {
				t.Errorf("a %s", method)
			}
		}
		ends(t, w.round())
		w.changed()
		if w.calls != 1 {
			t.Errorf("%d calls of GitHub", w.calls)
		}
	})

	in(t, "one after the other", func(t *testing.T, w *world) {
		for _, name := range []string{"admin", "billing-svc", "telemetry-svc"} {
			w.main(workload(name), img(name, 2))
		}
		ends(t, w.round())
		for i := 1; i < len(w.at); i++ {
			if d := w.at[i].Sub(w.at[i-1]); d < w.start {
				t.Errorf("the next one began after %s, before the last was ready", d)
			}
		}
		w.changed(line("billing-svc", 2), line("telemetry-svc", 2), line("admin", 2))
		w.has("admin", img("admin", 2), nil)
		if from := w.note("admin", rolledFrom); !strings.HasPrefix(from, "image-roller@pod-1, 2000-01-01T00:0") ||
			!strings.HasSuffix(from, ", main cccccccccccc of 1999-12-31T23:00:00Z") {
			t.Errorf("rolled from %q", from)
		}
		if got := w.image("telemetry-svc", "otelcol"); got != "other/otelcol:1" {
			t.Errorf("the container beside has %s", got)
		}
		ends(t, w.round())
		w.changed()
	})

	in(t, "one image for two, and a CronJob", func(t *testing.T, w *world) {
		w.main(workload("build-gateway"), img("build-gateway", 2))
		w.main(workload("program-gateway"), img("build-gateway", 2))
		job := workload("antiabuse-svc-transparency-report")
		w.main(job, img(job.Name, 2))
		ends(t, w.round())
		w.changed(line("build-gateway", 2), "program-gateway program-gateway "+img("build-gateway", 2),
			job.Name+" transparency-report "+img(job.Name, 2))
		w.has(job.Name, img(job.Name, 2), nil)
	})

	in(t, "some are not installed", func(t *testing.T, w *world) {
		w.main(workload("vpn-svc"), img("vpn-svc", 2))
		for path := range w.live {
			if !strings.HasSuffix(path, "/vpn-svc") && !strings.HasSuffix(path, "/image-roller") {
				delete(w.live, path)
			}
		}
		ends(t, w.round())
		w.changed(line("vpn-svc", 2))
		delete(w.live, objectPath(workload("vpn-svc")))
		ends(t, w.round(), "none of our workloads")
	})

	in(t, "one that is right does not run", func(t *testing.T, w *world) {
		w.broken[img("vpn-svc", 1)] = true
		w.main(workload("admin"), img("admin", 2))
		ends(t, w.round(), "NOT DONE: vpn-svc")
		w.changed(line("admin", 2))
	})
}

func TestHold(t *testing.T) {
	for name, c := range map[string]struct {
		until string
		holds bool
	}{
		"two hours":        {"2000-01-01T02:00:00Z", true},
		"a second":         {"2000-01-01T00:00:01Z", true},
		"is over":          {"2000-01-01T00:00:00Z", false},
		"too far away":     {"2000-01-01T03:00:00Z", false},
		"another year":     {"2001-01-01T00:00:00Z", false},
		"no time":          {"until I am back", false},
		"empty":            {"", false},
		"another zone":     {"2000-01-01T01:00:00+01:00", false},
		"no such day":      {"2000-01-32T00:00:00Z", false},
		"with a fraction":  {"2000-01-01T01:00:00.5Z", false},
		"something behind": {"2000-01-01T01:00:00Z please", false},
	} {
		in(t, name, func(t *testing.T, w *world) {
			w.hold(c.until)
			w.main(workload("admin"), img("admin", 2))
			err := w.round()
			var held *HeldError
			if errors.As(err, &held) != c.holds {
				t.Fatalf("%v", err)
			}
			if c.holds {
				w.changed()
				return
			}
			w.changed(line("admin", 2))
		})
	}

	in(t, "in the middle of a run", func(t *testing.T, w *world) {
		for _, name := range []string{"billing-svc", "identity-svc", "admin"} {
			w.main(workload(name), img(name, 2))
		}
		w.broken[img("identity-svc", 2)] = true
		w.before = func(method, path string, _ map[string]any) {
			if method == http.MethodPatch && strings.HasSuffix(path, "/identity-svc") {
				w.hold(time.Now().Add(time.Hour).UTC().Format("2006-01-02T15:04:05Z"))
			}
		}
		ends(t, w.round(), "stopped at identity-svc: held until")
		// Whoever holds it decides about identity-svc, whose old pod still serves.
		w.changed(line("billing-svc", 2), line("identity-svc", 2))
	})

	in(t, "the namespace cannot be read", func(t *testing.T, w *world) {
		w.main(workload("admin"), img("admin", 2))
		w.cluster = func(_, path string) *http.Response {
			if strings.HasSuffix(path, "/namespaces/iogrid") {
				return refuse(403, "forbidden")
			}
			return nil
		}
		ends(t, w.round(), "the namespace iogrid cannot be read", "forbidden")
		w.changed()
	})
}

func TestNeverReady(t *testing.T) {
	in(t, "the one before is back", func(t *testing.T, w *world) {
		for _, name := range []string{"billing-svc", "admin"} {
			w.main(workload(name), img(name, 2))
		}
		w.broken[img("billing-svc", 2)] = true
		ends(t, w.round(), "NOT DONE: billing-svc")
		w.changed(line("billing-svc", 2), line("billing-svc", 1), line("admin", 2))
		w.has("billing-svc", img("billing-svc", 1), map[string]string{rollBroken: img("billing-svc", 2)})

		// The next runs do not try it again, and say so each time.
		w.main(workload("vpn-svc"), img("vpn-svc", 2))
		ends(t, w.round(), "NOT DONE: billing-svc")
		w.changed(line("vpn-svc", 2))
		ends(t, w.round(), "NOT DONE: billing-svc")
		w.changed()

		// Until main names another one.
		w.main(workload("billing-svc"), img("billing-svc", 3))
		ends(t, w.round())
		w.changed(line("billing-svc", 3))
		w.has("billing-svc", img("billing-svc", 3), nil)
	})

	in(t, "a person wants it tried again", func(t *testing.T, w *world) {
		w.main(workload("admin"), img("admin", 2))
		w.broken[img("admin", 2)] = true
		ends(t, w.round(), "NOT DONE: admin")
		w.broken = nil
		w.byHand("admin", map[string]any{"metadata": map[string]any{"annotations": map[string]any{rollBroken: nil}}})
		w.changes = nil
		ends(t, w.round())
		w.changed(line("admin", 2))
	})

	in(t, "two of them leave time for the end", func(t *testing.T, w *world) {
		for _, name := range []string{"gateway-bff", "billing-svc", "identity-svc", "admin"} {
			w.main(workload(name), img(name, 2))
			w.broken[img(name, 2)] = name != "admin"
			w.broken[img(name, 1)] = name != "admin" // what was there does not get ready either
		}
		ends(t, w.round(), "NOT DONE: gateway-bff billing-svc identity-svc")
		w.changes = nil
		ends(t, w.round(), "NOT DONE:")
		ends(t, w.round(), "NOT DONE: gateway-bff billing-svc identity-svc")
		w.has("admin", img("admin", 2), nil)
	})
}

func TestNode(t *testing.T) {
	recreate := func(w *world) {
		w.byHand("payout-svc", map[string]any{"spec": map[string]any{"strategy": map[string]any{"type": "Recreate"}}})
		w.serves[objectPath(workload("payout-svc"))] = img("payout-svc", 1)
		w.changes = nil
	}
	in(t, "is full", func(t *testing.T, w *world) {
		recreate(w)
		for _, name := range []string{"billing-svc", "admin", "payout-svc"} {
			w.main(workload(name), img(name, 2))
		}
		w.full = [][2]time.Time{{time.Now(), time.Now().Add(15 * time.Minute)}}
		ends(t, w.round(), "NOT DONE: billing-svc admin payout-svc")
		// The pod of payout-svc would have ended, and no other one had begun.
		w.changed(line("billing-svc", 2), line("billing-svc", 1), line("admin", 2), line("admin", 1))
		for _, name := range []string{"billing-svc", "admin", "payout-svc"} {
			w.has(name, img(name, 1), nil)
		}
		time.Sleep(15 * time.Minute)
		ends(t, w.round())
		w.changed(line("billing-svc", 2), line("admin", 2), line("payout-svc", 2))
	})

	in(t, "is full for a minute", func(t *testing.T, w *world) {
		w.main(workload("admin"), img("admin", 2))
		w.full = [][2]time.Time{{time.Now(), time.Now().Add(time.Minute)}}
		ends(t, w.round())
		w.changed(line("admin", 2))
	})

	in(t, "throws out the pod, again and again", func(t *testing.T, w *world) {
		w.main(workload("admin"), img("admin", 2))
		w.broken[img("admin", 2)] = true
		at := func(m int) time.Time { return time.Now().Add(time.Duration(m) * time.Minute) }
		w.full = [][2]time.Time{{at(2), at(3)}, {at(6), at(7)}}
		ends(t, w.round(), "NOT DONE: admin")
		w.has("admin", img("admin", 1), nil)
		ends(t, w.round(), "NOT DONE: admin")
		w.has("admin", img("admin", 1), map[string]string{rollBroken: img("admin", 2)})
	})

	in(t, "nobody can say", func(t *testing.T, w *world) {
		w.main(workload("admin"), img("admin", 2))
		w.broken[img("admin", 2)] = true
		w.cluster = func(_, path string) *http.Response {
			if strings.HasSuffix(path, "/pods") {
				return refuse(403, "forbidden")
			}
			return nil
		}
		ends(t, w.round(), "NOT DONE: admin")
		w.changed(line("admin", 2), line("admin", 1))
		w.has("admin", img("admin", 1), nil)
	})
}

func TestWrongFile(t *testing.T) {
	good := img("billing-svc", 2)
	for name, change := range map[string]func(file string) string{
		"another registry": func(f string) string { return strings.ReplaceAll(f, registry, "docker.io/iogrid/") },
		"another image":    func(f string) string { return strings.ReplaceAll(f, "iogrid/billing-svc", "iogrid/admin") },
		"a tag":            func(f string) string { return strings.ReplaceAll(f, good, registry+"billing-svc:latest") },
		"a tag and digest": func(f string) string { return strings.ReplaceAll(f, "billing-svc@", "billing-svc:1@") },
		"a short digest":   func(f string) string { return strings.ReplaceAll(f, good, good[:len(good)-1]) },
		"no image":         func(f string) string { return strings.ReplaceAll(f, good, "") },
		"two containers":   func(f string) string { return f + "        - {name: more, image: \"" + good + "\"}\n" },
		"another name":     func(f string) string { return strings.ReplaceAll(f, "name: billing-svc, image", "name: main, image") },
		"twice":            func(f string) string { return f + "---\n" + f },
		"another kind":     func(f string) string { return strings.ReplaceAll(f, "Deployment", "StatefulSet") },
		"another place":    func(f string) string { return strings.ReplaceAll(f, "namespace: iogrid", "namespace: other") },
		"no YAML":          func(string) string { return "a: b: c" },
		"empty":            func(string) string { return "" },
	} {
		in(t, name, func(t *testing.T, w *world) {
			w.main(workload("billing-svc"), good)
			w.main(workload("admin"), img("admin", 2))
			w.files["billing-svc/deployment.yaml"] = change(w.files["billing-svc/deployment.yaml"])
			ends(t, w.round(), "NOT DONE: billing-svc")
			w.changed(line("admin", 2))
		})
	}
	in(t, "gone", func(t *testing.T, w *world) {
		w.main(workload("admin"), img("admin", 2))
		delete(w.files, "billing-svc/deployment.yaml")
		ends(t, w.round(), "NOT DONE: billing-svc")
		w.changed(line("admin", 2))
	})
}

func TestGitHubAway(t *testing.T) {
	for name, github := range map[string]func(w *world) (*http.Response, error){
		"no line": func(*world) (*http.Response, error) { return nil, errors.New("no route") },
		"busy":    func(*world) (*http.Response, error) { return answer(429, nil), nil },
		"elsewhere": func(*world) (*http.Response, error) {
			a := answer(302, nil)
			a.Header.Set("Location", "https://example.org/")
			return a, nil
		},
		"half of it": func(w *world) (*http.Response, error) {
			whole := w.archive()
			return file(whole[:len(whole)/2]), nil
		},
		"something else": func(*world) (*http.Response, error) {
			return file([]byte("<html>")), nil
		},
	} {
		in(t, name, func(t *testing.T, w *world) {
			w.main(workload("admin"), img("admin", 2))
			w.github = func() (*http.Response, error) { return github(w) }
			ends(t, w.round(), "main cannot be read")
			w.changed()
			if w.calls < 2 || w.calls > 25 {
				t.Errorf("%d calls", w.calls)
			}
		})
	}
	in(t, "for five minutes", func(t *testing.T, w *world) {
		w.main(workload("admin"), img("admin", 2))
		back := time.Now().Add(5 * time.Minute)
		w.github = func() (*http.Response, error) {
			if time.Now().Before(back) {
				return nil, errors.New("no route")
			}
			return file(w.archive()), nil
		}
		ends(t, w.round())
		w.changed(line("admin", 2))
	})
	in(t, "an old copy", func(t *testing.T, w *world) {
		w.main(workload("admin"), img("admin", 2))
		ends(t, w.round())
		w.main(workload("admin"), img("admin", 1))
		w.of = w.of.Add(-time.Minute)
		ends(t, w.round(), "NOT DONE: admin")
		w.changed(line("admin", 2))

		// The same image as before, by a newer commit, is what somebody wants.
		w.of = w.of.Add(2 * time.Minute)
		ends(t, w.round())
		w.changed(line("admin", 1))
	})
}

func TestClusterAway(t *testing.T) {
	in(t, "all the time", func(t *testing.T, w *world) {
		w.main(workload("admin"), img("admin", 2))
		w.cluster = func(string, string) *http.Response { return &http.Response{} }
		ends(t, w.round(), "connection refused")
		w.changed()
	})
	for name, away := range map[string]time.Duration{"while it waits": time.Minute, "on the way back": 10*time.Minute + 3*time.Second} {
		in(t, name, func(t *testing.T, w *world) {
			w.main(workload("admin"), img("admin", 2))
			w.broken[img("admin", 2)] = true
			begun := time.Now()
			w.cluster = func(string, string) *http.Response {
				if d := time.Since(begun); d >= away && d < away+50*time.Second {
					return refuse(503, "starting")
				}
				return nil
			}
			ends(t, w.round(), "NOT DONE: admin")
			w.changed(line("admin", 2), line("admin", 1))
			w.has("admin", img("admin", 1), map[string]string{rollBroken: img("admin", 2)})
		})
	}
	in(t, "for the rest of a run", func(t *testing.T, w *world) {
		for _, name := range []string{"admin", "demo-gateway"} {
			w.main(workload(name), img(name, 2))
		}
		begun := time.Now()
		w.cluster = func(string, string) *http.Response {
			if d := time.Since(begun); d >= 10*time.Second && d < time.Hour {
				return refuse(503, "starting")
			}
			return nil
		}
		ends(t, w.round(), "NOT DONE: admin demo-gateway")
		w.changed(line("admin", 2))
		time.Sleep(time.Hour)
		ends(t, w.round())
		w.changed(line("demo-gateway", 2))
		w.has("admin", img("admin", 2), nil)
	})
	in(t, "one is refused", func(t *testing.T, w *world) {
		for _, name := range []string{"billing-svc", "admin"} {
			w.main(workload(name), img(name, 2))
		}
		w.cluster = func(method, path string) *http.Response {
			if method == http.MethodPatch && strings.HasSuffix(path, "/billing-svc") {
				return refuse(422, "denied by the policy")
			}
			return nil
		}
		ends(t, w.round(), "NOT DONE: billing-svc")
		w.changed(line("admin", 2))
	})
}

func TestSomebodyElse(t *testing.T) {
	// first does something once, before the first call that fits.
	first := func(w *world, method, name string, do func()) {
		w.before = func(m, path string, _ map[string]any) {
			if m == method && strings.HasSuffix(path, "/"+name) {
				w.before = nil
				do()
			}
		}
	}
	in(t, "was faster", func(t *testing.T, w *world) {
		w.main(workload("admin"), img("admin", 2))
		first(w, http.MethodPatch, "admin", func() {
			w.byHand("admin", map[string]any{"metadata": map[string]any{"annotations": map[string]any{"other": "x"}}})
		})
		ends(t, w.round())
		w.changed(line("admin", 2))
		if w.note("admin", "other") != "x" {
			t.Error("the change of the other one is gone")
		}
	})
	in(t, "sets another image while this one waits", func(t *testing.T, w *world) {
		w.main(workload("admin"), img("admin", 2))
		w.broken[img("admin", 2)] = true
		go func() {
			time.Sleep(time.Minute)
			w.Lock()
			defer w.Unlock()
			w.byHand("admin", setByHand("admin", img("admin", 7)))
		}()
		ends(t, w.round(), "NOT DONE: admin")
		w.changed(line("admin", 2))
		w.has("admin", img("admin", 7), map[string]string{rollPrevious: img("admin", 1)})
	})
	in(t, "has set an image that is not ours", func(t *testing.T, w *world) {
		w.main(workload("admin"), img("admin", 2))
		w.byHand("admin", setByHand("admin", "docker.io/library/busybox:1"))
		ends(t, w.round(), "NOT DONE: admin")
		w.changed()
	})
	in(t, "has paused it", func(t *testing.T, w *world) {
		for _, name := range []string{"admin", "demo-gateway"} {
			w.main(workload(name), img(name, 2))
		}
		w.byHand("admin", map[string]any{"spec": map[string]any{"paused": true}})
		ends(t, w.round(), "NOT DONE: admin")
		w.changed(line("demo-gateway", 2))
	})
}

func TestRunThatWasCut(t *testing.T) {
	for name, broken := range map[string]bool{"a good image": false, "a broken one": true} {
		in(t, name, func(t *testing.T, w *world) {
			w.main(workload("admin"), img("admin", 2))
			w.broken[img("admin", 2)] = broken
			ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
			defer cancel()
			ends(t, w.roller("pod-1").Roll(ctx), "this run was ended at admin")
			w.has("admin", img("admin", 2), map[string]string{rollPrevious: img("admin", 1)})
			w.changed(line("admin", 2))
			if !broken {
				ends(t, w.round())
				w.changed()
				w.has("admin", img("admin", 2), nil)
				return
			}
			ends(t, w.round(), "NOT DONE: admin")
			w.changed(line("admin", 1))
			w.has("admin", img("admin", 1), map[string]string{rollBroken: img("admin", 2)})
		})
	}
	in(t, "and main has a newer one", func(t *testing.T, w *world) {
		w.main(workload("admin"), img("admin", 2))
		w.broken[img("admin", 2)], w.broken[img("admin", 3)] = true, true
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		ends(t, w.roller("pod-1").Roll(ctx), "this run was ended at admin")
		w.main(workload("admin"), img("admin", 3))
		ends(t, w.round(), "NOT DONE: admin")
		// It goes back to the last that was ready, not to the one that was on its way.
		w.changed(line("admin", 2), line("admin", 3), line("admin", 1))
		w.has("admin", img("admin", 1), map[string]string{rollBroken: img("admin", 3)})
	})
}
