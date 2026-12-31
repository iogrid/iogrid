package roller

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Cluster is the API server of Kubernetes, as the service account of this pod.
type Cluster struct {
	URL   string
	HTTP  *http.Client
	Token func() (string, error)
}

const callTime = 30 * time.Second

// InCluster is the API server of the cluster in which this pod runs. Everything about it
// comes from the kubelet.
func InCluster() (Cluster, error) {
	dir := os.Getenv("IOGRID_KUBERNETES_DIR")
	if dir == "" {
		dir = "/var/run/secrets/kubernetes.io/serviceaccount"
	}
	ca, err := os.ReadFile(filepath.Join(dir, "ca.crt"))
	if err != nil {
		return Cluster{}, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return Cluster{}, errors.New("ca.crt holds no certificate")
	}
	return Cluster{
		URL: "https://" + net.JoinHostPort(os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")),
		HTTP: &http.Client{
			Timeout:       callTime,
			Transport:     &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, ForceAttemptHTTP2: true},
			CheckRedirect: NoRedirect,
		},
		// Read for each call: the kubelet renews it.
		Token: func() (string, error) {
			token, err := os.ReadFile(filepath.Join(dir, "token"))
			return strings.TrimSpace(string(token)), err
		},
	}, nil
}

// NoRedirect keeps a client at the address that it was given.
func NoRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// refusal is an answer of the API server that is not the object.
type refusal struct {
	code    int
	message string
}

func (e *refusal) Error() string { return fmt.Sprintf("the cluster answers %d: %s", e.code, e.message) }

// passes says whether the same call may have another answer a little later: the API
// server is away, busy, or somebody else has changed the object in the meantime.
func passes(err error) bool {
	var held *HeldError
	if errors.As(err, &held) || errors.Is(err, errReplaced) {
		return false
	}
	var no *refusal
	return !errors.As(err, &no) || no.code == http.StatusConflict || no.code == http.StatusTooManyRequests || no.code >= 500
}

func isMissing(err error) bool {
	var no *refusal
	return errors.As(err, &no) && no.code == http.StatusNotFound
}

func objectPath(w Workload) string {
	if w.Kind == cronJob {
		return "/apis/batch/v1/namespaces/" + namespace + "/cronjobs/" + w.Name
	}
	return "/apis/apps/v1/namespaces/" + namespace + "/deployments/" + w.Name
}

func (c *Cluster) read(ctx context.Context, w Workload) (*object, error) {
	o := &object{Kind: w.Kind}
	return o, c.call(ctx, http.MethodGet, objectPath(w), nil, o)
}

// hold returns the annotation of the namespace with which a person keeps this program off.
func (c *Cluster) hold(ctx context.Context) (string, error) {
	var ns object
	err := c.call(ctx, http.MethodGet, "/api/v1/namespaces/"+namespace, nil, &ns)
	return ns.note("iogrid.org/roll-hold"), err
}

// pod is what this program reads of the pods of a Deployment.
type pod struct {
	Metadata struct{ DeletionTimestamp *time.Time }
	Spec     struct {
		NodeName   string
		Containers []container
	}
	Status struct {
		Phase      string
		Conditions []struct{ Type, Status, Message string }
	}
}

// placed says whether each pod with the live image has a node, and if not, why, in the
// words of the scheduler. A pod that has ended, as one that a full node throws out, has
// been replaced by another one.
func (c *Cluster) placed(ctx context.Context, o *object, name string) (bool, string, error) {
	var labels []string
	for key, value := range o.Spec.Selector.MatchLabels {
		labels = append(labels, key+"="+value)
	}
	slices.Sort(labels)
	var list struct{ Items []pod }
	query := url.Values{"labelSelector": {strings.Join(labels, ",")}}
	if err := c.call(ctx, http.MethodGet, "/api/v1/namespaces/"+namespace+"/pods?"+query.Encode(), nil, &list); err != nil {
		return false, "", err
	}
	found := false
	for _, p := range list.Items {
		if p.Metadata.DeletionTimestamp != nil || p.Status.Phase == "Failed" || p.Status.Phase == "Succeeded" ||
			!slices.Contains(p.Spec.Containers, container{name, o.image(name)}) {
			continue
		}
		found = true
		if p.Spec.NodeName != "" {
			continue
		}
		for _, is := range p.Status.Conditions {
			if is.Type == "PodScheduled" {
				return false, is.Message, nil
			}
		}
		return false, "nobody has looked for one yet", nil
	}
	if !found {
		return false, "the cluster has not made it yet", nil
	}
	return true, "", nil
}

// patch is the one kind of change that this program makes.
type patch struct {
	images map[string]string // by the name of the container
	notes  map[string]any    // the annotations; nil takes one away
}

// write changes the object only if nobody else has since it was read: the resource version
// goes with it, and the API server answers 409 for an older one.
func (c *Cluster) write(ctx context.Context, w Workload, read *object, p patch) error {
	type fields = map[string]any
	meta := fields{"resourceVersion": read.Metadata.ResourceVersion}
	if len(p.notes) > 0 {
		meta["annotations"] = p.notes
	}
	body := fields{"metadata": meta}
	if len(p.images) > 0 {
		// In the order that they have: the API server stores them in the order of the patch, and
		// the policy takes another order for another set of containers.
		var containers []fields
		for _, c := range read.containers() {
			if image, ok := p.images[c.Name]; ok {
				containers = append(containers, fields{"name": c.Name, "image": image})
			}
		}
		pod := fields{"spec": fields{"containers": containers}}
		if image, ok := p.images[itself]; ok {
			pod["metadata"] = fields{"annotations": fields{podImage: image}}
		}
		pods := fields{"template": pod}
		if w.Kind == cronJob {
			pods = fields{"jobTemplate": fields{"spec": pods}}
		}
		body["spec"] = pods
	}
	return c.call(ctx, http.MethodPatch, objectPath(w)+"?fieldManager=image-roller", body, &object{})
}

func (c *Cluster) call(ctx context.Context, method, path string, body, answer any) error {
	var sent io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		sent = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, sent)
	if err != nil {
		return err
	}
	token, err := c.Token()
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		// Containers are found by their name, and what the patch does not name stays.
		req.Header.Set("Content-Type", "application/strategic-merge-patch+json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		var status struct{ Message string }
		_ = json.NewDecoder(resp.Body).Decode(&status)
		return &refusal{resp.StatusCode, status.Message}
	}
	return json.NewDecoder(resp.Body).Decode(answer)
}
