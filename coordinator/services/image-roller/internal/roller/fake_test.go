package roller

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// img is the n-th image of a service.
func img(name string, n int) string { return fmt.Sprintf("%s%s@sha256:%064x", registry, name, n) }

// world is a cluster and a GitHub that run in the memory and in the time of the test.
type world struct {
	sync.Mutex
	t       *testing.T
	live    map[string]map[string]any // by path
	since   map[string]time.Time      // the last change of a Deployment's pods, by path
	ns      map[string]any
	serves  map[string]string // the image of the pod that takes requests, by path
	broken  map[string]bool   // images whose pods never get ready
	start   time.Duration     // what the pods of the others need
	full    [][2]time.Time    // in these times the node takes no pod
	files   map[string]string // what main has, by the path under infra/k8s/base
	commit  string
	of      time.Time
	calls   int                                         // of GitHub
	changes []string                                    // "<name> <container> <image>", in their order
	at      []time.Time                                 // of each of them
	cluster func(method, path string) *http.Response    // answers instead of the cluster, nil = the cluster does
	github  func() (*http.Response, error)              // answers instead of GitHub
	before  func(method, path string, o map[string]any) // looks at each call before it is answered
	version int
}

// newWorld has every workload of the list with its first image, in main and live.
func newWorld(t *testing.T) *world {
	w := &world{
		t: t, live: map[string]map[string]any{}, since: map[string]time.Time{}, broken: map[string]bool{}, serves: map[string]string{},
		start: 20 * time.Second, files: map[string]string{}, commit: strings.Repeat("c", 40), of: time.Now().Add(-time.Hour),
		ns: map[string]any{"kind": "Namespace", "metadata": map[string]any{"name": namespace}},
	}
	for _, l := range append([]Workload{Own}, Workloads...) {
		w.main(l, img(l.Image, 1))
		w.run(l, img(l.Image, 1))
	}
	return w
}

// main puts a file with this image into the main branch.
func (w *world) main(l Workload, image string) {
	var b strings.Builder
	fmt.Fprintf(&b, "# a comment\napiVersion: v1\nkind: Service\nmetadata: {name: %s}\n---\nkind: %s\nmetadata: {name: %s, namespace: iogrid}\nspec:\n", l.Name, l.Kind, l.Name)
	indent := "  "
	if l.Kind == cronJob {
		b.WriteString("  jobTemplate:\n    spec:\n")
		indent = "      "
	}
	fmt.Fprintf(&b, "%stemplate:\n%s  spec:\n%s    containers:\n", indent, indent, indent)
	for _, c := range l.Containers {
		fmt.Fprintf(&b, "%s      - {name: %s, image: %q}\n", indent, c, image)
	}
	for _, c := range l.Beside {
		fmt.Fprintf(&b, "%s      - {name: %s, image: \"other/%s:1\"}\n", indent, c, c)
	}
	w.files[l.File] = b.String()
}

// run puts a workload with this image into the cluster, and everything runs well.
func (w *world) run(l Workload, image string) {
	var containers []any
	for _, c := range l.Containers {
		containers = append(containers, map[string]any{"name": c, "image": image, "command": []any{"/" + c}})
	}
	for _, c := range l.Beside {
		containers = append(containers, map[string]any{"name": c, "image": "other/" + c + ":1"})
	}
	pods := map[string]any{"template": map[string]any{"spec": map[string]any{"containers": containers}}}
	if l.Name == Own.Name {
		pods["template"].(map[string]any)["metadata"] = map[string]any{"annotations": map[string]any{podImage: image}}
	}
	if l.Kind == cronJob {
		pods = map[string]any{"schedule": "1 * * * *", "jobTemplate": map[string]any{"spec": pods}}
	} else {
		pods["replicas"] = 1
		pods["selector"] = map[string]any{"matchLabels": map[string]any{"app": l.Name}}
		w.serves[objectPath(l)] = image
	}
	w.live[objectPath(l)] = map[string]any{"kind": l.Kind, "spec": pods, "metadata": map[string]any{
		"name": l.Name, "namespace": namespace, "generation": 1, "resourceVersion": "1",
	}}
}

func (w *world) find(name string) (map[string]any, string) {
	w.t.Helper()
	for path, o := range w.live {
		if strings.HasSuffix(path, "/"+name) {
			return o, path
		}
	}
	w.t.Fatalf("no %s", name)
	return nil, ""
}

func (w *world) image(name string, container ...string) string {
	w.t.Helper()
	o, _ := w.find(name)
	c := podsOf(o)[0].(map[string]any)
	if len(container) == 1 {
		c = byName(podsOf(o), container[0])
	}
	return c["image"].(string)
}

func (w *world) note(name, key string) string {
	w.t.Helper()
	o, _ := w.find(name)
	notes, _ := o["metadata"].(map[string]any)["annotations"].(map[string]any)
	v, _ := notes[key].(string)
	return v
}

func (w *world) hold(until string) {
	w.ns["metadata"].(map[string]any)["annotations"] = map[string]any{"iogrid.org/roll-hold": until}
}

// byHand is what a person does with kubectl: a merge patch without a resource version.
func (w *world) byHand(name string, change map[string]any) {
	w.t.Helper()
	o, path := w.find(name)
	w.change(o, path, change)
}

func setByHand(container, image string) map[string]any {
	return map[string]any{"spec": map[string]any{"template": map[string]any{"spec": map[string]any{
		"containers": []any{map[string]any{"name": container, "image": image}},
	}}}}
}

func podsOf(o map[string]any) []any {
	spec := o["spec"].(map[string]any)
	if job, ok := spec["jobTemplate"].(map[string]any); ok {
		spec = job["spec"].(map[string]any)
	}
	list, _ := spec["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)
	return list
}

func byName(list []any, name string) map[string]any {
	for _, c := range list {
		if c := c.(map[string]any); c["name"] == name {
			return c
		}
	}
	return nil
}

func (w *world) change(o map[string]any, path string, patch map[string]any) {
	before := copyOf(o["spec"].(map[string]any))
	merge(o, patch)
	meta := o["metadata"].(map[string]any)
	w.version++
	meta["resourceVersion"] = fmt.Sprint(w.version + 1)
	if !reflect.DeepEqual(before, copyOf(o["spec"].(map[string]any))) {
		meta["generation"] = number(meta["generation"]) + 1
		w.since[path] = time.Now()
		if strategy, ok := o["spec"].(map[string]any)["strategy"].(map[string]any); ok && strategy["type"] == "Recreate" {
			w.serves[path] = ""
		}
	}
}

func number(v any) int {
	if f, ok := v.(float64); ok {
		return int(f)
	}
	return v.(int)
}

func copyOf(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	var c map[string]any
	_ = json.Unmarshal(b, &c)
	return c
}

// merge is a strategic merge patch, as far as this program uses it.
func merge(into, patch map[string]any) {
	for k, v := range patch {
		switch v := v.(type) {
		case nil:
			delete(into, k)
		case map[string]any:
			old, ok := into[k].(map[string]any)
			if !ok {
				old = map[string]any{}
				into[k] = old
			}
			merge(old, v)
		case []any:
			list := into[k].([]any)
			for _, c := range v {
				c := c.(map[string]any)
				if old := byName(list, c["name"].(string)); old != nil {
					merge(old, c)
				} else {
					list = append(list, c)
				}
			}
			into[k] = list
		default:
			into[k] = v
		}
	}
}

// status is what the controller of the Deployments would write.
func (w *world) status(o map[string]any, path string) {
	meta, spec := o["metadata"].(map[string]any), o["spec"].(map[string]any)
	if o["kind"] != deployment {
		return
	}
	pods, image := number(spec["replicas"]), w.image(meta["name"].(string))
	s := map[string]any{"observedGeneration": meta["generation"], "replicas": pods, "updatedReplicas": pods, "availableReplicas": pods}
	home := w.home(path)
	if !w.broken[image] && !home.IsZero() && time.Since(home) >= w.start {
		w.serves[path] = image
	}
	switch {
	case !w.since[path].IsZero() && time.Since(w.since[path]) < time.Second: // it has not looked yet
		s["observedGeneration"] = number(meta["generation"]) - 1
	case pods == 0 || w.serves[path] == image && !w.broken[image]:
	case w.serves[path] == "":
		s["availableReplicas"] = 0
	default:
		s["replicas"], s["availableReplicas"] = pods+1, pods // the old pod serves
	}
	o["status"] = s
}

// home says since when the newest pod has its node; zero = it has none.
func (w *world) home(path string) time.Time {
	at := w.since[path].Add(time.Second)
	for _, f := range w.full {
		if at.Before(f[1]) && !f[0].After(time.Now()) { // a pod from before is thrown out
			at = f[1]
		}
	}
	if at.After(time.Now()) {
		return time.Time{}
	}
	return at
}

func (w *world) pods(label string) map[string]any {
	name := strings.TrimPrefix(label, "app=")
	_, path := w.find(name)
	image := w.image(name)
	pod := func(image, node, phase string) map[string]any {
		return map[string]any{
			"metadata": map[string]any{"name": "some"},
			"spec":     map[string]any{"nodeName": node, "containers": []any{map[string]any{"name": name, "image": image}}},
			"status":   map[string]any{"phase": phase},
		}
	}
	leaves := pod(image, "", "Pending")
	leaves["metadata"].(map[string]any)["deletionTimestamp"] = "2026-01-01T00:00:00Z"
	list := []any{pod(image, "", "Failed"), leaves, pod(w.serves[path], "node", "Running")}
	switch {
	case w.serves[path] == image || time.Since(w.since[path]) < time.Second:
	case w.home(path).IsZero():
		p := pod(image, "", "Pending")
		p["status"].(map[string]any)["conditions"] = []any{map[string]any{
			"type": "PodScheduled", "status": "False", "message": "untolerated taint {node.kubernetes.io/disk-pressure: }",
		}}
		list = append(list, p)
	default:
		list = append(list, pod(image, "node", "Running"))
	}
	return map[string]any{"kind": "PodList", "items": list}
}

func answer(code int, v any) *http.Response {
	b, _ := json.Marshal(v)
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(b))}
}

func refuse(code int, message string) *http.Response {
	return answer(code, map[string]any{"kind": "Status", "message": message, "code": code})
}

type trip func(*http.Request) (*http.Response, error)

func (f trip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func (w *world) api(r *http.Request) (*http.Response, error) {
	w.Lock()
	defer w.Unlock()
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	if r.Header.Get("Authorization") != "Bearer secret" {
		w.t.Errorf("%s without the token", r.URL)
	}
	o := w.live[r.URL.Path]
	if w.before != nil {
		w.before(r.Method, r.URL.Path, o)
	}
	if w.cluster != nil {
		if a := w.cluster(r.Method, r.URL.Path); a != nil {
			if a.StatusCode == 0 {
				return nil, errors.New("connection refused")
			}
			return a, nil
		}
	}
	if r.URL.Path == "/api/v1/namespaces/iogrid" && r.Method == http.MethodGet {
		return answer(200, w.ns), nil
	}
	if r.URL.Path == "/api/v1/namespaces/iogrid/pods" && r.Method == http.MethodGet {
		return answer(200, w.pods(r.URL.Query().Get("labelSelector"))), nil
	}
	if o == nil {
		return refuse(404, "not found"), nil
	}
	if r.Method == http.MethodPatch {
		var p map[string]any
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			return nil, err
		}
		w.narrow(p)
		if p["metadata"].(map[string]any)["resourceVersion"] != o["metadata"].(map[string]any)["resourceVersion"] {
			return refuse(409, "the object has been modified"), nil
		}
		w.change(o, r.URL.Path, p)
		if p["spec"] != nil {
			for _, c := range podsOf(p) {
				c := c.(map[string]any)
				w.changes = append(w.changes, fmt.Sprintf("%s %s %s", o["metadata"].(map[string]any)["name"], c["name"], c["image"]))
				w.at = append(w.at, time.Now())
			}
		}
	}
	w.status(o, r.URL.Path)
	return answer(200, o), nil
}

// narrow holds every patch of every test against what this program may change at all.
// The policy says the same to a real API server (kubernetes_test.go).
func (w *world) narrow(p map[string]any) {
	only := func(m map[string]any, keys ...string) {
		for k := range m {
			if !slices.Contains(keys, k) {
				w.t.Errorf("a patch changes %q: %v", k, p)
			}
		}
	}
	meta := p["metadata"].(map[string]any)
	only(p, "metadata", "spec")
	only(meta, "resourceVersion", "annotations")
	if notes, ok := meta["annotations"]; ok {
		only(notes.(map[string]any), rolledFrom, rollPrevious, rollBroken)
	}
	if meta["resourceVersion"] == "" || meta["resourceVersion"] == nil {
		w.t.Errorf("a patch without a resource version: %v", p)
	}
	for spec, _ := p["spec"].(map[string]any); spec != nil; {
		only(spec, "template", "jobTemplate", "spec", "containers", "metadata")
		if meta, ok := spec["metadata"].(map[string]any); ok {
			only(meta, "annotations")
			only(meta["annotations"].(map[string]any), podImage)
		}
		if list, ok := spec["containers"].([]any); ok {
			for _, c := range list {
				only(c.(map[string]any), "name", "image")
			}
			return
		}
		for _, key := range []string{"jobTemplate", "template", "spec"} {
			if inner, ok := spec[key].(map[string]any); ok {
				spec = inner
				break
			}
		}
	}
}

func (w *world) codeload(r *http.Request) (*http.Response, error) {
	w.Lock()
	defer w.Unlock()
	w.calls++
	if r.URL.String() != archive || len(r.Header) != 0 {
		w.t.Errorf("a call to %s with %v", r.URL, r.Header)
		return answer(404, nil), nil
	}
	if w.github != nil {
		return w.github()
	}
	return file(w.archive()), nil
}

func file(content []byte) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(content))}
}

func (w *world) archive() []byte {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	out := tar.NewWriter(z)
	put := func(h *tar.Header, content string) {
		if err := out.WriteHeader(h); err != nil {
			w.t.Fatal(err)
		}
		if _, err := out.Write([]byte(content)); err != nil {
			w.t.Fatal(err)
		}
	}
	put(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header", PAXRecords: map[string]string{"comment": w.commit}}, "")
	put(&tar.Header{Typeflag: tar.TypeReg, Name: "iogrid-main/README.md", Size: 2, Mode: 0o644, ModTime: w.of}, "hi")
	for _, name := range slices.Sorted(maps.Keys(w.files)) {
		content := w.files[name]
		put(&tar.Header{Typeflag: tar.TypeReg, Name: "iogrid-main/" + base + name, Size: int64(len(content)), Mode: 0o644, ModTime: w.of}, content)
	}
	if err := errors.Join(out.Close(), z.Close()); err != nil {
		w.t.Fatal(err)
	}
	return b.Bytes()
}

// roller is this program in a pod with this name that is made now.
func (w *world) roller(pod string) *Roller {
	w.t.Helper()
	own, _ := w.find(Own.Name)
	template := own["spec"].(map[string]any)["jobTemplate"].(map[string]any)["spec"].(map[string]any)["template"].(map[string]any)
	return &Roller{
		Cluster: Cluster{
			URL: "https://cluster", HTTP: &http.Client{Transport: trip(w.api)},
			Token: func() (string, error) { return "secret", nil },
		},
		GitHub: &http.Client{Transport: trip(w.codeload), CheckRedirect: NoRedirect},
		Pod:    pod,
		Image:  template["metadata"].(map[string]any)["annotations"].(map[string]any)[podImage].(string),
		Log:    slog.New(slog.NewTextHandler(w.t.Output(), nil)),
	}
}

// round is one run of the working version, as long as a run may take.
func (w *world) round() error {
	ctx, cancel := context.WithTimeout(w.t.Context(), RunTime)
	defer cancel()
	begun := time.Now()
	err := w.roller("pod-1").Roll(ctx)
	if took := time.Since(begun); took >= RunTime {
		w.t.Errorf("the run was ended after %s", took)
	}
	w.t.Logf("a round of %s: %v", time.Since(begun), err)
	return err
}

func workload(name string) Workload {
	for _, l := range append([]Workload{Own}, Workloads...) {
		if l.Name == name {
			return l
		}
	}
	panic("no workload " + name)
}
