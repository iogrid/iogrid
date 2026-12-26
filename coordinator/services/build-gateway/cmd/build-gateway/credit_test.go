package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// billing-svc is told which service moves the credit, and without its address the program
// does not start: no setting makes builds free.
func TestBuildCredit_ShowsWhichServiceItIs(t *testing.T) {
	var got string
	billing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Method + " " + r.URL.Path + " " + r.Header.Get(workload.Header)
		_, _ = w.Write([]byte(`{"good":true}`))
	}))
	defer billing.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, workload.BillingSvc), []byte("a.b.c"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(workload.DirVar, dir)
	t.Setenv("BILLING_SVC_URL", billing.URL)
	c, err := buildCredit()
	if err != nil {
		t.Fatal(err)
	}
	if why, err := c.Good(t.Context(), "b-1"); err != nil || why != "" {
		t.Fatalf("%q, %v", why, err)
	}
	if want := "GET /v1/credit/holds/b-1 a.b.c"; got != want {
		t.Errorf("billing-svc got %q, want %q", got, want)
	}
	for _, url := range []string{"", "billing-svc:8080"} {
		t.Setenv("BILLING_SVC_URL", url)
		if _, err := buildCredit(); err == nil {
			t.Errorf("%q is taken as an address", url)
		}
	}
}
