package main

import (
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The exit codes are what the Job of a run ends with, and docs/operator/image-roller.md
// says what each one means.
func TestExitCodes(t *testing.T) {
	image := "harbor.openova.io/iogrid/image-roller@sha256:" + strings.Repeat("a", 64)
	t.Setenv("POD_NAME", "image-roller-1-x")
	t.Setenv("POD_IMAGE", image)
	t.Setenv("IOGRID_KUBERNETES_DIR", t.TempDir())
	if got := run([]string{"roll"}); got != 2 {
		t.Errorf("without a service account: %d", got)
	}

	hold := ""
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/namespaces/iogrid":
			if hold == "" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			_, _ = fmt.Fprintf(w, `{"metadata": {"annotations": {"iogrid.org/roll-hold": %q}}}`, hold)
		case "/apis/batch/v1/namespaces/iogrid/cronjobs/image-roller":
			_, _ = fmt.Fprintf(w, `{"spec": {"jobTemplate": {"spec": {"template": {"metadata": {"annotations": {"iogrid.org/image": %q}},
				"spec": {"containers": [{"name": "image-roller-before", "image": %q}, {"name": "image-roller", "image": %q}]}}}}}}`, image, image, image)
		default:
			t.Errorf("%s %s", r.Method, r.URL)
		}
	}))
	defer api.Close()
	at, err := url.Parse(api.URL)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, content := range map[string][]byte{
		"token": []byte("one"), "ca.crt": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: api.Certificate().Raw}),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("IOGRID_KUBERNETES_DIR", dir)
	t.Setenv("KUBERNETES_SERVICE_HOST", at.Hostname())
	t.Setenv("KUBERNETES_SERVICE_PORT", at.Port())

	for _, c := range []struct {
		args string
		hold string
		code int
	}{
		{args: "", code: 2},
		{args: "other", code: 2},
		{args: "roll watch", code: 2},
		{args: "roll", code: 1},
		{args: "roll", hold: time.Now().UTC().Add(time.Hour).Format(time.RFC3339), code: 3},
		{args: "watch", code: 0},
	} {
		hold = c.hold
		if got := run(strings.Fields(c.args)); got != c.code {
			t.Errorf("%q, held until %q: %d, not %d", c.args, c.hold, got, c.code)
		}
	}
	t.Setenv("POD_NAME", "")
	if got := run([]string{"roll"}); got != 2 {
		t.Errorf("without the name of the pod: %d", got)
	}
}
