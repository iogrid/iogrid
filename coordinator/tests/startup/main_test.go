//go:build integration

package startup

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"testing"
)

// sideBySide is how many tests run at the same time, unless -parallel says something
// else. It does not follow the number of processors, because the tests wait far more than
// they work. More would take too many of the 100 connections that Postgres has when
// nobody sets it: with 12 the services and the tests have up to 40 open.
const sideBySide = 12

func TestMain(m *testing.M) {
	flag.Parse()
	given := false
	flag.Visit(func(f *flag.Flag) { given = given || f.Name == "test.parallel" })
	if !given {
		if err := flag.Set("test.parallel", strconv.Itoa(sideBySide)); err != nil {
			panic(err)
		}
	}
	code := m.Run()
	if err := shared.setup.end(); err != "" {
		fmt.Println("the end of what all tests share:", err)
		code = 1
	}
	os.Exit(code)
}

var shared struct {
	once  sync.Once
	setup setup
	world *world
}

// newWorld returns what the services connect to. It is there once for all tests, made
// when the first one asks and gone after the last one. In it each test has its own
// databases, Valkey number and NATS account; one that changes more must run alone,
// without t.Parallel.
func newWorld(t *testing.T) *world {
	t.Helper()
	shared.once.Do(func() { shared.setup.run(func() { shared.world = makeWorld(&shared.setup) }) })
	if shared.world == nil {
		t.Fatal(shared.setup.failed)
	}
	return shared.world
}

func makeWorld(t testing.TB) *world {
	w := &world{bin: t.TempDir()}
	mains, err := filepath.Glob(services + "/*/cmd/*/main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range mains {
		cmd := filepath.Dir(m)
		build := exec.Command("go", "build", "-o", filepath.Join(w.bin, filepath.Base(cmd)), ".")
		build.Dir, build.Env = cmd, append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", cmd, err, out)
		}
	}
	w.pg, w.valkey, w.nats = startPostgres(t), startValkey(t), startNATS(t)
	return w
}

// setup is a testing.TB for what belongs to no test, but to all of them.
type setup struct {
	testing.TB // nil: only the methods below are there
	failed     string
	cleanups   []func()
}

// run calls f, which ends early at a Fatal, as a test does.
func (s *setup) run(f func()) {
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	<-done
}

// end does every cleanup and returns the first thing that failed since the beginning.
func (s *setup) end() string {
	for _, f := range slices.Backward(s.cleanups) {
		s.run(f)
	}
	return s.failed
}

func (s *setup) Helper()          {}
func (s *setup) Cleanup(f func()) { s.cleanups = append(s.cleanups, f) }

func (s *setup) Errorf(format string, args ...any) {
	if s.failed == "" {
		s.failed = fmt.Sprintf(format, args...)
	}
}

func (s *setup) Fatalf(format string, args ...any) {
	s.Errorf(format, args...)
	runtime.Goexit()
}

func (s *setup) Fatal(args ...any) { s.Fatalf("%s", fmt.Sprint(args...)) }

func (s *setup) TempDir() string {
	dir, err := os.MkdirTemp("", "startup")
	if err != nil {
		s.Fatal(err)
	}
	s.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
