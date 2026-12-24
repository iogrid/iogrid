package log

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/shared/settings"
)

// No service prints one of its secrets on its own any more, so the test that
// starts them would not notice when the logger stops hiding them.
func TestSecretsAreHidden(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out")
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func(stdout *os.File, logger *slog.Logger) {
		os.Stdout = stdout
		slog.SetDefault(logger)
		_ = out.Close()
	}(os.Stdout, slog.Default())
	os.Stdout = out

	t.Setenv("STRIPE_SECRET_KEY", "sup3r-s3cret")
	logger := Setup("test-svc")
	if err := settings.Load(); err != nil {
		t.Fatal(err)
	}
	logger.Info("one: sup3r-s3cret")
	slog.Error("two", slog.String("error", "sup3r-s3cret"))

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "s3cret") || strings.Count(string(got), "[hidden]") != 2 {
		t.Errorf("the log is\n%s", got)
	}
}
