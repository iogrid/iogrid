package dispatcher

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/scheduler"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// knownFor is how long a computer that is away counts as one that may come back.
const knownFor = 30 * 24 * time.Hour

// KindThatCould says what kind of computer runs w, for whoever reads that no connected one can. It is "" if none that was here lately
// is of that kind. A problem of the moment does not change what a computer is. Which computer it is stays with us: with few of them,
// that would be a person.
func (d *D) KindThatCould(ctx context.Context, w *store.Workload) (string, error) {
	macs, err := d.Store.Macs(ctx, d.now().Add(-knownFor))
	if err != nil {
		return "", err
	}
	const none = math.MaxUint32
	oldest := uint32(none)
	for _, m := range macs {
		m.Renews = false // it comes back in a moment
		m.NoPhones = w.Demo() && d.noPhones(ctx, m.ProviderID)
		for _, one := range w.AnyOf() {
			if d.fitsWith(m, w, one.Image) >= cannotBuild {
				oldest = min(oldest, scheduler.RequiredMacosForTartImage(one.Image))
			}
		}
	}
	if oldest == none {
		return "", nil
	}
	trusted := ""
	if w.NeedsTrustedMac() {
		trusted = "trusted "
	}
	switch {
	case w.Type == store.TypeAndroidBuild:
		return "a " + trusted + "computer that takes Android", nil
	case oldest == 0: // an image that does not say it
		return "a " + trusted + "Mac that takes builds for the iPhone", nil
	}
	return fmt.Sprintf("a %sMac with macOS %d or newer", trusted, oldest), nil
}
