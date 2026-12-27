package dispatcher

import (
	"testing"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// An old program on somebody's computer never names programs, and never gets one: it would take the order for
// a build. That holds also for an image that it has, and for a computer that is trusted.
func TestPrograms_AnOldProgramNeverGetsOne(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	w := &store.Workload{
		ID: uuid.NewString(), Type: store.TypeProgram, SubmittedAt: d.now(), SubmittedByUserID: "customer",
		Program: &store.ProgramSpec{ProgramID: "p", Copy: 1, Copies: 1, Image: androidImage, Processor: "arm64", CPUs: 1, MemoryMiB: 512},
	}
	w.Labels = map[string]string{"build_id": w.ID}
	if err := e.st.CreateWorkload(bg, w); err != nil {
		t.Fatal(err)
	}
	for _, platforms := range [][]string{nil, {}, {store.PlatformIOS}, {store.PlatformIOS, store.PlatformAndroid}} {
		m := e.androidMac("mac", 2, 32<<10)
		m.Platforms = platforms
		if got := ids(e.poll(d, m)); len(got) != 0 {
			t.Errorf("a computer for %v got %v", platforms, got)
		}
	}
	e.waits(d, w, 1, waitingForProgram[notOffered])
}
