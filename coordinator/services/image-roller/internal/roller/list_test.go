package roller

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// These tests hold the list against the files that have to know the same names. They read
// the repository, so .github/workflows/image-roll.yml runs them when one of those changes.
const repository = "../../../../../"

func text(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(repository + path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func same(t *testing.T, what string, got, want []string) {
	t.Helper()
	got, want = slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))
	for _, x := range want {
		if !slices.Contains(got, x) {
			t.Errorf("%s: %q is missing", what, x)
		}
	}
	for _, x := range got {
		if !slices.Contains(want, x) {
			t.Errorf("%s: %q is not on the list", what, x)
		}
	}
	if !t.Failed() && !slices.Equal(got, want) {
		t.Errorf("%s: %q, not %q", what, got, want)
	}
}

func all() []Workload { return append([]Workload{Own}, Workloads...) }

// A service whose image CI writes into a file, and which is not on the list, keeps its old
// image and nobody notices (#636).
func TestListIsThatOfCI(t *testing.T) {
	marker := regexp.MustCompile(`infra\(([a-z-]+)\): deploy`)
	manifest := regexp.MustCompile(`(?m)^ +MANIFEST: (infra/\S+)$`)
	workflows, err := filepath.Glob(repository + ".github/workflows/*.y*ml")
	if err != nil || len(workflows) == 0 {
		t.Fatal("no workflows", err)
	}
	var got []string
	for _, path := range workflows {
		file := text(t, strings.TrimPrefix(path, repository))
		if !strings.Contains(file, "infra(") {
			continue
		}
		var workflow struct {
			Jobs map[string]struct {
				Strategy struct {
					Matrix struct {
						Include []struct{ Service, Manifest, Also string }
					}
				}
			}
		}
		if err := yaml.Unmarshal([]byte(file), &workflow); err != nil {
			t.Fatal(path, err)
		}
		before := len(got)
		for _, job := range workflow.Jobs {
			for _, one := range job.Strategy.Matrix.Include {
				for _, m := range []string{one.Manifest, one.Also} {
					if one.Service != "" && m != "" {
						got = append(got, one.Service+" "+m)
					}
				}
			}
		}
		if name, m := marker.FindStringSubmatch(file), manifest.FindStringSubmatch(file); name != nil && m != nil {
			got = append(got, name[1]+" "+m[1])
		}
		if len(got) == before {
			t.Errorf("%s writes images into files in a way that this test does not know", path)
		}
	}
	want := []string{"web infra/k8s/base/web/deployment.yaml"} // another repository applies it
	for _, w := range all() {
		want = append(want, w.Image+" "+base+w.File)
	}
	same(t, "what CI writes", got, want)
}

// Every container of ours in the files is one that the list knows, also one that starts
// before the others.
func TestListHasEveryContainer(t *testing.T) {
	image := regexp.MustCompile(`(?m)^[ -]*image:\s*["']?(?:` + regexp.QuoteMeta(registry) + `|ghcr\.io/iogrid/)`)
	got, want := map[string]int{}, map[string]int{"web/deployment.yaml": 1}
	err := filepath.WalkDir(repository+base, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name := strings.TrimPrefix(filepath.ToSlash(path), repository+base)
		if n := len(image.FindAllString(text(t, base+name), -1)); n > 0 {
			got[name] = n
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range all() {
		want[w.File] += len(w.Containers)
	}
	if !maps.Equal(got, want) {
		t.Errorf("containers with an image of ours:\n got %v\nwant %v", got, want)
	}
}

// What this program reads in the files of this commit.
func TestFiles(t *testing.T) {
	m := branch{files: map[string][]byte{}}
	for _, w := range all() {
		m.files[w.File] = []byte(text(t, base+w.File))
		if image, err := m.image(w); err != nil {
			t.Error(err)
		} else {
			t.Log(w.Kind, w.Name, short(image))
		}
	}
}

// The role gives the rights for the list and for nothing else.
func TestRights(t *testing.T) {
	type rule struct {
		APIGroups     []string `yaml:"apiGroups"`
		Resources     []string
		ResourceNames []string `yaml:"resourceNames"`
		Verbs         []string
	}
	var got []string
	for docs := yaml.NewDecoder(strings.NewReader(text(t, base+"image-roller/serviceaccount.yaml"))); ; {
		var o struct {
			Kind  string
			Rules []rule
		}
		if err := docs.Decode(&o); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		for _, r := range o.Rules {
			names := r.ResourceNames
			if len(names) == 0 {
				names = []string{"*"}
			}
			for _, name := range names {
				got = append(got, strings.Join([]string{o.Kind, strings.Join(r.APIGroups, "+"), strings.Join(r.Resources, "+"), name, strings.Join(r.Verbs, "+")}, " "))
			}
		}
	}
	want := []string{"Role  namespaces iogrid get", "Role  pods * list"}
	for _, w := range all() {
		if w.Kind == cronJob {
			want = append(want, "Role batch cronjobs "+w.Name+" get+patch")
		} else {
			want = append(want, "Role apps deployments "+w.Name+" get+patch")
		}
	}
	same(t, "the rights", got, want)
}

// The script is the way back (docs/operator/image-roller.md), so it knows the same ones.
func TestListIsThatOfTheScript(t *testing.T) {
	script := text(t, "scripts/reroll-iogrid-deployments.sh")
	array := func(name string) string {
		found := regexp.MustCompile(`(?m)^(?:declare -A )?` + name + `=\(([^)]*)\)`).FindStringSubmatch(script)
		if found == nil {
			t.Fatalf("the script has no %s", name)
		}
		return found[1]
	}
	var got, want []string
	for _, name := range strings.Fields(array("SERVICES")) {
		got = append(got, "Deployment "+name+" "+name)
	}
	for _, pair := range strings.Fields(array("SAME_IMAGE")) {
		name, image, _ := strings.Cut(strings.TrimPrefix(pair, "["), "]=")
		got = append(got, "Deployment "+name+" "+image)
	}
	for _, name := range strings.Fields(array("CRONJOBS")) {
		got = append(got, "CronJob "+name+" "+name)
	}
	for _, w := range Workloads {
		want = append(want, w.Kind+" "+w.Name+" "+w.Image)
	}
	same(t, "the script", got, want)
}

// The CronJob is as this program needs it.
func TestOwnFile(t *testing.T) {
	type container struct {
		Name, Image string
		Args        []string
		Env         []struct {
			Name      string
			ValueFrom struct {
				FieldRef struct {
					FieldPath string `yaml:"fieldPath"`
				} `yaml:"fieldRef"`
			} `yaml:"valueFrom"`
		}
	}
	var o struct {
		Spec struct {
			Schedule          string
			ConcurrencyPolicy string `yaml:"concurrencyPolicy"`
			JobTemplate       struct {
				Spec struct {
					BackoffLimit          *int `yaml:"backoffLimit"`
					ActiveDeadlineSeconds int  `yaml:"activeDeadlineSeconds"`
					Template              struct {
						Metadata struct{ Annotations map[string]string }
						Spec     struct {
							Containers  []container
							Tolerations []any
						}
					}
				}
			} `yaml:"jobTemplate"`
		}
	}
	docs := yaml.NewDecoder(bytes.NewReader([]byte(text(t, base+Own.File))))
	if err := docs.Decode(&o); err != nil {
		t.Fatal(err)
	}
	if o.Spec.Schedule != "10,25,40,55 * * * *" || o.Spec.ConcurrencyPolicy != "Forbid" {
		t.Errorf("starts at %q, %s", o.Spec.Schedule, o.Spec.ConcurrencyPolicy)
	}
	job := o.Spec.JobTemplate.Spec
	if job.BackoffLimit == nil || *job.BackoffLimit != 0 {
		t.Error("a run is done again in the same Job, although the next one is near")
	}
	if left := time.Duration(job.ActiveDeadlineSeconds)*time.Second - RunTime; left < time.Minute || left > 5*time.Minute {
		t.Errorf("the Job ends %s after the run ends by itself", left)
	}
	pod := job.Template
	if len(pod.Spec.Tolerations) != 0 {
		t.Error("the pod goes to a node that takes no other one, and a round begins there")
	}
	// The version before is started first. When it had to wait until the new image is
	// there, nobody would put it back.
	if len(pod.Spec.Containers) != 2 {
		t.Fatalf("%d containers", len(pod.Spec.Containers))
	}
	for i, want := range []struct{ name, does string }{{backup, "watch"}, {itself, "roll"}} {
		c := pod.Spec.Containers[i]
		if c.Name != want.name || !slices.Equal(c.Args, []string{want.does}) {
			t.Errorf("container %d is %s and does %q", i, c.Name, c.Args)
		}
		told := map[string]string{}
		for _, e := range c.Env {
			told[e.Name] = e.ValueFrom.FieldRef.FieldPath
		}
		if !maps.Equal(told, map[string]string{"POD_NAME": "metadata.name", "POD_IMAGE": "metadata.annotations['" + podImage + "']"}) {
			t.Errorf("%s is told %v", c.Name, told)
		}
		if c.Image != pod.Metadata.Annotations[podImage] {
			t.Errorf("%s runs %s, and the pod is told %s", c.Name, c.Image, pod.Metadata.Annotations[podImage])
		}
	}
}
