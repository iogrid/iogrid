package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/gridsettle"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// billing-svc is told which service reports the end of a build.
func TestBuildSettler_ShowsWhichServiceItIs(t *testing.T) {
	var got string
	billing := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = r.URL.Path + " " + r.Header.Get(workload.Header)
	}))
	defer billing.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, workload.BillingSvc), []byte("a.b.c"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(workload.DirVar, dir)
	t.Setenv("BILLING_SVC_URL", billing.URL)
	if err := buildSettler(slog.Default()).SettleBuild(t.Context(), gridsettle.BuildSettleInput{CustomerWallet: "w"}); err != nil {
		t.Fatal(err)
	}
	if want := "/v1/grid/build-end a.b.c"; got != want {
		t.Errorf("billing-svc got %q, want %q", got, want)
	}
	t.Setenv("BILLING_SVC_URL", "")
	if s := buildSettler(slog.Default()); s != (gridsettle.Noop{}) {
		t.Errorf("without an address: %T", s)
	}
}
