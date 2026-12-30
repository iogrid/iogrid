package roller

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	namespace = "iogrid"
	registry  = "harbor.openova.io/iogrid/"
)

// The annotations of an object that this program writes, and the policy lets it write no
// others (infra/k8s/base/image-roller/policy.yaml).
const (
	rolledFrom   = "iogrid.org/rolled-from"   // who set the image, when, and by which commit of main
	rollPrevious = "iogrid.org/roll-previous" // the image before, until the new one is ready
	rollBroken   = "iogrid.org/roll-broken"   // the image that did not get ready; it is not tried again

	// On the pods of this program: the image of the container `itself`. A pod cannot ask
	// Kubernetes which image it runs, so it is told.
	podImage = "iogrid.org/image"
)

// object is what this program reads of a Deployment or a CronJob, in a file or live.
type object struct {
	Kind     string
	Metadata struct {
		Name            string
		Namespace       string
		ResourceVersion string
		Generation      int64
		Annotations     map[string]string
	}
	Spec struct {
		Replicas *int64
		Paused   bool
		Strategy struct{ Type string }
		Selector struct {
			MatchLabels map[string]string `yaml:"matchLabels"`
		}
		Template    template
		JobTemplate struct {
			Spec struct{ Template template }
		} `yaml:"jobTemplate"`
	}
	Status struct {
		ObservedGeneration int64
		Replicas           int64
		UpdatedReplicas    int64
		AvailableReplicas  int64
	}
}

type template struct {
	Metadata struct{ Annotations map[string]string }
	Spec     struct{ Containers []container }
}

type container struct{ Name, Image string }

func (o *object) containers() []container {
	if o.Kind == cronJob {
		return o.Spec.JobTemplate.Spec.Template.Spec.Containers
	}
	return o.Spec.Template.Spec.Containers
}

// image of the container with this name, "" = there is none.
func (o *object) image(name string) string {
	for _, c := range o.containers() {
		if c.Name == name {
			return c.Image
		}
	}
	return ""
}

func (o *object) note(key string) string { return o.Metadata.Annotations[key] }

// podImage is what the pods of this program are told that they run.
func (o *object) podImage() string {
	return o.Spec.JobTemplate.Spec.Template.Metadata.Annotations[podImage]
}

// ready says what `kubectl rollout status` says: every pod is one of the newest version
// and takes requests. A CronJob has no pods that anybody waits for.
func (o *object) ready() bool {
	if o.Kind == cronJob {
		return true
	}
	pods := int64(1)
	if o.Spec.Replicas != nil {
		pods = *o.Spec.Replicas
	}
	s := o.Status
	return s.ObservedGeneration >= o.Metadata.Generation &&
		s.UpdatedReplicas >= pods && s.Replicas <= s.UpdatedReplicas && s.AvailableReplicas >= s.UpdatedReplicas
}

// empty says that nobody wants a pod of it.
func (o *object) empty() bool { return o.Spec.Replicas != nil && *o.Spec.Replicas == 0 }

var digest = regexp.MustCompile(`^@sha256:[0-9a-f]{64}$`)

// isImage says whether this is an image of this name, by its digest, in our registry.
func isImage(image, name string) bool {
	rest, ours := strings.CutPrefix(image, registry+name)
	return ours && digest.MatchString(rest)
}

// short is the image without the registry and with the beginning of its digest, for a line of the log.
func short(image string) string {
	name, sum, _ := strings.Cut(strings.TrimPrefix(image, registry), "@sha256:")
	return name + "@" + sum[:min(12, len(sum))]
}

// branch is what one commit of main says.
type branch struct {
	commit string
	time   time.Time
	files  map[string][]byte // by their path under infra/k8s/base
}

// image returns the image that main names for a workload. A file that is not exactly as
// the list says names none: whatever it is, this program does not put it into the cluster.
func (m *branch) image(w Workload) (string, error) {
	found, err := parse(m.files[w.File], w)
	if err != nil {
		return "", fmt.Errorf("infra/k8s/base/%s of commit %s: %w", w.File, m.commit, err)
	}
	return found, nil
}

func parse(file []byte, w Workload) (string, error) {
	if file == nil {
		return "", errors.New("is not there")
	}
	var o *object
	for docs := yaml.NewDecoder(bytes.NewReader(file)); ; {
		var next object
		err := docs.Decode(&next)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		if next.Kind != w.Kind || next.Metadata.Name != w.Name {
			continue
		}
		if o != nil {
			return "", fmt.Errorf("names the %s %s twice", w.Kind, w.Name)
		}
		o = &next
	}
	if o == nil {
		return "", fmt.Errorf("has no %s %s", w.Kind, w.Name)
	}
	if o.Metadata.Namespace != "" && o.Metadata.Namespace != namespace {
		return "", fmt.Errorf("is for the namespace %q", o.Metadata.Namespace)
	}
	var names []string
	for _, c := range o.containers() {
		names = append(names, c.Name)
	}
	want := slices.Concat(w.Containers, w.Beside)
	slices.Sort(names)
	slices.Sort(want)
	if !slices.Equal(names, want) {
		return "", fmt.Errorf("has the containers %q, and the list %q", names, want)
	}
	image := o.image(w.Containers[0])
	for _, name := range w.Containers {
		if got := o.image(name); !isImage(got, w.Image) || got != image {
			return "", fmt.Errorf("the container %s has the image %q", name, got)
		}
	}
	return image, nil
}
